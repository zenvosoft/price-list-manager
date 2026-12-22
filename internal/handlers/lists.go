package handlers

import (
	"fmt"
	"strconv"
	"strings"

	"zenvosoft.com/price-list-manager/internal/domain"
	"zenvosoft.com/price-list-manager/internal/platform/fault"
	"zenvosoft.com/price-list-manager/internal/platform/web"
)

var phases = []string{domain.Draft, domain.Submitted, domain.Planned, domain.InForce, domain.Replaced, domain.Ended, domain.Withdrawn}

func (h *handler) listAll(c *web.Ctx) error {
	channels, err := h.svc.Channels()
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{"q": c.Query("q"), "channel": c.Query("channel"), "kind": c.Query("kind"), "phase": c.Query("phase")})
	list, err := h.svc.Lists(c.Query("q"), f.ID("channel", "Channel", false), c.Query("kind"), c.Query("phase"))
	if err != nil {
		return err
	}
	rows, pager := web.Paginate(c, list, 25)
	return c.Render("lists", "Price lists", struct {
		F                       *web.Form
		Channels, Kinds, Phases []web.Option
		Rows                    []domain.ListRow
		Pager                   web.Pager
	}{f, channelOptions(channels, false), words([]string{domain.Standard, domain.Temporary}), words(phases), rows, pager})
}

type listForm struct {
	F        *web.Form
	Channels []web.Option
	Kinds    []web.Option
	Copies   []web.Option
}

func (h *handler) listForm(f *web.Form) (d listForm, err error) {
	d = listForm{F: f, Kinds: []web.Option{{Value: domain.Standard, Label: "Standard: complete, applies until the next one"}, {Value: domain.Temporary, Label: "Temporary: goes first for some products and days"}}}
	channels, err := h.svc.Channels()
	if err != nil {
		return d, err
	}
	d.Channels = channelOptions(channels, true)
	list, err := h.svc.Lists("", 0, "", "")
	for _, r := range list {
		if r.Products > 0 && len(d.Copies) < 200 {
			d.Copies = append(d.Copies, web.Option{Value: web.IDString(r.List.ID), Label: fmt.Sprintf("%s %s, %s, %s", r.List.Number(), r.Channel.Code, r.List.Name, r.List.Period())})
		}
	}
	return d, err
}

func (h *handler) listNew(c *web.Ctx) error {
	d, err := h.listForm(web.NewForm(map[string]string{"channel_id": c.Query("channel"), "copy_of": c.Query("copy"), "kind": domain.Standard}))
	if err != nil {
		return err
	}
	return c.Render("list_form", "New price list", d)
}

func (h *handler) listCreate(c *web.Ctx) error {
	f := c.Form()
	l := domain.List{
		ChannelID: f.ID("channel_id", "Channel", true),
		Name:      f.Text("name", "Name", 100, true),
		Kind:      f.Choice("kind", "Kind", words([]string{domain.Standard, domain.Temporary}), true),
		From:      formDay(f, "from", "First day", true),
		To:        formDay(f, "to", "Last day", false),
		Note:      f.Text("note", "Note", 1000, false),
	}
	copyOf := f.ID("copy_of", "Copy", false)
	if f.OK() {
		id, err := h.svc.CreateList(c.Actor(), l, copyOf, nil)
		if err == nil {
			return c.Redirect(listPath(id), "ok", "Draft created. Enter the prices, then submit it.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := h.listForm(f)
	if err != nil {
		return err
	}
	return c.RenderInvalid("list_form", "New price list", d)
}

func (h *handler) listShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.ListDetail(id, c.Actor())
	if err != nil {
		return err
	}
	products, cats, err := h.svc.Products("", "", "")
	if err != nil {
		return err
	}
	d := struct {
		domain.ListView
		F          *web.Form
		Rows       []domain.LineView
		Pager      web.Pager
		Goods      []web.Option
		Categories []web.Option
		Roundings  []web.Option
		Modes      []web.Option
	}{ListView: v, F: web.NewForm(map[string]string{"qty": "1", "rounding": v.Channel.Rounding, "mode": domain.ByPercent}), Categories: names(cats),
		Modes: []web.Option{{Value: domain.ByPercent, Label: "Change by percent"}, {Value: domain.ByMargin, Label: "Set to a target margin"}}}
	d.Rows, d.Pager = web.Paginate(c, v.Lines, 50)
	if v.List.Status == domain.Draft {
		for _, p := range products {
			d.Goods = append(d.Goods, web.Option{Value: p.Code, Label: p.Label()})
		}
		d.Roundings = roundings()
	}
	return c.Render("list", v.List.Number(), d)
}

func roundings() (out []web.Option) {
	for _, r := range domain.Roundings {
		out = append(out, web.Option{Value: r.Key, Label: r.Label})
	}
	return out
}

func (h *handler) listCSV(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.ListDetail(id, c.Actor())
	if err != nil {
		return err
	}
	var rows [][]string
	for _, x := range v.Lines {
		rows = append(rows, []string{x.Product.Code, x.Amount, fmt.Sprint(x.Line.MinQty)})
	}
	return c.CSV(v.List.Number()+".csv", domain.PriceColumns, rows)
}

func (h *handler) listEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.ListDetail(id, c.Actor())
	if err != nil {
		return err
	}
	if v.List.Status != domain.Draft {
		return fault.Invalid("", "Only a draft can be changed.")
	}
	return c.Render("list_edit", "Edit "+v.List.Number(), struct {
		F *web.Form
		L domain.List
	}{web.NewForm(map[string]string{"name": v.List.Name, "from": string(v.List.From), "to": string(v.List.To), "note": v.List.Note}), v.List})
}

func (h *handler) listSave(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	name := f.Text("name", "Name", 100, true)
	from, to := formDay(f, "from", "First day", true), formDay(f, "to", "Last day", false)
	note := f.Text("note", "Note", 1000, false)
	if f.OK() {
		err := h.svc.UpdateList(c.Actor(), id, name, from, to, note)
		if err == nil {
			return c.Redirect(listPath(id), "ok", "Saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	v, err := h.svc.ListDetail(id, c.Actor())
	if err != nil {
		return err
	}
	return c.RenderInvalid("list_edit", "Edit "+v.List.Number(), struct {
		F *web.Form
		L domain.List
	}{f, v.List})
}

func (h *handler) listPrices(c *web.Ctx) error {
	return act(c, func(id int64, f *web.Form) (string, string, error) {
		version := f.Int("version", "Version", 1, 1<<60, true)
		if !f.OK() {
			return "", "", formFault(f)
		}
		prices := map[int64]string{}
		for name := range f.Values {
			if key, ok := strings.CutPrefix(name, "p"); ok {
				if n, err := strconv.ParseInt(key, 10, 64); err == nil {
					prices[n] = f.Values.Get(name)
				}
			}
		}
		n, err := h.svc.SetPrices(c.Actor(), id, version, prices)
		to := listPath(id)
		if p := f.Get("page"); p != "" && strings.Trim(p, "0123456789") == "" {
			to += "?page=" + p
		}
		if n == 0 {
			return to, "No price was changed.", err
		}
		return to, fmt.Sprintf("Saved. Prices changed: %d.", n), err
	})
}

func (h *handler) listAdd(c *web.Ctx) error {
	return act(c, func(id int64, f *web.Form) (string, string, error) {
		sku := f.Text("sku", "Product", 60, true)
		qty := f.Int("qty", "From quantity", 1, 100_000_000, true)
		price := f.Text("price", "Price", 20, true)
		if !f.OK() {
			return "", "", formFault(f)
		}
		return listPath(id), "Price saved.", h.svc.AddPrice(c.Actor(), id, sku, qty, price)
	})
}

func (h *handler) listAdjust(c *web.Ctx) error {
	return act(c, func(id int64, f *web.Form) (string, string, error) {
		mode := f.Choice("mode", "Calculation", []web.Option{{Value: domain.ByPercent}, {Value: domain.ByMargin}}, true)
		value := f.Float("value", "Percent", -100, 1000, true)
		rounding := f.Choice("rounding", "Rounding", roundings(), true)
		if !f.OK() {
			return "", "", formFault(f)
		}
		n, err := h.svc.Adjust(c.Actor(), id, f.Get("category"), mode, value, rounding)
		return listPath(id), fmt.Sprintf("Calculated. Prices changed: %d. Read them before you submit the list.", n), err
	})
}

// imported returns the CSV from the file field, or from the text field when no
// file was chosen.
func imported(c *web.Ctx, f *web.Form) ([]byte, error) {
	if text := f.Get("data"); text != "" {
		return []byte(text), nil
	}
	raw, err := c.Upload("file")
	if err != nil {
		return nil, fault.Invalid("data", "Choose a file or paste the lines.")
	}
	return raw, nil
}

func (h *handler) listImport(c *web.Ctx) error {
	return act(c, func(id int64, f *web.Form) (string, string, error) {
		raw, err := imported(c, f)
		if err != nil {
			return "", "", err
		}
		n, err := h.svc.ImportPrices(c.Actor(), id, raw, f.Bool("replace"))
		return listPath(id), fmt.Sprintf("Lines read: %d.", n), err
	})
}

func (h *handler) reason(c *web.Ctx, required bool, message string, do func(actor string, id int64, reason string) error) error {
	return act(c, func(id int64, f *web.Form) (string, string, error) {
		reason := f.Text("reason", "Reason", 1000, required)
		if !f.OK() {
			return "", "", formFault(f)
		}
		return listPath(id), message, do(c.Actor(), id, reason)
	})
}

func (h *handler) listSubmit(c *web.Ctx) error {
	return h.reason(c, false, "Submitted. Another person must approve it.", h.svc.Submit)
}

func (h *handler) listSendBack(c *web.Ctx) error {
	return h.reason(c, true, "Sent back.", h.svc.SendBack)
}

func (h *handler) listWithdraw(c *web.Ctx) error {
	return h.reason(c, true, "Withdrawn. This list will not come into force.", h.svc.Withdraw)
}

func (h *handler) listEnd(c *web.Ctx) error {
	return h.reason(c, true, "Today is now the last day of this list.", h.svc.EndToday)
}

func (h *handler) listApprove(c *web.Ctx) error {
	return act(c, func(id int64, f *web.Form) (string, string, error) {
		seen := f.Int("seen", "Warnings", 0, 1_000_000, true)
		if !f.OK() {
			return "", "", formFault(f)
		}
		if seen > 0 && !f.Bool("read") {
			return "", "", fault.Invalid("", "Confirm that you have read the warnings.")
		}
		return listPath(id), "Approved. The prices apply from the first day of the list.", h.svc.Approve(c.Actor(), id, int(seen))
	})
}

func (h *handler) listDelete(c *web.Ctx) error {
	return act(c, func(id int64, f *web.Form) (string, string, error) {
		return "/lists", "Draft deleted.", h.svc.DeleteList(c.Actor(), id)
	})
}
