// Package handlers connects HTTP routes to the price list service.
package handlers

import (
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"zenvosoft.com/price-list-manager/internal/domain"
	"zenvosoft.com/price-list-manager/internal/platform/auth"
	"zenvosoft.com/price-list-manager/internal/platform/fault"
	"zenvosoft.com/price-list-manager/internal/platform/web"
)

type handler struct{ svc *domain.Service }

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	h := &handler{svc: svc}

	app.Page("GET /dashboard", auth.Viewer, h.home)
	app.Page("GET /prices", auth.Viewer, h.prices)
	app.Page("GET /prices.csv", auth.Viewer, h.pricesCSV)
	app.Page("GET /lookup", auth.Viewer, h.lookup)

	app.Page("GET /lists", auth.Viewer, h.listAll)
	app.Page("GET /lists/new", auth.Operator, h.listNew)
	app.Page("POST /lists/new", auth.Operator, h.listCreate)
	app.Page("GET /lists/{id}", auth.Viewer, h.listShow)
	app.Page("GET /lists/{id}/prices.csv", auth.Viewer, h.listCSV)
	app.Page("GET /lists/{id}/edit", auth.Operator, h.listEdit)
	app.Page("POST /lists/{id}/edit", auth.Operator, h.listSave)
	app.Page("POST /lists/{id}/prices", auth.Operator, h.listPrices)
	app.Page("POST /lists/{id}/add", auth.Operator, h.listAdd)
	app.Page("POST /lists/{id}/adjust", auth.Operator, h.listAdjust)
	app.Page("POST /lists/{id}/import", auth.Operator, h.listImport)
	app.Page("POST /lists/{id}/submit", auth.Operator, h.listSubmit)
	app.Page("POST /lists/{id}/delete", auth.Operator, h.listDelete)
	app.Page("POST /lists/{id}/send-back", auth.Supervisor, h.listSendBack)
	app.Page("POST /lists/{id}/approve", auth.Supervisor, h.listApprove)
	app.Page("POST /lists/{id}/withdraw", auth.Supervisor, h.listWithdraw)
	app.Page("POST /lists/{id}/end", auth.Supervisor, h.listEnd)

	app.Page("GET /compare", auth.Operator, h.compare)
	app.Page("GET /compare.csv", auth.Operator, h.compareCSV)

	app.Page("GET /products", auth.Viewer, h.productList)
	app.Page("GET /products.csv", auth.Operator, h.productCSV)
	app.Page("GET /products/new", auth.Operator, h.productNew)
	app.Page("POST /products/new", auth.Operator, h.productSave)
	app.Page("GET /products/import", auth.Operator, h.productImportForm)
	app.Page("POST /products/import", auth.Operator, h.productImport)
	app.Page("GET /products/{id}", auth.Viewer, h.productShow)
	app.Page("GET /products/{id}/edit", auth.Operator, h.productEdit)
	app.Page("POST /products/{id}/edit", auth.Operator, h.productSave)

	app.Page("GET /channels", auth.Viewer, h.channelList)
	app.Page("GET /channels/new", auth.Supervisor, h.channelNew)
	app.Page("POST /channels/new", auth.Supervisor, h.channelSave)
	app.Page("GET /channels/{id}", auth.Viewer, h.channelShow)
	app.Page("GET /channels/{id}/edit", auth.Supervisor, h.channelEdit)
	app.Page("POST /channels/{id}/edit", auth.Supervisor, h.channelSave)
	app.Page("POST /channels/{id}/publish", auth.Supervisor, h.publish)
	app.Page("POST /channels/{id}/unpublish", auth.Supervisor, h.unpublish)

	app.Page("GET /settings", auth.Supervisor, h.settings)
	app.Page("POST /settings", auth.Supervisor, h.settingsSave)

	app.Public("GET /published", h.published)

	app.API("GET /api/v1/price", auth.Viewer, h.apiPrice)
	app.API("GET /api/v1/prices", auth.Viewer, h.apiPrices)
	app.API("GET /api/v1/lists", auth.Viewer, h.apiLists)
	app.API("POST /api/v1/lists", auth.Operator, h.apiListCreate)
	app.API("POST /api/v1/products", auth.Operator, h.apiProducts)
}

// formFault turns the errors of a small form into one message.
func formFault(f *web.Form) error {
	msgs := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		msgs = append(msgs, m)
	}
	sort.Strings(msgs)
	return fault.Invalid("", "%s", strings.Join(msgs, " "))
}

func dec(v float64) string { return web.FormatFloat(math.Round(v*100)/100 + 0) }

// optionalID returns the id in the path, or zero on a page for a new record.
func optionalID(c *web.Ctx) (int64, error) {
	if c.R.PathValue("id") == "" {
		return 0, nil
	}
	return c.PathID()
}

// act runs an action of a small form and goes to the page that do returns.
func act(c *web.Ctx, do func(id int64, f *web.Form) (to, message string, err error)) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	to, message, err := do(id, c.Form())
	if err != nil {
		return err
	}
	return c.Redirect(to, "ok", message)
}

func listPath(id int64) string { return fmt.Sprintf("/lists/%d", id) }

// day reads a date from the address; an empty one means today.
func day(c *web.Ctx, name string) (domain.Day, error) {
	if c.Query(name) == "" {
		return domain.Today(), nil
	}
	f := web.NewForm(map[string]string{name: c.Query(name)})
	t := f.Date(name, "Date", true)
	if !f.OK() {
		return "", formFault(f)
	}
	return domain.DayOf(t), nil
}

func formDay(f *web.Form, name, label string, required bool) domain.Day {
	return domain.DayOf(f.Date(name, label, required))
}

func channelOptions(list []domain.Channel, onlyActive bool) (out []web.Option) {
	for _, c := range list {
		if c.Active || !onlyActive {
			out = append(out, web.Option{Value: web.IDString(c.ID), Label: c.Label()})
		}
	}
	return out
}

func words(list []string) (out []web.Option) {
	for _, x := range list {
		out = append(out, web.Option{Value: x, Label: strings.ToUpper(x[:1]) + x[1:]})
	}
	return out
}

func names(list []string) (out []web.Option) {
	for _, x := range list {
		out = append(out, web.Option{Value: x, Label: x})
	}
	return out
}

func (h *handler) home(c *web.Ctx) error {
	d, err := h.svc.Home()
	if err != nil {
		return err
	}
	return c.Render("work", "Overview", d)
}

// pricePage is a price list for a channel and a day.
type pricePage struct {
	F          *web.Form
	Channels   []web.Option
	Categories []web.Option
	R          domain.Resolved
	Rows       []domain.PriceRow
	Pager      web.Pager
	Export     string
}

func (h *handler) loadPrices(c *web.Ctx) (d pricePage, err error) {
	d.F = web.NewForm(map[string]string{"channel": c.Query("channel"), "day": c.Query("day"), "q": c.Query("q"), "category": c.Query("category")})
	list, err := h.svc.Channels()
	if err != nil {
		return d, err
	}
	d.Channels = channelOptions(list, true)
	if len(d.Channels) == 0 {
		return d, nil
	}
	if d.F.Get("channel") == "" {
		d.F.Values.Set("channel", d.Channels[0].Value)
	}
	on, err := day(c, "day")
	if err != nil {
		return d, err
	}
	d.F.Values.Set("day", string(on))
	id := d.F.ID("channel", "Channel", true)
	if !d.F.OK() {
		return d, formFault(d.F)
	}
	if d.R, err = h.svc.Prices(id, on, c.Query("q"), c.Query("category")); err != nil {
		return d, err
	}
	_, cats, err := h.svc.Products("", "", "")
	d.Categories = names(cats)
	d.Export = "/prices.csv?" + url.Values{"channel": {d.F.Get("channel")}, "day": {string(on)}, "q": {c.Query("q")}, "category": {c.Query("category")}}.Encode()
	return d, err
}

func (h *handler) prices(c *web.Ctx) error {
	d, err := h.loadPrices(c)
	if err != nil {
		return err
	}
	d.Rows, d.Pager = web.Paginate(c, d.R.Rows, 50)
	return c.Render("prices", "Prices by date", d)
}

func (h *handler) pricesCSV(c *web.Ctx) error {
	d, err := h.loadPrices(c)
	if err != nil {
		return err
	}
	tax := "excluding tax"
	if d.R.Channel.InclTax {
		tax = "including tax"
	}
	var rows [][]string
	for _, r := range d.R.Rows {
		for _, t := range r.Tiers {
			rows = append(rows, []string{r.Product.Code, r.Product.Name, r.Product.Barcode, fmt.Sprint(r.Product.Pack), fmt.Sprint(t.MinQty), d.R.Channel.Amount(t.Price), d.R.Channel.Currency, tax, string(d.R.Day), t.List.Number()})
		}
	}
	return c.CSV("prices.csv", []string{"sku", "name", "gtin", "pack", "from_qty", "price", "currency", "tax", "valid_on", "list"}, rows)
}

func (h *handler) lookup(c *web.Ctx) error {
	list, err := h.svc.Channels()
	if err != nil {
		return err
	}
	d := struct {
		F        *web.Form
		Channels []web.Option
		A        *domain.Answer
	}{F: web.NewForm(map[string]string{"channel": c.Query("channel"), "sku": c.Query("sku"), "day": c.Query("day"), "qty": c.Query("qty")}), Channels: channelOptions(list, true)}
	if d.F.Get("day") == "" {
		d.F.Values.Set("day", string(domain.Today()))
	}
	if d.F.Get("qty") == "" {
		d.F.Values.Set("qty", "1")
	}
	if c.Query("sku") == "" {
		return c.Render("lookup", "Find a price", d)
	}
	id := d.F.ID("channel", "Channel", true)
	on := formDay(d.F, "day", "Date", true)
	qty := d.F.Int("qty", "Quantity", 1, 100_000_000, true)
	if d.F.OK() {
		a, err := h.svc.Ask(id, d.F.Get("sku"), on, qty)
		if err == nil {
			d.A = &a
			return c.Render("lookup", "Find a price", d)
		}
		if !d.F.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("lookup", "Find a price", d)
}

type comparePage struct {
	F          *web.Form
	Categories []web.Option
	Show       []web.Option
	R          domain.Comparison
	Rows       []domain.CompareRow
	Pager      web.Pager
	Export     string
}

func (h *handler) loadCompare(c *web.Ctx) (d comparePage, err error) {
	on, err := day(c, "day")
	if err != nil {
		return d, err
	}
	d.F = web.NewForm(map[string]string{"day": string(on), "category": c.Query("category"), "show": c.Query("show")})
	d.Show = []web.Option{{Value: "wide", Label: "Wide differences"}, {Value: "low", Label: "Below the margin floor"}, {Value: "gaps", Label: "Without a price somewhere"}}
	if d.R, err = h.svc.Compare(on, c.Query("category"), c.Query("show")); err != nil {
		return d, err
	}
	_, cats, err := h.svc.Products("", "", "")
	d.Categories = names(cats)
	d.Export = "/compare.csv?" + url.Values{"day": {string(on)}, "category": {c.Query("category")}, "show": {c.Query("show")}}.Encode()
	return d, err
}

func (h *handler) compare(c *web.Ctx) error {
	d, err := h.loadCompare(c)
	if err != nil {
		return err
	}
	d.Rows, d.Pager = web.Paginate(c, d.R.Rows, 50)
	return c.Render("compare", "Compare channels", d)
}

func (h *handler) compareCSV(c *web.Ctx) error {
	d, err := h.loadCompare(c)
	if err != nil {
		return err
	}
	head := []string{"sku", "name", "category", "cost"}
	for _, ch := range d.R.Channels {
		head = append(head, ch.Code+" price", ch.Code+" net "+d.R.Settings.Currency, ch.Code+" margin %")
	}
	head = append(head, "spread %")
	var rows [][]string
	for _, r := range d.R.Rows {
		row := []string{r.Product.Code, r.Product.Name, r.Product.Category, r.Product.CostText()}
		for _, x := range r.Cells {
			if !x.Found {
				row = append(row, "", "", "")
				continue
			}
			margin := ""
			if x.HasCost {
				margin = dec(x.Margin)
			}
			row = append(row, x.Price, dec(x.Net), margin)
		}
		rows = append(rows, append(row, dec(r.Spread)))
	}
	return c.CSV("comparison.csv", head, rows)
}

// published shows the price list of one channel to customers without a sign-in.
func (h *handler) published(c *web.Ctx) error {
	on, err := day(c, "day")
	if err != nil {
		return err
	}
	preview := int64(0)
	if c.User.Can(auth.Viewer) {
		preview, _ = strconv.ParseInt(c.Query("channel"), 10, 64)
	}
	r, err := h.svc.Published(c.Query("key"), preview, on)
	if err != nil {
		return err
	}
	c.W.Header().Set("X-Robots-Tag", "noindex")
	d := struct {
		R       domain.Resolved
		Key     string
		Preview int64
		Changed bool
	}{R: r, Key: c.Query("key"), Preview: preview}
	for _, x := range r.Rows {
		d.Changed = d.Changed || x.Changes || x.Leaves
	}
	return c.Render("published", "Price list "+r.Channel.Name, d)
}

func (h *handler) settings(c *web.Ctx) error {
	x, err := h.svc.Settings()
	if err != nil {
		return err
	}
	return c.Render("settings", "Settings", web.NewForm(map[string]string{"company": x.Company, "contact": x.Contact, "currency": x.Currency, "spread": dec(x.Spread)}))
}

func (h *handler) settingsSave(c *web.Ctx) error {
	f := c.Form()
	x := domain.Settings{
		Company:  f.Text("company", "Company", 120, true),
		Contact:  f.Text("contact", "Contact", 200, false),
		Currency: f.Text("currency", "Currency", 3, true),
		Spread:   f.Float("spread", "Difference", 0, 1000, true),
	}
	if f.OK() {
		err := h.svc.SaveSettings(c.Actor(), x)
		if err == nil {
			return c.Redirect("/settings", "ok", "Settings saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("settings", "Settings", f)
}
