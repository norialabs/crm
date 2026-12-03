package money

import (
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"go.laravel.com/numeric"
)

const MaxMinor int64 = 1_000_000_000_000_000

var symbols = map[string]string{
	"KES": "Ksh",
	"USD": "$",
	"EUR": "€",
}

var centCurrencies = []string{"EUR", "USD"}

type Money struct {
	Minor    int64  `json:"minor"`
	Currency string `json:"currency"`
}

func New(minor int64, currency string) Money {
	return Money{Minor: minor, Currency: currency}
}

func FromDecimal(amount numeric.Decimal, currency string) (Money, bool) {
	exponent := Exponent(currency)
	minor, ok := scaled(amount.Round(exponent), exponent)
	if !ok || minor < 0 || minor > MaxMinor {
		return Money{}, false
	}

	return New(minor, currency), true
}

func Major(minor int64, currency string) string {
	exponent := Exponent(currency)
	text := new(big.Int).Abs(big.NewInt(minor)).String()
	for len(text) <= exponent {
		text = "0" + text
	}
	if exponent > 0 {
		text = text[:len(text)-exponent] + "." + text[len(text)-exponent:]
	}
	if minor < 0 {
		text = "-" + text
	}

	return text
}

func BpsFromPercent(percent numeric.Decimal) (int32, bool) {
	bps, ok := scaled(percent, 2)
	if !ok || bps < 0 || bps > 10_000 {
		return 0, false
	}

	return int32(bps), true
}

func Display(minor int64, currency string) string {
	exponent := Exponent(currency)
	unit := int64(1)
	for range exponent {
		unit *= 10
	}

	abs := new(big.Int).Abs(big.NewInt(minor))
	whole, fraction := new(big.Int).QuoRem(abs, big.NewInt(unit), new(big.Int))

	amount := group(whole.String())
	if fraction.Sign() != 0 {
		amount = fmt.Sprintf("%s.%0*d", amount, exponent, fraction.Int64())
	}

	return withSymbol(currency, minor < 0, amount)
}

func DisplayBps(bps int32) string {
	whole, fraction := bps/100, bps%100

	switch {
	case fraction == 0:
		return fmt.Sprintf("%d%%", whole)
	case fraction%10 == 0:
		return fmt.Sprintf("%d.%d%%", whole, fraction/10)
	}

	return fmt.Sprintf("%d.%02d%%", whole, fraction)
}

type Currency struct {
	Symbol   string `json:"symbol"`
	Exponent int    `json:"exponent"`
}

func Currencies() map[string]Currency {
	table := make(map[string]Currency, len(symbols))
	for code, symbol := range symbols {
		table[code] = Currency{Symbol: symbol, Exponent: Exponent(code)}
	}

	return table
}

func Codes() []string {
	return slices.Sorted(maps.Keys(symbols))
}

func Symbol(currency string) string {
	if symbol, ok := symbols[currency]; ok {
		return symbol
	}

	return currency
}

func Exponent(currency string) int {
	if slices.Contains(centCurrencies, currency) {
		return 2
	}

	return 0
}

func scaled(amount numeric.Decimal, exponent int) (int64, bool) {
	if amount.Scale() > exponent {
		return 0, false
	}

	text := amount.String()
	whole, fraction, _ := strings.Cut(text, ".")
	fraction += strings.Repeat("0", exponent-len(fraction))

	value, err := strconv.ParseInt(whole+fraction, 10, 64)
	if err != nil {
		return 0, false
	}

	return value, true
}

func group(digits string) string {
	var grouped strings.Builder
	for index, digit := range digits {
		if index > 0 && (len(digits)-index)%3 == 0 {
			grouped.WriteByte(',')
		}
		grouped.WriteRune(digit)
	}

	return grouped.String()
}

func withSymbol(currency string, negative bool, amount string) string {
	symbol := Symbol(currency)

	sign := ""
	if negative {
		sign = "-"
	}

	gap := ""
	if last := []rune(symbol); len(last) > 0 && last[len(last)-1] < unicode.MaxASCII && unicode.IsLetter(last[len(last)-1]) {
		gap = " "
	}

	return sign + symbol + gap + amount
}
