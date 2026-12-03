package money

import (
	"testing"

	"go.laravel.com/numeric"
)

func TestDecimalsBecomeMinorUnitsInTheCurrencyExponent(t *testing.T) {
	cases := []struct {
		amount, currency string
		want             int64
		ok               bool
	}{
		{"1250.5", "KES", 125_050, true},
		{"1250", "UGX", 1_250, true},
		{"1.005", "KES", 0, false},
		{"12.5", "UGX", 0, false},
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
		Display(5_400_000, "KES"): "Ksh 54,000",
		Display(125_050, "KES"):   "Ksh 1,250.50",
		Display(1_250, "UGX"):     "USh 1,250",
		Display(5, "KES"):         "Ksh 0.05",
		Display(-199_900, "USD"):  "-$1,999",
		Display(1_000, "XOF"):     "XOF 10",
		DisplayBps(1_250):         "12.5%",
		DisplayBps(1_862):         "18.62%",
		DisplayBps(1_000):         "10%",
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
