package domain

import (
	"fmt"
	"sort"
)

// maxLevels limits how far a channel can look for prices in the channels above it.
const maxLevels = 5

// book is everything needed to answer price questions. It is built once for a
// request, so that a report does not search all records for every price.
type book struct {
	channels map[int64]Channel
	lists    map[int64][]List           // approved lists by channel
	lines    map[int64]map[int64][]Line // by list and product, lowest quantity first
}

func newBook(channels []Channel, lists []List, lines []Line) *book {
	b := &book{channels: map[int64]Channel{}, lists: map[int64][]List{}, lines: map[int64]map[int64][]Line{}}
	for _, c := range channels {
		b.channels[c.ID] = c
	}
	for _, l := range lists {
		if l.Status == Approved {
			b.lists[l.ChannelID] = append(b.lists[l.ChannelID], l)
		}
	}
	for id := range b.lists {
		list := b.lists[id]
		sort.SliceStable(list, func(i, j int) bool { return later(list[i], list[j]) })
	}
	for _, x := range lines {
		if b.lines[x.ListID] == nil {
			b.lines[x.ListID] = map[int64][]Line{}
		}
		b.lines[x.ListID][x.ProductID] = append(b.lines[x.ListID][x.ProductID], x)
	}
	for _, byProduct := range b.lines {
		for _, tiers := range byProduct {
			sort.Slice(tiers, func(i, j int) bool { return tiers[i].MinQty < tiers[j].MinQty })
		}
	}
	return b
}

// later orders lists by the first day, then by approval. Two lists with the
// same first day happen when a wrong price is corrected on the day it starts.
func later(a, b List) bool {
	if a.From != b.From {
		return a.From > b.From
	}
	if !a.ApprovedAt.Equal(b.ApprovedAt) {
		return a.ApprovedAt.After(b.ApprovedAt)
	}
	return a.ID > b.ID
}

// standard is the standard list of a channel on a day: the one with the latest
// first day that is not after the day.
func (b *book) standard(channelID int64, day Day) (List, bool) {
	for _, l := range b.lists[channelID] {
		if l.Kind == Standard && l.From <= day {
			return l, true
		}
	}
	return List{}, false
}

// next is the first standard list after a day.
func (b *book) next(channelID int64, day Day) (out List, ok bool) {
	for _, l := range b.lists[channelID] {
		if l.Kind == Standard && l.From > day {
			out, ok = l, true // the lists come latest first
		}
	}
	return out, ok
}

// nextAbove is the first standard list after a day in the channel or in one of
// the channels it takes prices from.
func (b *book) nextAbove(channelID int64, day Day) (out List, ok bool) {
	for id, level := channelID, 0; id != 0 && level < maxLevels; level++ {
		if l, has := b.next(id, day); has && (!ok || l.From < out.From) {
			out, ok = l, true
		}
		id = b.channels[id].ParentID
	}
	return out, ok
}

// temporary lists of a channel on a day, the latest start first.
func (b *book) temporary(channelID int64, day Day) (out []List) {
	for _, l := range b.lists[channelID] {
		if l.Kind == Temporary && l.From <= day && day <= l.To {
			out = append(out, l)
		}
	}
	return out
}

// phase says what an approved list does on a day.
func (b *book) phase(l List, day Day) string {
	switch {
	case l.Status != Approved:
		return l.Status
	case l.From > day:
		return Planned
	case l.Kind == Temporary && l.To < day:
		return Ended
	case l.Kind == Temporary:
		return InForce
	}
	if now, ok := b.standard(l.ChannelID, day); ok && now.ID == l.ID {
		return InForce
	}
	return Replaced
}

// tier is the line with the highest quantity that is not above qty.
func tier(lines []Line, qty int64) (out Line, ok bool) {
	for _, x := range lines {
		if x.MinQty <= qty {
			out, ok = x, true
		}
	}
	return out, ok
}

// Quote is the answer to a price question, with the way to it.
type Quote struct {
	Found   bool
	Line    Line
	List    List
	Channel Channel  // the channel whose list gave the price
	Steps   []string // each place that was searched, in order
}

// price searches in this order: temporary lists of the channel, its standard
// list, then the same in the channel above it. The first list that has the
// product for the quantity gives the price, whether or not another is lower.
func (b *book) price(channelID, productID int64, day Day, qty int64) Quote {
	q, _ := b.search(channelID, productID, day, qty, true)
	return q
}

func (b *book) search(channelID, productID int64, day Day, qty int64, temporary bool) (q Quote, ok bool) {
	try := func(ch Channel, l List) bool {
		tiers := b.lines[l.ID][productID]
		x, hit := tier(tiers, qty)
		place := fmt.Sprintf("%s, %s list %s “%s”: ", ch.Code, l.Kind, l.Number(), l.Name)
		switch {
		case hit && x.MinQty > 1:
			place += fmt.Sprintf("price %s from %d units.", ch.Price(x.Price), x.MinQty)
		case hit:
			place += fmt.Sprintf("price %s.", ch.Price(x.Price))
		case len(tiers) > 0:
			place += fmt.Sprintf("has the product only from %d units.", tiers[0].MinQty)
		default:
			place += "does not have the product."
		}
		q.Steps = append(q.Steps, place)
		if hit {
			q.Found, q.Line, q.List, q.Channel = true, x, l, ch
		}
		return hit
	}
	for id, level := channelID, 0; id != 0 && level < maxLevels; level++ {
		ch, known := b.channels[id]
		if !known {
			break
		}
		if temporary {
			for _, l := range b.temporary(id, day) {
				if try(ch, l) {
					return q, true
				}
			}
		}
		if l, has := b.standard(id, day); has {
			if try(ch, l) {
				return q, true
			}
		} else {
			q.Steps = append(q.Steps, ch.Code+": no standard list applies on this day.")
		}
		id = ch.ParentID
	}
	return q, false
}

// Tier is one price of a product in a resolved list.
type Tier struct {
	MinQty  int64
	Price   Money
	List    List
	Channel Channel
	After   Money // price on the day after a temporary list, 0 = none
}

// tiers gives every price of a product that a buyer can reach on a day. A
// quantity where nothing changes is left out.
func (b *book) tiers(channelID, productID int64, day Day) (out []Tier) {
	steps := map[int64]bool{1: true}
	for id, level := channelID, 0; id != 0 && level < maxLevels; level++ {
		for _, l := range b.lists[id] {
			for _, x := range b.lines[l.ID][productID] {
				steps[x.MinQty] = true
			}
		}
		id = b.channels[id].ParentID
	}
	order := make([]int64, 0, len(steps))
	for n := range steps {
		order = append(order, n)
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	for _, n := range order {
		q := b.price(channelID, productID, day, n)
		if !q.Found {
			continue
		}
		if k := len(out); k > 0 && out[k-1].Price == q.Line.Price && out[k-1].List.ID == q.List.ID {
			continue
		}
		t := Tier{MinQty: n, Price: q.Line.Price, List: q.List, Channel: q.Channel}
		if q.List.Kind == Temporary {
			t.After = b.price(channelID, productID, q.List.To.Add(1), n).Line.Price
		}
		out = append(out, t)
	}
	return out
}

// Check is something the application noticed in a list. An error stops the
// list; a warning needs an explanation from the person who submits it.
type Check struct {
	Error   bool
	Product string
	Text    string
}

// Warnings counts the checks that are not errors.
func Warnings(list []Check) (n int) {
	for _, c := range list {
		if !c.Error {
			n++
		}
	}
	return n
}

// checks compares a list with the rules of its channel and with the prices
// that apply without it.
func (b *book) checks(l List, lines []Line, products map[int64]Product, today Day) (out []Check) {
	ch := b.channels[l.ChannelID]
	add := func(stop bool, p Product, format string, args ...any) {
		label := ""
		if p.ID != 0 {
			label = p.Label()
		}
		out = append(out, Check{Error: stop, Product: label, Text: fmt.Sprintf(format, args...)})
	}
	none := Product{}
	if len(lines) == 0 {
		add(true, none, "The list has no prices.")
	}
	if l.From < today {
		add(true, none, "The first day %s is in the past. Orders of that time already have their price.", l.From.Text())
	}
	if !ch.Active {
		add(true, none, "The channel %s is not active.", ch.Code)
	}
	for _, x := range b.lists[l.ChannelID] {
		if x.ID != l.ID && x.Kind == Standard && l.Kind == Standard && x.From == l.From {
			add(false, none, "%s starts on the same day. The list that is approved last replaces the other one completely.", x.Number())
		}
	}
	byProduct := map[int64][]Line{}
	for _, x := range lines {
		byProduct[x.ProductID] = append(byProduct[x.ProductID], x)
	}
	ids := make([]int64, 0, len(byProduct))
	for id := range byProduct {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return products[ids[i]].Code < products[ids[j]].Code })
	notice := today.Until(l.From)
	for _, id := range ids {
		p, tiers := products[id], byProduct[id]
		sort.Slice(tiers, func(i, j int) bool { return tiers[i].MinQty < tiers[j].MinQty })
		if !p.Active {
			add(true, p, "The product is not active.")
		}
		if l.Kind == Standard && tiers[0].MinQty != 1 {
			add(true, p, "The first price is for %d units. A standard list needs a price from 1 unit.", tiers[0].MinQty)
		}
		for i, x := range tiers {
			from := ""
			if x.MinQty > 1 {
				from = fmt.Sprintf(" from %d units", x.MinQty)
			}
			if i > 0 && x.Price >= tiers[i-1].Price {
				add(true, p, "The price%s is not lower than the price for a smaller quantity.", from)
			}
			if m, ok := ch.Margin(x.Price, p); !ok {
				if i == 0 {
					add(false, p, "No cost is entered, so the margin is not known.")
				}
			} else if m < 0 {
				add(false, p, "The price%s is below cost: margin %.1f%%.", from, m)
			} else if m < ch.Floor {
				add(false, p, "The margin%s is %.1f%%, below the floor of %.1f%%.", from, m, ch.Floor)
			}
			old, ok := b.search(l.ChannelID, id, l.From, x.MinQty, false)
			if !ok {
				continue
			}
			change := (x.Price.Float()/old.Line.Price.Float() - 1) * 100
			if l.Kind == Temporary {
				if change >= 0 {
					add(false, p, "The temporary price%s is not lower than the standard price %s.", from, ch.Price(old.Line.Price))
				}
				continue
			}
			if ch.MaxChange > 0 && (change > ch.MaxChange || change < -ch.MaxChange) {
				add(false, p, "The price%s changes by %+.1f%%, more than the limit of %.1f%%.", from, change, ch.MaxChange)
			}
			if change > 0 && notice < ch.NoticeDays {
				add(false, p, "The price%s rises with %d days of notice. The channel has %d.", from, max(notice, 0), ch.NoticeDays)
			}
		}
		if l.Kind == Temporary {
			b.checkHidden(l, p, tiers, add)
			for _, x := range b.lists[l.ChannelID] {
				if x.ID != l.ID && x.Kind == Temporary && x.From <= l.To && l.From <= x.To && len(b.lines[x.ID][id]) > 0 {
					add(false, p, "%s also has a temporary price from %s to %s. The one that starts later goes first.", x.Number(), x.From.Text(), x.To.Text())
				}
			}
		}
	}
	if l.Kind == Standard {
		if old, ok := b.standard(l.ChannelID, l.From); ok && old.ID != l.ID {
			missing := []Product{}
			for id := range b.lines[old.ID] {
				if p := products[id]; p.Active && byProduct[id] == nil {
					missing = append(missing, p)
				}
			}
			sort.Slice(missing, func(i, j int) bool { return missing[i].Code < missing[j].Code })
			for _, p := range missing {
				add(false, p, "The product is in %s but not in this list. It loses its price here on %s.", old.Number(), l.From.Text())
			}
		}
	}
	return out
}

// checkHidden finds quantity prices of the standard list that a temporary list
// would hide although they are lower.
func (b *book) checkHidden(l List, p Product, tiers []Line, add func(bool, Product, string, ...any)) {
	old, ok := b.standard(l.ChannelID, l.From)
	if !ok {
		return
	}
	ch := b.channels[l.ChannelID]
	for _, x := range b.lines[old.ID][p.ID] {
		own, hit := tier(tiers, x.MinQty)
		if hit && x.MinQty > own.MinQty && own.Price > x.Price {
			add(false, p, "From %d units the standard price %s is lower, but the temporary price %s goes first.", x.MinQty, ch.Price(x.Price), ch.Price(own.Price))
		}
	}
}
