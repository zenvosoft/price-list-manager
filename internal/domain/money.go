package domain

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Money is an amount in ten-thousandths of a currency unit. Whole numbers keep
// every price exact, whatever the number of decimals.
type Money int64

const unit = 10000

// maxMoney keeps every calculation far away from the limits of an int64.
const maxMoney = Money(1_000_000_000 * unit)

// ParseMoney reads an amount with a decimal point and at most the given number
// of decimals. It does not guess: a comma could mean thousands or decimals.
func ParseMoney(s string, decimals int) (Money, error) {
	s = strings.TrimSpace(s)
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" || strings.Trim(whole+frac, "0123456789") != "" || strings.HasSuffix(s, ".") {
		return 0, fmt.Errorf("“%s” is not a price. Write it like 12.50, without a currency or a comma", s)
	}
	if len(frac) > decimals {
		return 0, fmt.Errorf("“%s” has more than %d decimals", s, decimals)
	}
	n, err := strconv.ParseInt(whole+frac+strings.Repeat("0", 4-len(frac)), 10, 64)
	if err != nil || Money(n) > maxMoney {
		return 0, fmt.Errorf("“%s” is too large", s)
	}
	return Money(n), nil
}

// Text prints the amount with a fixed number of decimals.
func (m Money) Text(decimals int) string {
	return strconv.FormatFloat(m.Float(), 'f', decimals, 64)
}

// Float is the amount in currency units, for ratios only.
func (m Money) Float() float64 { return float64(m) / unit }

func fromFloat(v float64) Money { return Money(math.Round(v * unit)) }

// Rounding is a rule for calculated prices: the nearest value of the form
// n × Step + Offset.
type Rounding struct {
	Key, Label   string
	Step, Offset Money
}

// Roundings are the rules a channel can use. "exact" rounds to the decimals of
// the channel.
var Roundings = []Rounding{
	{"exact", "To the decimals of the channel", 0, 0},
	{"0.05", "To the nearest 0.05", 500, 0},
	{"0.10", "To the nearest 0.10", 1000, 0},
	{"0.50", "To the nearest 0.50", 5000, 0},
	{"1", "To the nearest 1", 10000, 0},
	{"5", "To the nearest 5", 50000, 0},
	{"x9", "To the nearest price that ends in 9 hundredths, such as 4.29", 1000, 900},
	{"x95", "To the nearest price that ends in .95", 10000, 9500},
	{"x99", "To the nearest price that ends in .99", 10000, 9900},
}

func pow10(n int) Money {
	out := Money(1)
	for ; n > 0; n-- {
		out *= 10
	}
	return out
}

// RoundPrice applies a rounding rule. A price never becomes zero or negative.
func RoundPrice(m Money, rule string, decimals int) Money {
	step, offset := pow10(4-decimals), Money(0)
	for _, r := range Roundings {
		if r.Key == rule && r.Step > 0 {
			step, offset = r.Step, r.Offset
		}
	}
	n := math.Floor((float64(m-offset) + float64(step)/2) / float64(step))
	out := Money(n)*step + offset
	for out <= 0 {
		out += step
	}
	return out
}

// fits reports whether a rounding rule gives prices that the decimals can show.
func fits(rule string, decimals int) bool {
	for _, r := range Roundings {
		if r.Key == rule {
			return r.Step%pow10(4-decimals) == 0 && r.Offset%pow10(4-decimals) == 0
		}
	}
	return false
}

// Day is a calendar date such as 2026-03-01. Prices change by calendar date, so
// no clock and no time zone may move them. Days compare as text.
type Day string

// Today is the date on the server.
func Today() Day { return DayOf(time.Now()) }

// DayOf is the local date of a moment. The zero time gives an empty day.
func DayOf(t time.Time) Day {
	if t.IsZero() {
		return ""
	}
	return Day(t.Local().Format(time.DateOnly))
}

// Time is noon of the day, which no change to summer time can move to another date.
func (d Day) Time() time.Time {
	t, err := time.ParseInLocation(time.DateOnly, string(d), time.Local)
	if err != nil {
		return time.Time{}
	}
	return t.Add(12 * time.Hour)
}

// Add moves the day.
func (d Day) Add(n int) Day { return DayOf(d.Time().AddDate(0, 0, n)) }

// Until counts the days from d to other.
func (d Day) Until(other Day) int {
	return int(math.Round(other.Time().Sub(d.Time()).Hours() / 24))
}

// Text is the readable date.
func (d Day) Text() string {
	if d == "" {
		return "–"
	}
	return d.Time().Format("2 Jan 2006")
}
