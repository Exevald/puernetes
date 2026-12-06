package app

import "testing"

func TestParseImport(t *testing.T) {
	cases := []struct {
		name, text           string
		wantName             string
		wantQuantity         int
		wantPrice            int64
		wantIssues, wantRows int
	}{
		{"numbered russian quote", "1. «Шу Булан» — 2 шт × 1 350,50 ₽", "Шу Булан", 2, 135050, 0, 1},
		{"pipe decimal point", "2) Габа | 1 | 349.5 ₽", "Габа", 1, 34950, 0, 1},
		{"integer rubles", "Шен - 3 x 70 ₽", "Шен", 3, 7000, 0, 1},
		{"malformed", "непонятная строка", "", 0, 0, 1, 0},
		{"zero quantity", "Шу | 0 | 50 ₽", "", 0, 0, 1, 0},
		{"pii marker", "@someone | 2 | 50 ₽", "", 0, 0, 1, 0},
		{"empty", "   ", "", 0, 0, 1, 0},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			rows, issues := ParseImport(test.text)
			if len(rows) != test.wantRows || len(issues) != test.wantIssues {
				t.Fatalf("rows=%+v issues=%+v", rows, issues)
			}
			if len(rows) > 0 && (rows[0].Name != test.wantName || rows[0].Quantity != test.wantQuantity || rows[0].PriceKopeks != test.wantPrice) {
				t.Fatalf("row=%+v", rows[0])
			}
		})
	}
	rows, issues := ParseImport("Шу | 1 | 100 ₽\nШу | 2 | 200 ₽")
	if len(issues) != 0 || len(rows) != 2 || !rows[1].PossibleDuplicate {
		t.Fatalf("duplicate marker: rows=%+v issues=%+v", rows, issues)
	}
}
