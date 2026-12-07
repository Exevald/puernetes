package app

import (
	"fmt"
	"strings"
	"testing"
)

func TestOrderRecordsBalancesTopics(t *testing.T) {
	records := make([]SourceRecord, 0, 40)
	for i := 0; i < 30; i++ {
		records = append(records, SourceRecord{Provider: "met", ExternalID: fmt.Sprint(i), Category: CategoryTea})
	}
	for i := 0; i < 10; i++ {
		records = append(records, SourceRecord{Provider: "cleveland", ExternalID: fmt.Sprint(i), Category: CategoryCulture})
	}
	ordered := orderRecords(records)
	tea, culture := 0, 0
	for _, r := range ordered[:30] {
		if r.Category == CategoryTea {
			tea++
		} else {
			culture++
		}
	}
	if tea != 21 || culture != 9 {
		t.Fatalf("first batch topics: tea=%d culture=%d", tea, culture)
	}
}

func TestValidateDraftRejectsUnsupportedDetails(t *testing.T) {
	record := SourceRecord{Fields: map[string]string{"title": "Tea Bowl", "culture": "China"}}
	base := Draft{TextRU: strings.Repeat("Китайская чайная чаша описана в музейном каталоге. ", 3), Evidence: []Evidence{{Field: "title", Quote: "Tea Bowl"}, {Field: "culture", Quote: "China"}}}
	if err := validateDraft(record, base); err != nil {
		t.Fatalf("valid draft: %v", err)
	}
	base.Evidence[0].Quote = "invented bowl"
	if err := validateDraft(record, base); err == nil {
		t.Fatal("accepted fabricated evidence")
	}
}
