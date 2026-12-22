package handlers

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"zenvosoft.com/price-list-manager/internal/domain"
	"zenvosoft.com/price-list-manager/internal/platform/fault"
	"zenvosoft.com/price-list-manager/internal/platform/web"
)

type apiTier struct {
	FromQty int64  `json:"from_qty"`
	Price   string `json:"price"`
	List    string `json:"list"`
}

// apiPrice answers one price question. A product without a price is an answer
// too, so that the caller does not take it for a failure and retry.
func (h *handler) apiPrice(c *web.Ctx) error {
	ch, err := h.svc.ChannelByCode(c.Query("channel"))
	if err != nil {
		return err
	}
	on, err := day(c, "date")
	if err != nil {
		return err
	}
	qty := int64(1)
	if q := c.Query("qty"); q != "" {
		if qty, err = strconv.ParseInt(q, 10, 64); err != nil || qty < 1 || qty > 100_000_000 {
			return fault.Invalid("qty", "qty must be a whole number from 1.")
		}
	}
	a, err := h.svc.Ask(ch.ID, c.Query("sku"), on, qty)
	if err != nil {
		return err
	}
	out := struct {
		Found    bool     `json:"found"`
		Channel  string   `json:"channel"`
		SKU      string   `json:"sku"`
		Date     string   `json:"date"`
		Qty      int64    `json:"qty"`
		Price    string   `json:"price,omitempty"`
		Currency string   `json:"currency"`
		InclTax  bool     `json:"incl_tax"`
		FromQty  int64    `json:"from_qty,omitempty"`
		List     string   `json:"list,omitempty"`
		Searched []string `json:"searched"`
	}{Found: a.Found, Channel: ch.Code, SKU: a.Product.Code, Date: string(on), Qty: qty, Currency: ch.Currency, InclTax: ch.InclTax, Searched: a.Steps}
	if a.Found {
		out.Price, out.FromQty, out.List = ch.Amount(a.Line.Price), a.Line.MinQty, a.List.Number()
	}
	return c.JSON(http.StatusOK, out)
}

// apiPrices returns the complete price list of a channel on a day.
func (h *handler) apiPrices(c *web.Ctx) error {
	ch, err := h.svc.ChannelByCode(c.Query("channel"))
	if err != nil {
		return err
	}
	on, err := day(c, "date")
	if err != nil {
		return err
	}
	r, err := h.svc.Prices(ch.ID, on, "", c.Query("category"))
	if err != nil {
		return err
	}
	type product struct {
		SKU    string    `json:"sku"`
		Name   string    `json:"name"`
		GTIN   string    `json:"gtin,omitempty"`
		Prices []apiTier `json:"prices"`
	}
	out := struct {
		Channel  string    `json:"channel"`
		Date     string    `json:"date"`
		Currency string    `json:"currency"`
		InclTax  bool      `json:"incl_tax"`
		NextFrom string    `json:"next_list_from,omitempty"`
		Products []product `json:"products"`
	}{ch.Code, string(on), ch.Currency, ch.InclTax, string(r.Next.From), []product{}}
	for _, x := range r.Rows {
		p := product{SKU: x.Product.Code, Name: x.Product.Name, GTIN: x.Product.Barcode}
		for _, t := range x.Tiers {
			p.Prices = append(p.Prices, apiTier{t.MinQty, ch.Amount(t.Price), t.List.Number()})
		}
		out.Products = append(out.Products, p)
	}
	return c.JSON(http.StatusOK, out)
}

func (h *handler) apiLists(c *web.Ctx) error {
	id := int64(0)
	if c.Query("channel") != "" {
		ch, err := h.svc.ChannelByCode(c.Query("channel"))
		if err != nil {
			return err
		}
		id = ch.ID
	}
	list, err := h.svc.Lists("", id, c.Query("kind"), c.Query("state"))
	if err != nil {
		return err
	}
	type item struct {
		ID         int64      `json:"id"`
		List       string     `json:"list"`
		Name       string     `json:"name"`
		Channel    string     `json:"channel"`
		Kind       string     `json:"kind"`
		State      string     `json:"state"`
		From       string     `json:"from"`
		To         string     `json:"to,omitempty"`
		Products   int        `json:"products"`
		ApprovedAt *time.Time `json:"approved_at,omitempty"`
	}
	out := make([]item, 0, len(list))
	for _, r := range list {
		x := item{ID: r.List.ID, List: r.List.Number(), Name: r.List.Name, Channel: r.Channel.Code, Kind: r.List.Kind, State: r.Phase, From: string(r.List.From), To: string(r.List.To), Products: r.Products}
		if !r.List.ApprovedAt.IsZero() {
			x.ApprovedAt = &r.List.ApprovedAt
		}
		out = append(out, x)
	}
	return c.JSON(http.StatusOK, out)
}

// apiListCreate stores a draft from another system. People still submit and
// approve it on the page.
func (h *handler) apiListCreate(c *web.Ctx) error {
	var in struct {
		Channel string           `json:"channel"`
		Name    string           `json:"name"`
		Kind    string           `json:"kind"`
		From    string           `json:"from"`
		To      string           `json:"to"`
		Note    string           `json:"note"`
		Prices  []domain.NewLine `json:"prices"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	ch, err := h.svc.ChannelByCode(in.Channel)
	if err != nil {
		return err
	}
	if in.Kind == "" {
		in.Kind = domain.Standard
	}
	f := web.NewForm(map[string]string{"name": in.Name, "kind": in.Kind, "from": in.From, "to": in.To, "note": in.Note})
	l := domain.List{
		ChannelID: ch.ID,
		Name:      f.Text("name", "name", 100, true),
		Kind:      f.Choice("kind", "kind", words([]string{domain.Standard, domain.Temporary}), true),
		From:      formDay(f, "from", "from", true),
		To:        formDay(f, "to", "to", false),
		Note:      f.Text("note", "note", 1000, false),
	}
	if !f.OK() {
		return formFault(f)
	}
	id, err := h.svc.CreateList(c.Actor(), l, 0, in.Prices)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, map[string]any{"id": id, "state": domain.Draft, "page": listPath(id)})
}

// apiProducts takes the same CSV as the import page.
func (h *handler) apiProducts(c *web.Ctx) error {
	raw, err := io.ReadAll(c.R.Body)
	if err != nil {
		return err
	}
	added, changed, err := h.svc.ImportProducts(c.Actor(), raw)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]string{"result": fmt.Sprintf("new %d, changed %d", added, changed)})
}
