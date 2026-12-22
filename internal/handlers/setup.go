package handlers

import (
	"fmt"
	"net/url"
	"strings"

	"zenvosoft.com/price-list-manager/internal/domain"
	"zenvosoft.com/price-list-manager/internal/platform/store"
	"zenvosoft.com/price-list-manager/internal/platform/web"
)

var taxClasses = []web.Option{{Value: domain.TaxStandard, Label: "Standard rate"}, {Value: domain.TaxReduced, Label: "Reduced rate"}, {Value: domain.TaxZero, Label: "No tax"}}

func (h *handler) productList(c *web.Ctx) error {
	list, cats, err := h.svc.Products(c.Query("q"), c.Query("category"), c.Query("state"))
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{"q": c.Query("q"), "category": c.Query("category"), "state": c.Query("state")})
	rows, pager := web.Paginate(c, list, 50)
	return c.Render("products", "Products", struct {
		F                  *web.Form
		Categories, States []web.Option
		Rows               []domain.Product
		Pager              web.Pager
		Export             string
	}{f, names(cats), []web.Option{{Value: "inactive", Label: "Not active"}, {Value: "all", Label: "All"}}, rows, pager,
		"/products.csv?" + url.Values{"q": {c.Query("q")}, "category": {c.Query("category")}, "state": {c.Query("state")}}.Encode()})
}

func (h *handler) productCSV(c *web.Ctx) error {
	list, _, err := h.svc.Products(c.Query("q"), c.Query("category"), c.Query("state"))
	if err != nil {
		return err
	}
	var rows [][]string
	for _, p := range list {
		cost := ""
		if p.Cost > 0 {
			cost = p.CostText()
		}
		rows = append(rows, []string{p.Code, p.Name, p.Category, p.Barcode, fmt.Sprint(p.Pack), p.TaxClass, cost})
	}
	return c.CSV("products.csv", domain.ProductColumns, rows)
}

type productForm struct {
	F        *web.Form
	ID       int64
	Taxes    []web.Option
	Currency string
}

func (h *handler) productForm(f *web.Form, id int64) (productForm, error) {
	x, err := h.svc.Settings()
	return productForm{F: f, ID: id, Taxes: taxClasses, Currency: x.Currency}, err
}

func (h *handler) productNew(c *web.Ctx) error {
	d, err := h.productForm(web.NewForm(map[string]string{"pack": "1", "tax_class": domain.TaxStandard, "active": "on"}), 0)
	if err != nil {
		return err
	}
	return c.Render("product_form", "New product", d)
}

func (h *handler) productEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.ProductDetail(id)
	if err != nil {
		return err
	}
	p := v.Product
	f := web.NewForm(map[string]string{"code": p.Code, "name": p.Name, "category": p.Category, "barcode": p.Barcode, "pack": fmt.Sprint(p.Pack), "tax_class": p.TaxClass, "active": web.Checked(p.Active)})
	if p.Cost > 0 {
		f.Values.Set("cost", p.CostText())
	}
	d, err := h.productForm(f, id)
	if err != nil {
		return err
	}
	return c.Render("product_form", "Edit product", d)
}

func (h *handler) productSave(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	p := domain.Product{
		Meta:     store.Meta{ID: id},
		Code:     f.Text("code", "Code", 40, true),
		Name:     f.Text("name", "Name", 120, true),
		Category: f.Text("category", "Category", 60, false),
		Barcode:  strings.ReplaceAll(f.Text("barcode", "GTIN", 20, false), " ", ""),
		Pack:     f.Int("pack", "Units in a case", 1, 1_000_000, true),
		TaxClass: f.Choice("tax_class", "Tax", taxClasses, true),
		Active:   f.Bool("active"),
	}
	if text := f.Get("cost"); text != "" {
		if p.Cost, err = domain.ParseMoney(text, 4); err != nil {
			f.Fail("cost", "Cost: "+err.Error()+".")
		}
	}
	if f.OK() {
		saved, err := h.svc.SaveProduct(c.Actor(), p)
		if err == nil {
			return c.Redirect(fmt.Sprintf("/products/%d", saved), "ok", "Product saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := h.productForm(f, id)
	if err != nil {
		return err
	}
	return c.RenderInvalid("product_form", "Product", d)
}

func (h *handler) productImportForm(c *web.Ctx) error {
	return c.Render("product_import", "Import products", web.NewForm(nil))
}

func (h *handler) productImport(c *web.Ctx) error {
	f := c.Form()
	raw, err := imported(c, f)
	if err == nil {
		added, changed := 0, 0
		if added, changed, err = h.svc.ImportProducts(c.Actor(), raw); err == nil {
			return c.Redirect("/products", "ok", fmt.Sprintf("Imported. New: %d, changed: %d.", added, changed))
		}
	}
	if !f.Absorb(err) {
		return err
	}
	return c.RenderInvalid("product_import", "Import products", f)
}

func (h *handler) productShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.ProductDetail(id)
	if err != nil {
		return err
	}
	x, err := h.svc.Settings()
	if err != nil {
		return err
	}
	return c.Render("product", v.Product.Label(), struct {
		domain.ProductView
		Currency string
		Today    domain.Day
	}{v, x.Currency, domain.Today()})
}

func (h *handler) channelList(c *web.Ctx) error {
	list, err := h.svc.Channels()
	if err != nil {
		return err
	}
	parents := map[int64]string{}
	for _, x := range list {
		parents[x.ID] = x.Code
	}
	return c.Render("channels", "Channels", struct {
		List    []domain.Channel
		Parents map[int64]string
	}{list, parents})
}

type channelForm struct {
	F         *web.Form
	ID        int64
	Parents   []web.Option
	Roundings []web.Option
	Currency  string
}

func (h *handler) channelForm(f *web.Form, id int64) (d channelForm, err error) {
	d = channelForm{F: f, ID: id, Roundings: roundings()}
	list, err := h.svc.Channels()
	if err != nil {
		return d, err
	}
	for _, o := range channelOptions(list, true) {
		if o.Value != web.IDString(id) {
			d.Parents = append(d.Parents, o)
		}
	}
	x, err := h.svc.Settings()
	d.Currency = x.Currency
	return d, err
}

func (h *handler) channelNew(c *web.Ctx) error {
	d, err := h.channelForm(web.NewForm(map[string]string{"decimals": "2", "rate": "1", "rounding": "exact", "floor": "20", "max_change": "15", "notice_days": "30", "active": "on"}), 0)
	if err != nil {
		return err
	}
	d.F.Values.Set("currency", d.Currency)
	return c.Render("channel_form", "New channel", d)
}

func (h *handler) channelEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	x, err := h.svc.Channel(id)
	if err != nil {
		return err
	}
	d, err := h.channelForm(web.NewForm(map[string]string{"code": x.Code, "name": x.Name, "currency": x.Currency, "decimals": fmt.Sprint(x.Decimals), "rate": web.FormatFloat(x.Rate),
		"incl_tax": web.Checked(x.InclTax), "tax_standard": web.FormatFloat(x.TaxStandard), "tax_reduced": web.FormatFloat(x.TaxReduced), "parent_id": web.IDString(x.ParentID),
		"rounding": x.Rounding, "floor": web.FormatFloat(x.Floor), "max_change": web.FormatFloat(x.MaxChange), "notice_days": fmt.Sprint(x.NoticeDays), "active": web.Checked(x.Active)}), id)
	if err != nil {
		return err
	}
	return c.Render("channel_form", "Edit channel", d)
}

func (h *handler) channelSave(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	x := domain.Channel{
		Meta:        store.Meta{ID: id},
		Code:        f.Text("code", "Code", 20, true),
		Name:        f.Text("name", "Name", 80, true),
		Currency:    f.Text("currency", "Currency", 3, true),
		Decimals:    int(f.Int("decimals", "Decimals", 0, 4, true)),
		Rate:        f.Float("rate", "Rate", 0.000001, 1_000_000, true),
		InclTax:     f.Bool("incl_tax"),
		TaxStandard: f.Float("tax_standard", "Standard tax rate", 0, 100, false),
		TaxReduced:  f.Float("tax_reduced", "Reduced tax rate", 0, 100, false),
		ParentID:    f.ID("parent_id", "Channel above", false),
		Rounding:    f.Choice("rounding", "Rounding", roundings(), true),
		Floor:       f.Float("floor", "Lowest margin", -100, 99, false),
		MaxChange:   f.Float("max_change", "Largest change", 0, 1000, false),
		NoticeDays:  int(f.Int("notice_days", "Notice", 0, 365, false)),
		Active:      f.Bool("active"),
	}
	if f.OK() {
		saved, err := h.svc.SaveChannel(c.Actor(), x)
		if err == nil {
			return c.Redirect(fmt.Sprintf("/channels/%d", saved), "ok", "Channel saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := h.channelForm(f, id)
	if err != nil {
		return err
	}
	return c.RenderInvalid("channel_form", "Channel", d)
}

func (h *handler) channelShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.ChannelDetail(id)
	if err != nil {
		return err
	}
	x, err := h.svc.Settings()
	if err != nil {
		return err
	}
	scheme := "http://"
	if c.R.TLS != nil {
		scheme = "https://"
	}
	return c.Render("channel", v.Channel.Label(), struct {
		domain.ChannelView
		Base  string
		Local string
	}{v, x.Currency, scheme + c.R.Host})
}

func (h *handler) publish(c *web.Ctx) error {
	return act(c, func(id int64, _ *web.Form) (string, string, error) {
		return fmt.Sprintf("/channels/%d", id), "Published. Send the address to your customers. An older address no longer works.", h.svc.Publish(c.Actor(), id, true)
	})
}

func (h *handler) unpublish(c *web.Ctx) error {
	return act(c, func(id int64, _ *web.Form) (string, string, error) {
		return fmt.Sprintf("/channels/%d", id), "The address no longer works.", h.svc.Publish(c.Actor(), id, false)
	})
}
