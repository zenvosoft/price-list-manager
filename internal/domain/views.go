package domain

import (
	"crypto/subtle"
	"sort"
	"strings"

	"zenvosoft.com/price-list-manager/internal/platform/audit"
	"zenvosoft.com/price-list-manager/internal/platform/fault"
	"zenvosoft.com/price-list-manager/internal/platform/store"
)

func sortLines(list []LineView) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Product.Code != list[j].Product.Code {
			return list[i].Product.Code < list[j].Product.Code
		}
		return list[i].Line.MinQty < list[j].Line.MinQty
	})
}

// ListRow is a price list in a table.
type ListRow struct {
	List     List
	Channel  Channel
	Phase    string
	Products int
}

func (s *Service) listRow(tx *store.Tx, b *book, l List) ListRow {
	return ListRow{List: l, Channel: b.channels[l.ChannelID], Phase: b.phase(l, Today()), Products: len(b.lines[l.ID])}
}

// Lists returns price lists, the latest first day on top.
func (s *Service) Lists(q string, channelID int64, kind, phase string) (out []ListRow, err error) {
	q = strings.ToLower(q)
	err = s.db.View(func(tx *store.Tx) error {
		b := s.book(tx)
		for _, l := range s.lists.List(tx, func(l List) bool {
			return (channelID == 0 || l.ChannelID == channelID) && (kind == "" || l.Kind == kind) && strings.Contains(strings.ToLower(l.Number()+" "+l.Name), q)
		}) {
			if r := s.listRow(tx, b, l); phase == "" || r.Phase == phase {
				out = append(out, r)
			}
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return later(out[i].List, out[j].List) })
	return out, err
}

// PriceRow is a product in the price list that applies on a day.
type PriceRow struct {
	Product Product
	Tiers   []Tier
	Next    Money // price from one unit in the next standard list, when it differs
	Changes bool
	Leaves  bool // no price from the next standard list on
	Margin  float64
	HasCost bool
	Low     bool
}

// Resolved is the complete price list of a channel on a day.
type Resolved struct {
	Settings Settings
	Channel  Channel
	Day      Day
	Next     List // next approved standard list here or in a channel above
	Rows     []PriceRow
	Without  []Product // active products without a price
}

func (s *Service) resolve(tx *store.Tx, b *book, ch Channel, day Day, q, category string) (out Resolved) {
	out = Resolved{Settings: s.config(tx), Channel: ch, Day: day}
	next, has := b.nextAbove(ch.ID, day)
	if has {
		out.Next = next
	}
	q = strings.ToLower(q)
	for _, p := range s.products.List(tx, func(p Product) bool {
		return p.Active && (category == "" || p.Category == category) && strings.Contains(strings.ToLower(p.Code+" "+p.Name+" "+p.Barcode), q)
	}) {
		r := PriceRow{Product: p, Tiers: b.tiers(ch.ID, p.ID, day)}
		if len(r.Tiers) == 0 {
			out.Without = append(out.Without, p)
			continue
		}
		r.Margin, r.HasCost = ch.Margin(r.Tiers[0].Price, p)
		r.Low = r.HasCost && r.Margin < ch.Floor
		if has {
			after := b.price(ch.ID, p.ID, next.From, r.Tiers[0].MinQty)
			r.Next, r.Leaves = after.Line.Price, !after.Found
			r.Changes = after.Found && after.Line.Price != r.Tiers[0].Price
		}
		out.Rows = append(out.Rows, r)
	}
	sort.Slice(out.Rows, func(i, j int) bool { return out.Rows[i].Product.Code < out.Rows[j].Product.Code })
	sort.Slice(out.Without, func(i, j int) bool { return out.Without[i].Code < out.Without[j].Code })
	return out
}

// Prices returns the price list that applies to a channel on a day.
func (s *Service) Prices(channelID int64, day Day, q, category string) (out Resolved, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		ch, err := s.channels.Get(tx, channelID)
		if err != nil {
			return err
		}
		out = s.resolve(tx, s.book(tx), ch, day, q, category)
		return nil
	})
	return out, err
}

// Published returns the list behind a secret address, for today or a later
// day. The past is not shown to outsiders. preview is a channel that a
// signed-in user wants to see in the same way; it needs no key.
func (s *Service) Published(key string, preview int64, day Day) (out Resolved, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		if today := Today(); day < today {
			day = today
		}
		for _, ch := range s.channels.List(tx, func(c Channel) bool { return c.Active }) {
			if ch.ID == preview || (ch.LinkKey != "" && subtle.ConstantTimeCompare([]byte(ch.LinkKey), []byte(key)) == 1) {
				out = s.resolve(tx, s.book(tx), ch, day, "", "")
				return nil
			}
		}
		return fault.Invalid("", "This address of a price list does not work any more. Ask your contact for the new one.")
	})
	return out, err
}

// Answer is one price with the numbers around it.
type Answer struct {
	Quote
	Asked   Channel
	Product Product
	Day     Day
	Qty     int64
	Margin  float64
	HasCost bool
}

// Total is the value of the asked quantity.
func (a Answer) Total() string { return a.Asked.Price(a.Line.Price * Money(a.Qty)) }

// Ask finds the price for a channel, a product code or GTIN, a day and a quantity.
func (s *Service) Ask(channelID int64, sku string, day Day, qty int64) (a Answer, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		if a.Asked, err = s.channels.Get(tx, channelID); err != nil {
			return err
		}
		var ok bool
		if a.Product, ok = s.products.First(tx, func(p Product) bool { return same(p.Code, sku) }); !ok {
			if a.Product, ok = s.products.First(tx, func(p Product) bool { return p.Barcode != "" && p.Barcode == sku }); !ok {
				return fault.Invalid("sku", "There is no product “%s”.", sku)
			}
		}
		a.Day, a.Qty = day, qty
		a.Quote = s.book(tx).price(channelID, a.Product.ID, day, qty)
		if a.Found {
			a.Margin, a.HasCost = a.Asked.Margin(a.Line.Price, a.Product)
		}
		return nil
	})
	return a, err
}

// Span is a time in which a product had one price in a channel.
type Span struct {
	From, To Day // To is empty for an open end
	Found    bool
	Price    string
	List     List
}

// ProductView is everything on the page of a product.
type ProductView struct {
	Product  Product
	Channels []struct {
		Channel Channel
		Spans   []Span // newest first, price from one unit
	}
	History []audit.Entry
}

// spans lists the prices of a product for one unit, from the first list on.
func (b *book) spans(channelID, productID int64) (out []Span) {
	cuts := map[Day]bool{}
	for id, level := channelID, 0; id != 0 && level < maxLevels; level++ {
		for _, l := range b.lists[id] {
			cuts[l.From] = true
			if l.Kind == Temporary {
				cuts[l.To.Add(1)] = true
			}
		}
		id = b.channels[id].ParentID
	}
	days := make([]Day, 0, len(cuts))
	for d := range cuts {
		days = append(days, d)
	}
	sort.Slice(days, func(i, j int) bool { return days[i] < days[j] })
	for _, d := range days {
		q := b.price(channelID, productID, d, 1)
		if k := len(out); k > 0 {
			if out[k-1].Found == q.Found && out[k-1].List.ID == q.List.ID {
				continue
			}
			out[k-1].To = d.Add(-1)
		} else if !q.Found {
			continue
		}
		span := Span{From: d, Found: q.Found, List: q.List}
		if q.Found {
			span.Price = q.Channel.Price(q.Line.Price)
		}
		out = append(out, span)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// ProductDetail loads a product with its prices over time.
func (s *Service) ProductDetail(id int64) (v ProductView, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		if v.Product, err = s.products.Get(tx, id); err != nil {
			return err
		}
		b := s.book(tx)
		for _, ch := range s.channelList(tx, func(c Channel) bool { return c.Active }) {
			if spans := b.spans(ch.ID, id); len(spans) > 0 {
				v.Channels = append(v.Channels, struct {
					Channel Channel
					Spans   []Span
				}{ch, spans})
			}
		}
		v.History = s.log.For(tx, "product", id)
		return nil
	})
	return v, err
}

// ChannelRow is a channel with the lists around today.
type ChannelRow struct {
	Channel   Channel
	Parent    Channel
	Current   List // standard list in force
	Next      List
	Temporary []List
	Without   int // active products without a price today
	Low       int // products below the margin floor today
}

// Home is the start page.
type Home struct {
	Channels []ChannelRow
	Waiting  []ListRow // submitted
	Drafts   []ListRow
	Soon     []ListRow // start within 14 days
	Ending   []ListRow // temporary lists that end within 7 days
	Products int
}

func (s *Service) channelRow(tx *store.Tx, b *book, ch Channel, today Day) ChannelRow {
	r := ChannelRow{Channel: ch, Parent: b.channels[ch.ParentID], Temporary: b.temporary(ch.ID, today)}
	r.Current, _ = b.standard(ch.ID, today)
	r.Next, _ = b.next(ch.ID, today)
	for _, p := range s.products.List(tx, func(p Product) bool { return p.Active }) {
		q := b.price(ch.ID, p.ID, today, 1)
		if !q.Found {
			r.Without++
		} else if m, ok := ch.Margin(q.Line.Price, p); ok && m < ch.Floor {
			r.Low++
		}
	}
	return r
}

// Home loads the start page.
func (s *Service) Home() (h Home, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		b, today := s.book(tx), Today()
		for _, ch := range s.channelList(tx, func(c Channel) bool { return c.Active }) {
			h.Channels = append(h.Channels, s.channelRow(tx, b, ch, today))
		}
		h.Products = s.products.Count(tx, func(p Product) bool { return p.Active })
		for _, l := range s.lists.List(tx, nil) {
			r := s.listRow(tx, b, l)
			switch {
			case l.Status == Submitted:
				h.Waiting = append(h.Waiting, r)
			case l.Status == Draft:
				h.Drafts = append(h.Drafts, r)
			case r.Phase == Planned && today.Until(l.From) <= 14:
				h.Soon = append(h.Soon, r)
			case r.Phase == InForce && l.Kind == Temporary && today.Until(l.To) <= 7:
				h.Ending = append(h.Ending, r)
			}
		}
		return nil
	})
	return h, err
}

// ChannelView is everything on the page of a channel.
type ChannelView struct {
	ChannelRow
	Lists   []ListRow
	Below   []Channel // channels that take prices from this one
	History []audit.Entry
}

// ChannelDetail loads a channel.
func (s *Service) ChannelDetail(id int64) (v ChannelView, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		ch, err := s.channels.Get(tx, id)
		if err != nil {
			return err
		}
		b := s.book(tx)
		v.ChannelRow = s.channelRow(tx, b, ch, Today())
		for _, l := range s.lists.List(tx, func(l List) bool { return l.ChannelID == id }) {
			v.Lists = append(v.Lists, s.listRow(tx, b, l))
		}
		sort.SliceStable(v.Lists, func(i, j int) bool { return later(v.Lists[i].List, v.Lists[j].List) })
		v.Below = s.channelList(tx, func(c Channel) bool { return c.ParentID == id })
		v.History = s.log.For(tx, "channel", id)
		return nil
	})
	return v, err
}

// Cell is a price in the comparison of channels.
type Cell struct {
	Found   bool
	Price   string
	Net     float64 // company currency, without tax
	Margin  float64
	HasCost bool
	Low     bool
	Top     bool // highest net price of the row, when the spread is too wide
	Bottom  bool
}

// CompareRow is a product in all channels.
type CompareRow struct {
	Product Product
	Cells   []Cell
	Spread  float64 // (highest net − lowest net) ÷ lowest net × 100
	Wide    bool
	Prices  int
}

// Comparison shows all products in all channels on a day.
type Comparison struct {
	Settings Settings
	Channels []Channel
	Rows     []CompareRow
	Wide     int
	Low      int
	Gaps     int
}

// Compare compares the prices of all active channels on a day.
func (s *Service) Compare(day Day, category, show string) (out Comparison, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		b := s.book(tx)
		out.Settings = s.config(tx)
		out.Channels = s.channelList(tx, func(c Channel) bool { return c.Active })
		for _, p := range s.products.List(tx, func(p Product) bool { return p.Active && (category == "" || p.Category == category) }) {
			r := CompareRow{Product: p, Cells: make([]Cell, len(out.Channels))}
			low, high, bad := 0.0, 0.0, 0
			for i, ch := range out.Channels {
				q := b.price(ch.ID, p.ID, day, 1)
				if !q.Found {
					continue
				}
				x := Cell{Found: true, Price: ch.Price(q.Line.Price), Net: ch.Net(q.Line.Price, p)}
				x.Margin, x.HasCost = ch.Margin(q.Line.Price, p)
				if x.Low = x.HasCost && x.Margin < ch.Floor; x.Low {
					bad++
				}
				if r.Prices == 0 || x.Net < low {
					low = x.Net
				}
				high = max(high, x.Net)
				r.Prices++
				r.Cells[i] = x
			}
			if r.Prices > 1 && low > 0 {
				r.Spread = (high - low) / low * 100
				r.Wide = r.Spread > out.Settings.Spread
				for i := range r.Cells {
					r.Cells[i].Top = r.Wide && r.Cells[i].Net == high
					r.Cells[i].Bottom = r.Wide && r.Cells[i].Found && r.Cells[i].Net == low
				}
			}
			gap := r.Prices < len(out.Channels)
			out.Low += bad
			if r.Wide {
				out.Wide++
			}
			out.Gaps += len(out.Channels) - r.Prices
			if show == "" || (show == "wide" && r.Wide) || (show == "low" && bad > 0) || (show == "gaps" && gap) {
				out.Rows = append(out.Rows, r)
			}
		}
		return nil
	})
	sort.Slice(out.Rows, func(i, j int) bool { return out.Rows[i].Product.Code < out.Rows[j].Product.Code })
	return out, err
}
