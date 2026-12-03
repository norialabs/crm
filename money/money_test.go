package money

import (
	"testing"

	"go.laravel.com/numeric"
)

func TestDecimalsRoundToTheNearestMinorUnitOfTheCurrency(t *testing.T) {
	cases := []struct {
		amount, currency string
		want             int64
		ok               bool
	}{
		{"1250", "KES", 1_250, true},
		{"1250.50", "KES", 1_251, true},
		{"1250.49", "KES", 1_250, true},
		{"2500.00", "KES", 2_500, true},
		{"10.555", "EUR", 1_056, true},
		{"19.99", "USD", 1_999, true},
		{"1.005", "USD", 101, true},
		{"-1", "KES", 0, false},
	}

	for _, c := range cases {
		got, ok := FromDecimal(numeric.MustParse(c.amount), c.currency)
		if ok != c.ok || (ok && got != New(c.want, c.currency)) {
			t.Errorf("FromDecimal(%s, %s) = %v, %v; want %d, %v", c.amount, c.currency, got, ok, c.want, c.ok)
		}
	}
}

func TestAmountsDisplayGroupedWithCentsOnlyWhenPresent(t *testing.T) {
	cases := map[string]string{
		Display(54_000, "KES"):   "Ksh 54,000",
		Display(125_050, "USD"):  "$1,250.50",
		Display(5, "EUR"):        "€0.05",
		Display(-199_900, "USD"): "-$1,999",
		DisplayBps(1_250):        "12.5%",
		DisplayBps(1_862):        "18.62%",
		DisplayBps(1_000):        "10%",
	}

	for got, want := range cases {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestPercentagesBecomeBasisPoints(t *testing.T) {
	cases := []struct {
		percent string
		want    int32
		ok      bool
	}{
		{"12.5", 1_250, true},
		{"100", 10_000, true},
		{"100.01", 0, false},
		{"0.001", 0, false},
	}

	for _, c := range cases {
		got, ok := BpsFromPercent(numeric.MustParse(c.percent))
		if ok != c.ok || got != c.want {
			t.Errorf("BpsFromPercent(%s) = %d, %v; want %d, %v", c.percent, got, ok, c.want, c.ok)
		}
	}
}
