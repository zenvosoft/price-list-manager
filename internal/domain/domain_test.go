package domain

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestMoney(t *testing.T) {
	for in, want := range map[string]Money{"12.50": 125000, "0.05": 500, "7": 70000, " 3.4 ": 34000} {
		if got, err := ParseMoney(in, 2); err != nil || got != want {
			t.Errorf("%q = %d, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "1,50", "-1", "1.234", ".5", "1.", "abc", "1.2.3", "99999999999"} {
		if _, err := ParseMoney(bad, 2); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if got := Money(125000).Text(2); got != "12.50" {
		t.Error(got)
	}
}

func TestRounding(t *testing.T) {
	for _, x := range []struct {
		in       Money
		rule     string
		decimals int
		want     string
	}{
		{42345, "exact", 2, "4.23"}, {42350, "exact", 2, "4.24"}, {42350, "exact", 0, "4"},
		{42300, "0.05", 2, "4.25"}, {42200, "0.05", 2, "4.20"},
		{42300, "x9", 2, "4.19"}, {42500, "x9", 2, "4.29"},
		{45000, "x99", 2, "4.99"}, {44800, "x99", 2, "3.99"}, {100, "x99", 2, "0.99"},
		{100, "1", 2, "1.00"},
	} {
		if got := RoundPrice(x.in, x.rule, x.decimals).Text(x.decimals); got != x.want {
			t.Errorf("%d %s = %s, want %s", x.in, x.rule, got, x.want)
		}
	}
	if fits("x9", 1) || !fits("x9", 2) || fits("nonsense", 2) {
		t.Error("fits")
	}
}

func TestMargin(t *testing.T) {
	// Shelf price 5.95 with 19 % tax is 5.00 net. At rate 0.8 that is 4.00. Cost 3.00 gives 25 %.
	ch := Channel{InclTax: true, TaxStandard: 19, Rate: 0.8}
	p := Product{TaxClass: TaxStandard, Cost: 30000}
	if got, ok := ch.Margin(59500, p); !ok || math.Abs(got-25) > 1e-9 {
		t.Errorf("margin %v", got)
	}
	// The way back: 25 % margin gives 5.95 again.
	if got := calculate(ByMargin, 25, 0, ch, p); got != 59500 {
		t.Errorf("price %d", got)
	}
	if _, ok := ch.Margin(59500, Product{}); ok {
		t.Error("a margin without a cost")
	}
}

func list(id, channel int64, kind string, from, to Day) List {
	l := List{ChannelID: channel, Kind: kind, From: from, To: to, Status: Approved, ApprovedAt: time.Unix(id, 0)}
	l.ID = id
	return l
}

func testBook() *book {
	trade, key := Channel{Code: "TRADE", Active: true, Rate: 1, Decimals: 2}, Channel{Code: "KEY", ParentID: 1, Active: true, Rate: 1, Decimals: 2}
	trade.ID, key.ID = 1, 2
	lists := []List{
		list(1, 1, Standard, "2026-01-01", ""),
		list(2, 1, Standard, "2026-04-01", ""),
		list(3, 1, Temporary, "2026-02-10", "2026-02-20"),
		list(4, 2, Standard, "2026-01-01", ""),
		list(5, 1, Standard, "2026-04-01", ""), // corrects list 2 on the same day
	}
	lines := []Line{
		{ListID: 1, ProductID: 7, MinQty: 1, Price: 100000}, {ListID: 1, ProductID: 7, MinQty: 100, Price: 90000}, {ListID: 1, ProductID: 8, MinQty: 1, Price: 50000},
		{ListID: 2, ProductID: 7, MinQty: 1, Price: 1000}, {ListID: 5, ProductID: 7, MinQty: 1, Price: 110000},
		{ListID: 3, ProductID: 7, MinQty: 1, Price: 85000},
		{ListID: 4, ProductID: 7, MinQty: 1, Price: 95000},
	}
	return newBook([]Channel{trade, key}, lists, lines)
}

func TestPrice(t *testing.T) {
	b := testBook()
	for _, x := range []struct {
		channel, product int64
		day              Day
		qty              int64
		want             Money // 0 = no price
	}{
		{1, 7, "2025-12-31", 1, 0},
		{1, 7, "2026-01-01", 1, 100000},
		{1, 7, "2026-01-01", 99, 100000},
		{1, 7, "2026-01-01", 100, 90000},
		{1, 7, "2026-02-10", 1, 85000},   // first day of the temporary list
		{1, 7, "2026-02-20", 500, 85000}, // last day; the temporary price goes first at every quantity
		{1, 7, "2026-02-21", 1, 100000},
		{1, 7, "2026-04-01", 1, 110000}, // approved last
		{1, 8, "2026-04-01", 1, 0},      // not in the new list
		{2, 7, "2026-02-15", 1, 95000},  // own standard price before a temporary price from above
		{2, 8, "2026-02-15", 1, 50000},  // from the channel above
	} {
		if got := b.price(x.channel, x.product, x.day, x.qty); got.Found != (x.want > 0) || got.Line.Price != x.want {
			t.Errorf("%+v gave %d (%v)", x, got.Line.Price, got.Steps)
		}
	}
	if got := b.tiers(1, 7, "2026-01-15"); len(got) != 2 || got[1].MinQty != 100 {
		t.Errorf("tiers %+v", got)
	}
	if b.phase(b.lists[1][2], "2026-04-01") != Ended || b.phase(b.lists[1][1], "2026-04-01") != Replaced {
		t.Error("phase")
	}
	spans := b.spans(1, 7)
	if len(spans) != 4 || spans[0].To != "" || spans[3].To != "2026-02-09" || spans[2].To != "2026-02-20" {
		t.Errorf("spans %+v", spans)
	}
}

func TestChecks(t *testing.T) {
	b := testBook()
	ch := b.channels[1]
	ch.Floor, ch.MaxChange, ch.NoticeDays = 30, 10, 30
	b.channels[1] = ch
	products := map[int64]Product{}
	for id, cost := range map[int64]Money{7: 80000, 8: 10000} {
		p := Product{Code: "P" + string(rune('0'+id)), Active: true, Cost: cost}
		p.ID = id
		products[id] = p
	}
	l := List{ChannelID: 1, Kind: Standard, From: "2026-03-01", Status: Draft}
	l.ID = 9
	text := func(list []Check) string {
		out := ""
		for _, c := range list {
			out += c.Product + c.Text + "\n"
		}
		return out
	}
	got := b.checks(l, []Line{{ProductID: 7, MinQty: 1, Price: 112000}, {ProductID: 7, MinQty: 10, Price: 112000}}, products, "2026-02-20")
	all := text(got)
	// 11.20 with cost 8.00 is a margin of 28.6 %. 11.20 against 10.00 is +12 %. 9 days of notice.
	for _, want := range []string{"is 28.6%, below the floor of 30.0%", "+12.0%, more than the limit", "rises with 9 days", "from 10 units is not lower", "P8 The product is in PL-00001"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in\n%s", want, all)
		}
	}
	if len(got)-Warnings(got) != 1 {
		t.Errorf("errors in\n%s", all)
	}
	l.Kind, l.To = Temporary, "2026-03-10"
	got = b.checks(l, []Line{{ProductID: 7, MinQty: 1, Price: 95000}}, products, "2026-02-20")
	if all := text(got); !strings.Contains(all, "From 100 units the standard price 9.00") {
		t.Errorf("hidden quantity price not found in\n%s", all)
	}
	if got := b.checks(l, nil, products, "2026-03-02"); len(got) != 2 || !got[0].Error || !got[1].Error {
		t.Errorf("%+v", got)
	}
}

func TestTable(t *testing.T) {
	rows, err := table([]byte("\xef\xbb\xbfSKU;Price\r\nA1;12.50\rB2;3\n"), PriceColumns[:2], PriceColumns[2:]...)
	if err != nil || len(rows) != 2 || rows[0]["sku"] != "A1" || rows[1]["price"] != "3" {
		t.Errorf("%v %v", rows, err)
	}
	for _, bad := range []string{"", "sku\nA", "sku,price", "sku,price,colour\nA,1,red"} {
		if _, err := table([]byte(bad), PriceColumns[:2], PriceColumns[2:]...); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestDays(t *testing.T) {
	if got := Day("2026-02-28").Add(1); got != "2026-03-01" {
		t.Error(got)
	}
	if got := Day("2026-03-01").Until("2026-11-01"); got != 245 {
		t.Error(got)
	}
	if checkBarcode("4006381333931") != nil || checkBarcode("4006381333932") == nil {
		t.Error("barcode")
	}
}
