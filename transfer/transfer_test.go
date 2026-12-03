package transfer

import (
	"slices"
	"testing"
	"time"

	"go.laravel.com/date"

	"app/models"
)

func TestCSVFilesReadWithAnyCommonDelimiterAndABOM(t *testing.T) {
	sheet, err := Read([]byte("\xEF\xBB\xBFName;City\nAcme;Nairobi\n\n;\nGlobex;Mombasa\n"), FormatCSV)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(sheet.Headers, []string{"Name", "City"}) {
		t.Errorf("headers = %q", sheet.Headers)
	}
	assertRows(t, sheet.Rows, [][]string{{"Acme", "Nairobi"}, {"Globex", "Mombasa"}})
}

func TestJSONFilesReadAsRecordsInFirstSeenKeyOrder(t *testing.T) {
	sheet, err := Read([]byte(`[{"name":"Acme","seats":12},{"name":"Globex","active":true}]`), FormatJSON)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(sheet.Headers, []string{"name", "seats", "active"}) {
		t.Errorf("headers = %q", sheet.Headers)
	}
	assertRows(t, sheet.Rows, [][]string{{"Acme", "12", ""}, {"Globex", "", "yes"}})
}

func TestSpreadsheetsRoundTripThroughTheWriter(t *testing.T) {
	contents, err := Write(FormatXLSX, Table{
		Headers: []string{"Name", "Price"},
		Rows:    [][]any{{"Tills", 1250.5}},
	})
	if err != nil {
		t.Fatal(err)
	}

	sheet, err := Read(contents, FormatXLSX)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(sheet.Headers, []string{"Name", "Price"}) {
		t.Errorf("headers = %q", sheet.Headers)
	}
	assertRows(t, sheet.Rows, [][]string{{"Tills", "1250.5"}})
}

func TestDatesReadDayFirstUnlessTheYearLeads(t *testing.T) {
	march := date.Date{Year: 2026, Month: time.March, Day: 1}
	cases := []struct {
		raw  string
		want date.Date
		ok   bool
	}{
		{"2026-03-01", march, true},
		{"01/03/2026", march, true},
		{"1.3.26", march, true},
		{"2026-03-01 14:30", march, true},
		{"31/02/2026", date.Date{}, false},
		{"next week", date.Date{}, false},
	}

	for _, c := range cases {
		got, ok := parseDate(c.raw)
		if ok != c.ok || got != c.want {
			t.Errorf("parseDate(%q) = %v, %v; want %v, %v", c.raw, got, ok, c.want, c.ok)
		}
	}
}

func TestHeadersMapToFieldsByLabelKeyOrAlias(t *testing.T) {
	mapping := SuggestMapping(models.TransferOrganizations, []string{"Company", "E-mail", "Town", "Misc"})

	for key, want := range map[string]int{"name": 0, "email": 1, "city": 2} {
		if got := mapping[key]; got == nil || *got != want {
			t.Errorf("mapping[%q] = %v, want %d", key, got, want)
		}
	}
	if got := mapping["website"]; got != nil {
		t.Errorf("mapping[website] = %d, want none", *got)
	}
}

func assertRows(t *testing.T, got, want [][]string) {
	t.Helper()

	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("rows = %q, want %q", got, want)
	}
}
