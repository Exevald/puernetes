package app

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExportChunksPreserveUTF8(t *testing.T) {
	data := strings.Repeat("🍵пуэр", 20)
	chunks := splitExport(data, 13)
	if strings.Join(chunks, "") != data {
		t.Fatal("export chunks changed data")
	}
	for _, chunk := range chunks {
		if !utf8.ValidString(chunk) || len(chunk) > 13 {
			t.Fatalf("invalid export chunk: %q", chunk)
		}
	}
}
