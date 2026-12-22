package domain

import (
	"bytes"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"zenvosoft.com/price-list-manager/internal/platform/audit"
	"zenvosoft.com/price-list-manager/internal/platform/fault"
	"zenvosoft.com/price-list-manager/internal/platform/store"
)

// Service holds the tables and the rules.
type Service struct {
	db       *store.DB
	log      *audit.Log
	settings *store.Table[Settings, *Settings]
	channels *store.Table[Channel, *Channel]
	products *store.Table[Product, *Product]
	lists    *store.Table[List, *List]
	lines    *store.Table[Line, *Line]
}

// New registers the tables. Call it before the application runs.
func New(db *store.DB, log *audit.Log) *Service {
	return &Service{
		db: db, log: log,
		settings: store.NewTable[Settings](db, "settings"),
		channels: store.NewTable[Channel](db, "channels"),
		products: store.NewTable[Product](db, "products"),
		lists:    store.NewTable[List](db, "lists"),
		lines:    store.NewTable[Line](db, "lines"),
	}
}

func (s *Service) config(tx *store.Tx) Settings {
	if x, ok := s.settings.First(tx, nil); ok {
		return x
	}
	return Settings{Currency: "EUR", Spread: 15}
}

func (s *Service) book(tx *store.Tx) *book {
	return newBook(s.channels.List(tx, nil), s.lists.List(tx, nil), s.lines.List(tx, nil))
}

func (s *Service) productMap(tx *store.Tx) map[int64]Product {
	out := map[int64]Product{}
	for _, p := range s.products.List(tx, nil) {
		out[p.ID] = p
	}
	return out
}

// Settings returns the company settings.
func (s *Service) Settings() (out Settings, err error) {
	err = s.db.View(func(tx *store.Tx) error { out = s.config(tx); return nil })
	return out, err
}

// SaveSettings changes the company settings.
func (s *Service) SaveSettings(actor string, x Settings) error {
	x.Currency = strings.ToUpper(x.Currency)
	if !currency(x.Currency) {
		return fault.Invalid("currency", "Use the three letters of the currency, such as EUR.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		old := s.config(tx)
		x.Meta = old.Meta
		var err error
		if x.ID == 0 {
			err = s.settings.Insert(tx, &x)
		} else {
			err = s.settings.Update(tx, &x)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "settings", x.ID, fmt.Sprintf("currency %s, spread %g%%", x.Currency, x.Spread))
	})
}

func currency(s string) bool {
	return len(s) == 3 && strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == ""
}

func code(s string) bool {
	return s != "" && strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./") == ""
}

// SaveChannel adds or changes a channel.
func (s *Service) SaveChannel(actor string, c Channel) (int64, error) {
	c.Code, c.Currency = strings.ToUpper(c.Code), strings.ToUpper(c.Currency)
	if !code(c.Code) {
		return 0, fault.Invalid("code", "Use letters, digits and - _ . / for the code.")
	}
	if !currency(c.Currency) {
		return 0, fault.Invalid("currency", "Use the three letters of the currency, such as EUR.")
	}
	if !fits(c.Rounding, c.Decimals) {
		return 0, fault.Invalid("rounding", "This rounding gives prices with more decimals than the channel has.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if c.Currency == s.config(tx).Currency && c.Rate != 1 {
			return fault.Invalid("rate", "The channel uses the company currency, so the rate must be 1.")
		}
		if _, dup := s.channels.First(tx, func(x Channel) bool { return x.ID != c.ID && same(x.Code, c.Code) }); dup {
			return fault.Invalid("code", "The code %s is already used.", c.Code)
		}
		level := 1
		for id := c.ParentID; id != 0; level++ {
			if id == c.ID || level >= maxLevels {
				return fault.Invalid("parent_id", "This would make a circle or more than %d levels of channels.", maxLevels)
			}
			p, err := s.channels.Get(tx, id)
			if err != nil {
				return fault.Invalid("parent_id", "Choose a channel from the list.")
			}
			if p.Currency != c.Currency || p.InclTax != c.InclTax || p.Decimals != c.Decimals {
				return fault.Invalid("parent_id", "%s has another currency, other decimals or another tax setting, so its prices cannot be used here.", p.Code)
			}
			if !p.Active && c.Active {
				return fault.Invalid("parent_id", "%s is not active.", p.Code)
			}
			id = p.ParentID
		}
		action := "changed"
		if c.ID == 0 {
			action = "created"
			if err := s.channels.Insert(tx, &c); err != nil {
				return err
			}
		} else {
			old, err := s.channels.Get(tx, c.ID)
			if err != nil {
				return err
			}
			used := s.lists.Count(tx, func(l List) bool { return l.ChannelID == c.ID }) > 0
			if used && (old.Currency != c.Currency || old.Decimals != c.Decimals || old.InclTax != c.InclTax) {
				return fault.Invalid("currency", "The channel has price lists. Currency, decimals and the tax setting must stay as they are. Add a new channel instead.")
			}
			below, has := s.channels.First(tx, func(x Channel) bool { return x.ParentID == c.ID && x.Active })
			if has && !c.Active {
				return fault.Invalid("active", "%s takes prices from this channel. Change that first.", below.Code)
			}
			if has && (old.Currency != c.Currency || old.Decimals != c.Decimals || old.InclTax != c.InclTax) {
				return fault.Invalid("currency", "%s takes prices from this channel, so currency, decimals and the tax setting must stay.", below.Code)
			}
			c.Meta, c.LinkKey = old.Meta, old.LinkKey
			if !c.Active {
				c.LinkKey = ""
			}
			if err := s.channels.Update(tx, &c); err != nil {
				return err
			}
		}
		return s.log.Add(tx, actor, action, "channel", c.ID, fmt.Sprintf("%s, %s, rate %g, tax %g/%g%%, floor %g%%, notice %d days, active %t",
			c.Label(), c.Currency, c.Rate, c.TaxStandard, c.TaxReduced, c.Floor, c.NoticeDays, c.Active))
	})
	return c.ID, err
}

// Publish gives the channel a new secret address for its price list, or takes
// it away. An old address stops at once.
func (s *Service) Publish(actor string, id int64, on bool) error {
	key := ""
	if on {
		raw := make([]byte, 16)
		if _, err := rand.Read(raw); err != nil {
			return err
		}
		key = hex.EncodeToString(raw)
	}
	return s.db.Update(func(tx *store.Tx) error {
		c, err := s.channels.Get(tx, id)
		if err != nil {
			return err
		}
		if on && !c.Active {
			return fault.Invalid("", "The channel is not active.")
		}
		if !on && c.LinkKey == "" {
			return fault.Invalid("", "The list of this channel is not published.")
		}
		c.LinkKey = key
		if err := s.channels.Update(tx, &c); err != nil {
			return err
		}
		if on {
			return s.log.Add(tx, actor, "published", "channel", id, "new address for the price list of "+c.Code)
		}
		return s.log.Add(tx, actor, "address withdrawn", "channel", id, "the published price list of "+c.Code+" cannot be opened any more")
	})
}

// Channel returns one channel.
func (s *Service) Channel(id int64) (c Channel, err error) {
	err = s.db.View(func(tx *store.Tx) error { c, err = s.channels.Get(tx, id); return err })
	return c, err
}

// Channels returns all channels by code.
func (s *Service) Channels() (out []Channel, err error) {
	err = s.db.View(func(tx *store.Tx) error { out = s.channelList(tx, nil); return nil })
	return out, err
}

func (s *Service) channelList(tx *store.Tx, keep func(Channel) bool) []Channel {
	out := s.channels.List(tx, keep)
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}

// ChannelByCode finds an active channel.
func (s *Service) ChannelByCode(text string) (c Channel, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		var ok bool
		if c, ok = s.channels.First(tx, func(x Channel) bool { return x.Active && same(x.Code, text) }); !ok {
			return fault.Invalid("channel", "There is no active channel “%s”.", text)
		}
		return nil
	})
	return c, err
}

// Products lists products by code.
func (s *Service) Products(q, category, state string) (out []Product, categories []string, err error) {
	q = strings.ToLower(q)
	err = s.db.View(func(tx *store.Tx) error {
		seen := map[string]bool{}
		for _, p := range s.products.List(tx, nil) {
			if p.Category != "" && !seen[p.Category] {
				seen[p.Category] = true
				categories = append(categories, p.Category)
			}
			if (category == "" || p.Category == category) && (state == "all" || p.Active == (state != "inactive")) &&
				strings.Contains(strings.ToLower(p.Code+" "+p.Name+" "+p.Barcode), q) {
				out = append(out, p)
			}
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	sort.Strings(categories)
	return out, categories, err
}

func checkProduct(p *Product) error {
	p.Code = strings.ToUpper(p.Code)
	if !code(p.Code) {
		return fault.Invalid("code", "Use letters, digits and - _ . / for the code.")
	}
	return checkBarcode(p.Barcode)
}

// checkBarcode tests the check digit of a GTIN: from the right, the digits
// before it weigh 3, 1, 3, 1 and so on, and it fills the sum up to a multiple of 10.
func checkBarcode(v string) error {
	if v == "" {
		return nil
	}
	if n := len(v); (n != 8 && n != 12 && n != 13 && n != 14) || strings.Trim(v, "0123456789") != "" {
		return fault.Invalid("barcode", "A GTIN has 8, 12, 13 or 14 digits.")
	}
	sum := 0
	for i := len(v) - 1; i >= 0; i-- {
		weight := 1
		if (len(v)-1-i)%2 == 1 {
			weight = 3
		}
		sum += int(v[i]-'0') * weight
	}
	if sum%10 != 0 {
		return fault.Invalid("barcode", "The check digit of the GTIN %s is wrong.", v)
	}
	return nil
}

func (s *Service) putProduct(tx *store.Tx, actor string, p *Product) error {
	if err := checkProduct(p); err != nil {
		return err
	}
	if _, dup := s.products.First(tx, func(x Product) bool { return x.ID != p.ID && same(x.Code, p.Code) }); dup {
		return fault.Invalid("code", "The code %s is already used.", p.Code)
	}
	detail := fmt.Sprintf("%s, tax %s, cost %s, active %t", p.Label(), p.TaxClass, p.CostText(), p.Active)
	if p.ID == 0 {
		if err := s.products.Insert(tx, p); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "created", "product", p.ID, detail)
	}
	old, err := s.products.Get(tx, p.ID)
	if err != nil {
		return err
	}
	p.Meta = old.Meta
	if *p == old {
		return nil
	}
	if old.Cost != p.Cost {
		detail += ", cost before " + old.CostText()
	}
	if err := s.products.Update(tx, p); err != nil {
		return err
	}
	return s.log.Add(tx, actor, "changed", "product", p.ID, detail)
}

// SaveProduct adds or changes a product.
func (s *Service) SaveProduct(actor string, p Product) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error { return s.putProduct(tx, actor, &p) })
	return p.ID, err
}

// table reads a CSV with a header line. It accepts a comma, a semicolon or a
// tab between the columns and finds the columns by name.
func table(raw []byte, need []string, may ...string) (rows []map[string]string, err error) {
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	text := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\r", "\n"))
	first, _, _ := strings.Cut(text, "\n")
	r := csv.NewReader(strings.NewReader(text))
	r.TrimLeadingSpace = true
	for _, sep := range ";\t" {
		if strings.Count(first, string(sep)) > strings.Count(first, string(r.Comma)) {
			r.Comma = sep
		}
	}
	r.FieldsPerRecord = -1
	head, err := r.Read()
	if err != nil {
		return nil, fault.Invalid("data", "The file is empty.")
	}
	known := map[string]bool{}
	for _, x := range append(append([]string{}, need...), may...) {
		known[x] = true
	}
	at := map[string]int{}
	for i, x := range head {
		x = strings.ToLower(strings.TrimSpace(x))
		if !known[x] {
			return nil, fault.Invalid("data", "The column “%s” is not known. Possible: %s.", x, strings.Join(append(append([]string{}, need...), may...), ", "))
		}
		at[x] = i
	}
	for _, x := range need {
		if _, ok := at[x]; !ok {
			return nil, fault.Invalid("data", "The column “%s” is missing in the first line.", x)
		}
	}
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fault.Invalid("data", "Line %d cannot be read: %v.", len(rows)+2, err)
		}
		row := map[string]string{}
		for name, i := range at {
			if i < len(rec) {
				row[name] = strings.TrimSpace(rec[i])
			}
		}
		rows = append(rows, row)
		if len(rows) > 20000 {
			return nil, fault.Invalid("data", "At most 20,000 lines can be read at once.")
		}
	}
	if len(rows) == 0 {
		return nil, fault.Invalid("data", "There is no line below the column names.")
	}
	return rows, nil
}

// Problems collects what is wrong in an import, so that all of it is shown at once.
type problems []string

func (p *problems) add(line int, format string, args ...any) {
	*p = append(*p, fmt.Sprintf("Line %d: ", line)+fmt.Sprintf(format, args...))
}

func (p problems) err() error {
	if len(p) == 0 {
		return nil
	}
	shown, more := p, ""
	if len(p) > 8 {
		shown, more = p[:8], fmt.Sprintf(" And %d more.", len(p)-8)
	}
	return fault.Invalid("data", "Nothing was imported. %s%s", strings.Join(shown, " "), more)
}

// ProductColumns are the columns of the product import. Only code is needed
// for a known product; empty cells keep the value.
var ProductColumns = []string{"code", "name", "category", "barcode", "pack", "tax_class", "cost"}

// ImportProducts adds and changes products by code: all lines or none.
func (s *Service) ImportProducts(actor string, raw []byte) (added, changed int, err error) {
	rows, err := table(raw, ProductColumns[:1], ProductColumns[1:]...)
	if err != nil {
		return 0, 0, err
	}
	err = s.db.Update(func(tx *store.Tx) error {
		added, changed = 0, 0
		bad, seen := problems{}, map[string]bool{}
		byCode := map[string]Product{}
		for _, p := range s.products.List(tx, nil) {
			byCode[p.Code] = p
		}
		for i, r := range rows {
			line, key := i+2, strings.ToUpper(r["code"])
			if seen[key] {
				bad.add(line, "%s is in the file twice.", key)
				continue
			}
			seen[key] = true
			p, known := byCode[key]
			if !known {
				p = Product{Code: key, TaxClass: TaxStandard, Pack: 1, Active: true}
			}
			if r["name"] != "" {
				p.Name = r["name"]
			}
			if p.Name == "" {
				bad.add(line, "%s is new and needs a name.", key)
				continue
			}
			if r["category"] != "" {
				p.Category = r["category"]
			}
			if r["barcode"] != "" {
				p.Barcode = r["barcode"]
			}
			if r["pack"] != "" {
				n, err := strconv.ParseInt(r["pack"], 10, 64)
				if err != nil || n < 1 || n > 1_000_000 {
					bad.add(line, "pack must be a whole number from 1.")
				}
				p.Pack = n
			}
			if v := strings.ToLower(r["tax_class"]); v != "" {
				if v != TaxStandard && v != TaxReduced && v != TaxZero {
					bad.add(line, "tax_class must be standard, reduced or zero.")
				}
				p.TaxClass = v
			}
			if r["cost"] != "" {
				m, err := ParseMoney(r["cost"], 4)
				if err != nil {
					bad.add(line, "%v.", err)
				}
				p.Cost = m
			}
			if len(p.Name) > 200 || len(p.Category) > 100 || len(key) > 40 {
				bad.add(line, "a text is too long.")
			}
			if err := checkProduct(&p); err != nil {
				bad.add(line, "%v", err)
			}
			if len(bad) > 0 {
				continue
			}
			before := p.UpdatedAt
			if err := s.putProduct(tx, actor, &p); err != nil {
				return err
			}
			if !known {
				added++
			} else if !p.UpdatedAt.Equal(before) {
				changed++
			}
		}
		return bad.err()
	})
	return added, changed, err
}
