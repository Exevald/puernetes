package app

import (
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/Exevald/puernetes/internal/catalog/domain"
)

const maxImportLines = 50

var orderLinePattern = regexp.MustCompile(`^\s*(?:\d+[.)]\s*)?(.+?)\s*(?:\||[—–-])\s*(\d{1,4})\s*(?:шт\.?|штук)?\s*(?:\||[x×]|по)\s*([\d ]+(?:[.,]\d{1,2})?)\s*₽?\s*$`)

type ImportLine struct {
	Number            int    `json:"number"`
	Name              string `json:"name"`
	Quantity          int    `json:"quantity"`
	PriceKopeks       int64  `json:"price_kopeks"`
	PossibleDuplicate bool   `json:"possible_duplicate"`
}

type ImportIssue struct {
	Number int    `json:"number"`
	Code   string `json:"code"`
}

func ParseImport(text string) ([]ImportLine, []ImportIssue) {
	if len(text) > 4096 {
		return nil, []ImportIssue{{Code: "too_long"}}
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) > maxImportLines {
		return nil, []ImportIssue{{Code: "too_many_lines"}}
	}
	var items []ImportLine
	var issues []ImportIssue
	seen := make(map[string]bool)
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		item, ok := parseImportLine(i+1, line)
		if !ok {
			issues = append(issues, ImportIssue{Number: i + 1, Code: "invalid_format"})
			continue
		}
		key := strings.ToLower(item.Name)
		item.PossibleDuplicate = seen[key]
		seen[key] = true
		items = append(items, item)
	}
	if len(items) == 0 && len(issues) == 0 {
		issues = append(issues, ImportIssue{Code: "empty"})
	}
	return items, issues
}

func parseImportLine(number int, line string) (ImportLine, bool) {
	match := orderLinePattern.FindStringSubmatch(line)
	if match == nil {
		return ImportLine{}, false
	}
	name := strings.Trim(strings.TrimSpace(match[1]), ` «»"'`)
	if strings.ContainsAny(name, "@\r\n") || strings.Contains(name, "://") || (domain.Details{Name: name}).Validate() != nil {
		return ImportLine{}, false
	}
	quantity, err := strconv.Atoi(match[2])
	if err != nil || quantity < 1 || quantity > 1000 {
		return ImportLine{}, false
	}
	kopeks, ok := parseKopeks(match[3])
	if !ok {
		return ImportLine{}, false
	}
	return ImportLine{Number: number, Name: name, Quantity: quantity, PriceKopeks: kopeks}, true
}

func parseKopeks(value string) (int64, bool) {
	value = strings.ReplaceAll(value, " ", "")
	parts := strings.FieldsFunc(value, func(r rune) bool { return r == '.' || r == ',' })
	if len(parts) < 1 || len(parts) > 2 || parts[0] == "" {
		return 0, false
	}
	rubles, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || rubles > math.MaxInt64/100 {
		return 0, false
	}
	kopeks := rubles * 100
	if len(parts) == 2 {
		fraction := parts[1]
		if fraction == "" || len(fraction) > 2 {
			return 0, false
		}
		if len(fraction) == 1 {
			fraction += "0"
		}
		cents, err := strconv.ParseInt(fraction, 10, 64)
		if err != nil || kopeks > math.MaxInt64-cents {
			return 0, false
		}
		kopeks += cents
	}
	return kopeks, kopeks > 0
}
