package domain

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/price-list-manager/internal/platform/audit"
	"zenvosoft.com/price-list-manager/internal/platform/fault"
	"zenvosoft.com/price-list-manager/internal/platform/store"
)

func checkDates(l *List) error {
	if l.Kind == Standard {
		l.To = ""
	} else if l.To == "" {
		return fault.Invalid("to", "A temporary list needs a last day.")
	} else if l.To < l.From {
		return fault.Invalid("to", "The last day is before the first day.")
	}
	if l.From < Today() {
		return fault.Invalid("from", "The first day is in the past. Orders of that time already have their price.")
	}
	return nil
}

// draft returns a list that can be changed.
func (s *Service) draft(tx *store.Tx, id int64) (List, error) {
	l, err := s.lists.Get(tx, id)
	if err == nil && l.Status != Draft {
		err = fault.Invalid("", "%s is %s. Only a draft can be changed.", l.Number(), l.Status)
	}
	return l, err
}

// NewLine is a price for a new list, by product code.
type NewLine struct {
	Code   string `json:"sku"`
	MinQty int64  `json:"from_qty"`
	Price  string `json:"price"`
}

// CreateList adds a draft. copyOf takes over the prices of another list of the
// same currency and tax setting.
func (s *Service) CreateList(actor string, l List, copyOf int64, lines []NewLine) (int64, error) {
	if err := checkDates(&l); err != nil {
		return 0, err
	}
	err := s.db.Update(func(tx *store.Tx) error {
		ch, err := s.channels.Get(tx, l.ChannelID)
		if err != nil || !ch.Active {
			return fault.Invalid("channel_id", "Choose an active channel.")
		}
		l.Status, l.PreparedBy = Draft, actor
		if err := s.lists.Insert(tx, &l); err != nil {
			return err
		}
		detail := fmt.Sprintf("%s “%s” for %s, %s", l.Kind, l.Name, ch.Code, l.Period())
		if copyOf != 0 {
			from, err := s.lists.Get(tx, copyOf)
			if err != nil {
				return fault.Invalid("copy_of", "The list to copy does not exist.")
			}
			src, err := s.channels.Get(tx, from.ChannelID)
			if err != nil {
				return err
			}
			if src.Currency != ch.Currency || src.InclTax != ch.InclTax || src.Decimals > ch.Decimals {
				return fault.Invalid("copy_of", "%s is in %s with another tax setting, currency or more decimals. Its prices cannot be copied to %s.", from.Number(), src.Currency, ch.Code)
			}
			products := s.productMap(tx)
			for _, x := range s.lines.List(tx, func(x Line) bool { return x.ListID == copyOf }) {
				if !products[x.ProductID].Active {
					continue
				}
				if err := s.lines.Insert(tx, &Line{ListID: l.ID, ProductID: x.ProductID, MinQty: x.MinQty, Price: x.Price}); err != nil {
					return err
				}
			}
			detail += ", copy of " + from.Number()
		}
		bad := problems{}
		for i, x := range lines {
			if x.MinQty == 0 {
				x.MinQty = 1
			}
			if err := s.putLine(tx, ch, l.ID, x.Code, x.MinQty, x.Price, true); err != nil {
				bad.add(i+1, "%v", err)
			}
		}
		if err := bad.err(); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "created", "list", l.ID, detail)
	})
	return l.ID, err
}

// putLine sets the price of a product from a quantity on.
func (s *Service) putLine(tx *store.Tx, ch Channel, listID int64, sku string, qty int64, price string, refuseTwice bool) error {
	p, ok := s.products.First(tx, func(p Product) bool { return same(p.Code, sku) })
	if !ok || !p.Active {
		return fault.Invalid("", "There is no active product “%s”.", sku)
	}
	if qty < 1 || qty > 100_000_000 {
		return fault.Invalid("", "The quantity must be 1 or more.")
	}
	m, err := ParseMoney(price, ch.Decimals)
	if err != nil {
		return fault.Invalid("", "%s: %v.", p.Code, err)
	}
	if m == 0 {
		return fault.Invalid("", "%s: a price must be more than zero.", p.Code)
	}
	old, has := s.lines.First(tx, func(x Line) bool { return x.ListID == listID && x.ProductID == p.ID && x.MinQty == qty })
	if has && refuseTwice {
		return fault.Invalid("", "%s from %d units is there twice.", p.Code, qty)
	}
	if has {
		old.Price = m
		return s.lines.Update(tx, &old)
	}
	return s.lines.Insert(tx, &Line{ListID: listID, ProductID: p.ID, MinQty: qty, Price: m})
}

// UpdateList changes name, days and note of a draft.
func (s *Service) UpdateList(actor string, id int64, name string, from, to Day, note string) error {
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.draft(tx, id)
		if err != nil {
			return err
		}
		l.Name, l.From, l.To, l.Note = name, from, to, note
		if err := checkDates(&l); err != nil {
			return err
		}
		if err := s.lists.Update(tx, &l); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "list", id, "“"+name+"”, "+l.Period())
	})
}

// edit runs a change of the prices of a draft and writes one line of history.
func (s *Service) edit(actor string, id int64, change func(tx *store.Tx, l List, ch Channel) (string, error)) error {
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.draft(tx, id)
		if err != nil {
			return err
		}
		ch, err := s.channels.Get(tx, l.ChannelID)
		if err != nil {
			return err
		}
		detail, err := change(tx, l, ch)
		if err != nil || detail == "" {
			return err
		}
		if err := s.lists.Update(tx, &l); err != nil { // a new version stops an outdated form
			return err
		}
		return s.log.Add(tx, actor, "prices changed", "list", id, detail)
	})
}

// AddPrice sets one price in a draft.
func (s *Service) AddPrice(actor string, id int64, sku string, qty int64, price string) error {
	return s.edit(actor, id, func(tx *store.Tx, l List, ch Channel) (string, error) {
		return fmt.Sprintf("%s from %d: %s", strings.ToUpper(sku), qty, price), s.putLine(tx, ch, id, sku, qty, price, false)
	})
}

// SetPrices changes the prices typed in the table. An empty price removes the
// line. version is the version of the list that the page showed.
func (s *Service) SetPrices(actor string, id, version int64, prices map[int64]string) (n int, err error) {
	err = s.edit(actor, id, func(tx *store.Tx, l List, ch Channel) (string, error) {
		n = 0
		if l.Version != version {
			return "", fault.Invalid("", "Someone else changed this list after you opened it. Your entries were not saved. Check the prices and type them again.")
		}
		products := s.productMap(tx)
		var done []string
		for _, x := range s.lines.List(tx, func(x Line) bool { return x.ListID == id }) {
			text, sent := prices[x.ID]
			if !sent {
				continue
			}
			name := products[x.ProductID].Code
			if x.MinQty > 1 {
				name += fmt.Sprintf(" from %d", x.MinQty)
			}
			if strings.TrimSpace(text) == "" {
				if err := s.lines.Delete(tx, x.ID); err != nil {
					return "", err
				}
				n++
				done = append(done, name+" removed")
				continue
			}
			m, err := ParseMoney(text, ch.Decimals)
			if err != nil {
				return "", fault.Invalid("", "%s: %v. Nothing was saved.", name, err)
			}
			if m == 0 {
				return "", fault.Invalid("", "%s: a price must be more than zero. Leave it empty to remove it. Nothing was saved.", name)
			}
			if m == x.Price {
				continue
			}
			done = append(done, fmt.Sprintf("%s %s → %s", name, ch.Amount(x.Price), ch.Amount(m)))
			x.Price = m
			n++
			if err := s.lines.Update(tx, &x); err != nil {
				return "", err
			}
		}
		if len(done) > 20 {
			done = append(done[:20], fmt.Sprintf("and %d more", len(done)-20))
		}
		return strings.Join(done, "; "), nil
	})
	return n, err
}

// Ways to calculate prices in a draft.
const (
	ByPercent = "percent"
	ByMargin  = "margin"
)

// calculate gives the new price before rounding.
//
//	percent: price × (1 + value ÷ 100)
//	margin:  cost ÷ (1 − value ÷ 100) ÷ rate, plus tax if prices include it
func calculate(mode string, value float64, price Money, ch Channel, p Product) Money {
	if mode == ByPercent {
		return fromFloat(price.Float() * (1 + value/100))
	}
	v := p.Cost.Float() / (1 - value/100) / ch.Rate
	if ch.InclTax {
		v *= 1 + ch.taxRate(p.TaxClass)/100
	}
	return fromFloat(v)
}

// Adjust calculates all prices of a draft, or those of one category. With a
// target margin, the price from the lowest quantity gets the margin and the
// other quantity prices keep their ratio to it.
func (s *Service) Adjust(actor string, id int64, category, mode string, value float64, rounding string) (n int, err error) {
	if (mode == ByPercent && (value <= -90 || value > 500 || value == 0)) || (mode == ByMargin && (value < 0 || value > 95)) {
		return 0, fault.Invalid("value", "Enter a change from -89 to 500 %% that is not zero, or a margin from 0 to 95 %%.")
	}
	err = s.edit(actor, id, func(tx *store.Tx, l List, ch Channel) (string, error) {
		n = 0
		if !fits(rounding, ch.Decimals) {
			return "", fault.Invalid("rounding", "This rounding gives prices with more decimals than the channel has.")
		}
		products := s.productMap(tx)
		b := newBook(nil, nil, s.lines.List(tx, func(x Line) bool { return x.ListID == id }))
		without := 0
		for productID, tiers := range b.lines[id] {
			p := products[productID]
			if category != "" && p.Category != category {
				continue
			}
			if mode == ByMargin && p.Cost <= 0 {
				without++
				continue
			}
			first := tiers[0].Price
			for _, x := range tiers {
				raw := calculate(mode, value, x.Price, ch, p)
				if mode == ByMargin {
					raw = fromFloat(raw.Float() * x.Price.Float() / first.Float())
				}
				next := RoundPrice(raw, rounding, ch.Decimals)
				if next > maxMoney {
					return "", fault.Invalid("value", "%s would get a price that is too large.", p.Code)
				}
				if next == x.Price {
					continue
				}
				x.Price = next
				if err := s.lines.Update(tx, &x); err != nil {
					return "", err
				}
				n++
			}
		}
		if without > 0 {
			return "", fault.Invalid("value", "%s without a cost. Enter the cost first, or choose a category. Nothing was changed.", plural(without, "product"))
		}
		if n == 0 {
			return "", fault.Invalid("value", "No price would change.")
		}
		what := fmt.Sprintf("%+g%%", value)
		if mode == ByMargin {
			what = fmt.Sprintf("target margin %g%%", value)
		}
		if category != "" {
			what += " for " + category
		}
		return fmt.Sprintf("%s, rounding %s, %s changed", what, rounding, plural(n, "price")), nil
	})
	return n, err
}

// PriceColumns are the columns of the price import.
var PriceColumns = []string{"sku", "price", "from_qty"}

// ImportPrices reads prices into a draft: all lines or none.
func (s *Service) ImportPrices(actor string, id int64, raw []byte, replace bool) (n int, err error) {
	rows, err := table(raw, PriceColumns[:2], PriceColumns[2:]...)
	if err != nil {
		return 0, err
	}
	err = s.edit(actor, id, func(tx *store.Tx, l List, ch Channel) (string, error) {
		n = len(rows)
		if replace {
			for _, x := range s.lines.List(tx, func(x Line) bool { return x.ListID == id }) {
				if err := s.lines.Delete(tx, x.ID); err != nil {
					return "", err
				}
			}
		}
		bad, seen := problems{}, map[string]bool{}
		for i, r := range rows {
			qty := int64(1)
			if r["from_qty"] != "" {
				v, err := strconv.ParseInt(r["from_qty"], 10, 64)
				if err != nil {
					bad.add(i+2, "from_qty must be a whole number.")
					continue
				}
				qty = v
			}
			key := fmt.Sprint(strings.ToUpper(r["sku"]), "|", qty)
			if seen[key] {
				bad.add(i+2, "%s from %d units is in the file twice.", r["sku"], qty)
				continue
			}
			seen[key] = true
			if err := s.putLine(tx, ch, id, r["sku"], qty, r["price"], false); err != nil {
				bad.add(i+2, "%v", err)
			}
		}
		if err := bad.err(); err != nil {
			return "", err
		}
		return plural(n, "price") + " imported from a file", nil
	})
	return n, err
}

func (s *Service) check(tx *store.Tx, l List) []Check {
	lines := s.lines.List(tx, func(x Line) bool { return x.ListID == l.ID })
	return s.book(tx).checks(l, lines, s.productMap(tx), Today())
}

func firstError(list []Check) error {
	for _, c := range list {
		if c.Error {
			return fault.Invalid("", "%s", strings.TrimSpace(c.Product+" "+c.Text))
		}
	}
	return nil
}

// Submit sends a draft to an approver.
func (s *Service) Submit(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.draft(tx, id)
		if err != nil {
			return err
		}
		found := s.check(tx, l)
		if err := firstError(found); err != nil {
			return err
		}
		if n := Warnings(found); n > 0 && reason == "" {
			return fault.Invalid("reason", "Explain %s for the approver.", plural(n, "warning"))
		}
		l.Status, l.Reason, l.SubmittedBy, l.SubmittedAt, l.SentBack = Submitted, reason, actor, time.Now().UTC(), ""
		if err := s.lists.Update(tx, &l); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "submitted", "list", id, reason)
	})
}

// SendBack returns a submitted list to its author.
func (s *Service) SendBack(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.lists.Get(tx, id)
		if err != nil {
			return err
		}
		if l.Status != Submitted {
			return fault.Invalid("", "Only a submitted list can be sent back.")
		}
		l.Status, l.SentBack = Draft, reason
		if err := s.lists.Update(tx, &l); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "sent back", "list", id, reason)
	})
}

// changed reports whether a user worked on the prices of a list.
func (s *Service) changed(tx *store.Tx, l List, user string) bool {
	if l.PreparedBy == user || l.SubmittedBy == user {
		return true
	}
	for _, e := range s.log.For(tx, "list", l.ID) {
		if e.Actor == user && (e.Action == "prices changed" || e.Action == "changed") {
			return true
		}
	}
	return false
}

// Approve makes a submitted list valid. seen is the number of warnings the
// approver had on the page: costs and other lists can change in between.
func (s *Service) Approve(actor string, id int64, seen int) error {
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.lists.Get(tx, id)
		if err != nil {
			return err
		}
		if l.Status != Submitted {
			return fault.Invalid("", "Only a submitted list can be approved.")
		}
		if s.changed(tx, l, actor) {
			return fault.Invalid("", "You worked on this list. Another person must approve it.")
		}
		found := s.check(tx, l)
		if err := firstError(found); err != nil {
			return err
		}
		n := Warnings(found)
		if n != seen {
			return fault.Invalid("", "The warnings changed after you opened the page. Read them again before you approve.")
		}
		l.Status, l.ApprovedBy, l.ApprovedAt = Approved, actor, time.Now().UTC()
		if err := s.lists.Update(tx, &l); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "approved", "list", id, l.Period()+", "+plural(n, "warning")+" accepted")
	})
}

// Withdraw takes back an approved list before its first day.
func (s *Service) Withdraw(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.lists.Get(tx, id)
		if err != nil {
			return err
		}
		if l.Status != Approved {
			return fault.Invalid("", "Only an approved list can be withdrawn.")
		}
		if l.From <= Today() {
			return fault.Invalid("", "This list has been in force since %s. Correct it with a new list, so that the old prices stay on record.", l.From.Text())
		}
		l.Status = Withdrawn
		if err := s.lists.Update(tx, &l); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "withdrawn", "list", id, reason)
	})
}

// EndToday makes today the last day of a temporary list.
func (s *Service) EndToday(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.lists.Get(tx, id)
		if err != nil {
			return err
		}
		today := Today()
		if l.Status != Approved || l.Kind != Temporary || l.From > today || l.To <= today {
			return fault.Invalid("", "Only a temporary list that is in force and runs longer than today can be ended.")
		}
		old := l.To
		l.To = today
		if err := s.lists.Update(tx, &l); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "ended early", "list", id, "last day "+today.Text()+" instead of "+old.Text()+". "+reason)
	})
}

// DeleteList removes a draft that was never approved.
func (s *Service) DeleteList(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.draft(tx, id)
		if err != nil {
			return err
		}
		for _, x := range s.lines.List(tx, func(x Line) bool { return x.ListID == id }) {
			if err := s.lines.Delete(tx, x.ID); err != nil {
				return err
			}
		}
		if err := s.lists.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "deleted", "list", id, "draft “"+l.Name+"”")
	})
}

// LineView is a line of a list with the numbers around it.
type LineView struct {
	Line    Line
	Product Product
	Amount  string
	Old     string  // standard price that applies on the first day without this list
	Change  float64 // % against it
	HasOld  bool
	Margin  float64
	HasCost bool
	Low     bool // margin below the floor
}

// ListView is everything on the page of a list.
type ListView struct {
	List     List
	Channel  Channel
	Phase    string
	Lines    []LineView
	Checks   []Check
	Warnings int
	Errors   int
	History  []audit.Entry
	Own      bool // the user worked on it and cannot approve it
	Products int
}

// ListDetail loads a list. The checks are left out once the list is approved.
func (s *Service) ListDetail(id int64, user string) (v ListView, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		if v.List, err = s.lists.Get(tx, id); err != nil {
			return err
		}
		if v.Channel, err = s.channels.Get(tx, v.List.ChannelID); err != nil {
			return err
		}
		b, products := s.book(tx), s.productMap(tx)
		v.Phase = b.phase(v.List, Today())
		ids := map[int64]bool{}
		base := b
		if v.List.Status == Approved { // compare with the prices before this list
			var others []List
			for _, l := range s.lists.List(tx, nil) {
				if l.ID != id && later(v.List, l) {
					others = append(others, l)
				}
			}
			base = newBook(s.channels.List(tx, nil), others, s.lines.List(tx, nil))
		}
		for _, x := range s.lines.List(tx, func(x Line) bool { return x.ListID == id }) {
			p := products[x.ProductID]
			ids[p.ID] = true
			r := LineView{Line: x, Product: p, Amount: v.Channel.Amount(x.Price)}
			if q, ok := base.search(v.Channel.ID, p.ID, v.List.From, x.MinQty, false); ok {
				r.HasOld, r.Old = true, v.Channel.Amount(q.Line.Price)
				r.Change = (x.Price.Float()/q.Line.Price.Float() - 1) * 100
			}
			r.Margin, r.HasCost = v.Channel.Margin(x.Price, p)
			r.Low = r.HasCost && r.Margin < v.Channel.Floor
			v.Lines = append(v.Lines, r)
		}
		sortLines(v.Lines)
		v.Products = len(ids)
		if v.List.Status == Draft || v.List.Status == Submitted {
			v.Checks = s.check(tx, v.List)
			v.Warnings = Warnings(v.Checks)
			v.Errors = len(v.Checks) - v.Warnings
		}
		v.Own = s.changed(tx, v.List, user)
		v.History = s.log.For(tx, "list", id)
		return nil
	})
	return v, err
}
