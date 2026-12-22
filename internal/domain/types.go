// Package domain holds channels, products and price lists, and finds the price
// that applies to a channel, a product, a date and a quantity.
package domain

import (
	"fmt"
	"strings"
	"time"

	"zenvosoft.com/price-list-manager/internal/platform/store"
)

// States of a price list. What an approved list does today (planned, in force,
// replaced, ended) follows from its dates and is never stored.
//
//	draft -> submitted -> approved -> withdrawn (only before its first day)
//	submitted -> draft (sent back)
const (
	Draft     = "draft"
	Submitted = "submitted"
	Approved  = "approved"
	Withdrawn = "withdrawn"
)

// Phases of an approved list on a date.
const (
	Planned  = "planned"
	InForce  = "in force"
	Replaced = "replaced"
	Ended    = "ended"
)

// Kinds of list. A standard list is complete and applies until the next one. A
// temporary list goes before it for a period and for its own products only.
const (
	Standard  = "standard"
	Temporary = "temporary"
)

// Tax classes of products. The rates belong to the channel.
const (
	TaxStandard = "standard"
	TaxReduced  = "reduced"
	TaxZero     = "zero"
)

// Settings of the company.
type Settings struct {
	store.Meta
	Company  string  `json:"company"`
	Contact  string  `json:"contact"`  // shown on published lists
	Currency string  `json:"currency"` // of costs and comparisons
	Spread   float64 `json:"spread"`   // allowed price difference between channels in %
}

// Channel is a way to sell: a kind of trade, a country, or one key account.
type Channel struct {
	store.Meta
	Code        string  `json:"code"`
	Name        string  `json:"name"`
	Currency    string  `json:"currency"`
	Decimals    int     `json:"decimals"`
	Rate        float64 `json:"rate"` // company currency for one unit of this currency
	InclTax     bool    `json:"incl_tax"`
	TaxStandard float64 `json:"tax_standard"` // %
	TaxReduced  float64 `json:"tax_reduced"`
	ParentID    int64   `json:"parent_id"` // prices for products without an own price
	Rounding    string  `json:"rounding"`
	Floor       float64 `json:"floor"`      // lowest margin in % without an explanation
	MaxChange   float64 `json:"max_change"` // largest change in % without an explanation; 0 = not checked
	NoticeDays  int     `json:"notice_days"`
	LinkKey     string  `json:"link_key"` // secret part of the published address; empty = not published
	Active      bool    `json:"active"`
}

// Label is the code and name together.
func (c Channel) Label() string { return c.Code + " " + c.Name }

// Price prints an amount in the currency of the channel.
func (c Channel) Price(m Money) string { return m.Text(c.Decimals) + " " + c.Currency }

// Amount prints an amount without the currency.
func (c Channel) Amount(m Money) string { return m.Text(c.Decimals) }

func (c Channel) taxRate(class string) float64 {
	switch class {
	case TaxStandard:
		return c.TaxStandard
	case TaxReduced:
		return c.TaxReduced
	}
	return 0
}

// Net is the price without tax in the company currency, per unit.
//
//	net = price ÷ (1 + tax ÷ 100) × rate      if prices include tax
//	net = price × rate                        otherwise
func (c Channel) Net(m Money, p Product) float64 {
	net := m.Float()
	if c.InclTax {
		net /= 1 + c.taxRate(p.TaxClass)/100
	}
	return net * c.Rate
}

// Margin is (net price − cost) ÷ net price × 100. ok is false without a cost.
func (c Channel) Margin(m Money, p Product) (pct float64, ok bool) {
	net := c.Net(m, p)
	if p.Cost <= 0 || net <= 0 {
		return 0, false
	}
	return (net - p.Cost.Float()) / net * 100, true
}

// Product is something with a price.
type Product struct {
	store.Meta
	Code     string `json:"code"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Barcode  string `json:"barcode"`
	Pack     int64  `json:"pack"` // units in a case, information for the reader
	TaxClass string `json:"tax_class"`
	Cost     Money  `json:"cost"` // per unit, company currency, without tax
	Active   bool   `json:"active"`
}

// Label is the code and name together.
func (p Product) Label() string { return p.Code + " " + p.Name }

// CostText is the cost, or a dash.
func (p Product) CostText() string {
	if p.Cost == 0 {
		return "–"
	}
	return strings.TrimSuffix(p.Cost.Text(4), "00")
}

// List is one price list for one channel.
type List struct {
	store.Meta
	ChannelID   int64     `json:"channel_id"`
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	From        Day       `json:"from"` // first day
	To          Day       `json:"to"`   // last day of a temporary list, included
	Status      string    `json:"status"`
	Note        string    `json:"note"`
	Reason      string    `json:"reason"` // explanation of the warnings
	PreparedBy  string    `json:"prepared_by"`
	SubmittedBy string    `json:"submitted_by"`
	SubmittedAt time.Time `json:"submitted_at"`
	SentBack    string    `json:"sent_back"`
	ApprovedBy  string    `json:"approved_by"`
	ApprovedAt  time.Time `json:"approved_at"`
}

// Number is the list number.
func (l List) Number() string { return fmt.Sprintf("PL-%05d", l.ID) }

// Period is the readable time of the list.
func (l List) Period() string {
	if l.Kind == Temporary {
		return l.From.Text() + " to " + l.To.Text()
	}
	return "from " + l.From.Text()
}

// Line is the price of a product from a quantity on.
type Line struct {
	store.Meta
	ListID    int64 `json:"list_id"`
	ProductID int64 `json:"product_id"`
	MinQty    int64 `json:"min_qty"` // 1 or more
	Price     Money `json:"price"`
}

func same(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}
