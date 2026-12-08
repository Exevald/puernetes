package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

const GenerationVersion = "facts-v2-gemini-2"
const maxRecordsPerRun = 100
const CategoryTea = "TEA"
const CategoryCulture = "CULTURE"

var ErrUnusableDraft = errors.New("unusable fact draft")

var digits = regexp.MustCompile(`\d+`)

type SourceRecord struct {
	Provider, ExternalID, SourceURL, Category, Revision string
	Fields                                              map[string]string
}

type Evidence struct{ Field, Quote string }
type Draft struct {
	TextRU   string
	Evidence []Evidence
}

type RecordSource interface {
	CollectRecords(context.Context) ([]SourceRecord, error)
}

type TextGenerator interface {
	Generate(context.Context, SourceRecord) (Draft, error)
	Verify(context.Context, SourceRecord, Draft) (bool, error)
}

type EnrichmentStore interface {
	ClaimRecord(context.Context, SourceRecord, string, time.Time) (bool, error)
	AcceptRecord(context.Context, SourceRecord, Draft, string, time.Time) error
	RejectRecord(context.Context, SourceRecord, string, time.Time, time.Time) error
}

type Enricher struct {
	source RecordSource
	writer TextGenerator
	store  EnrichmentStore
	now    func() time.Time
}

func NewEnricher(source RecordSource, writer TextGenerator, store EnrichmentStore, now func() time.Time) *Enricher {
	return &Enricher{source: source, writer: writer, store: store, now: now}
}

// Run enriches a bounded number of new records; individual rejected records do not stop the batch.
func (e *Enricher) Run(ctx context.Context) (accepted, rejected int, runErr error) {
	records, sourceErr := e.source.CollectRecords(ctx)
	ordered := orderRecords(records)
	claimed := 0
	for _, record := range ordered {
		if claimed >= maxRecordsPerRun {
			break
		}
		if err := prepareRecord(&record); err != nil {
			rejected++
			continue
		}
		current := e.now().UTC()
		ok, err := e.store.ClaimRecord(ctx, record, GenerationVersion, current)
		if err != nil {
			return accepted, rejected, errors.Join(sourceErr, err)
		}
		if !ok {
			continue
		}
		claimed++
		published, err := e.processClaimed(ctx, record, current)
		if err != nil {
			return accepted, rejected, errors.Join(sourceErr, err)
		}
		if published {
			accepted++
		} else {
			rejected++
		}
	}
	return accepted, rejected, sourceErr
}

func (e *Enricher) processClaimed(ctx context.Context, record SourceRecord, now time.Time) (bool, error) {
	draft, err := e.writer.Generate(ctx, record)
	if errors.Is(err, ErrUnusableDraft) {
		return false, e.store.RejectRecord(ctx, record, "unusable_draft", now, time.Time{})
	}
	if err != nil {
		return false, errors.Join(e.store.RejectRecord(ctx, record, "generation", now, now.Add(time.Hour)), err)
	}
	if err := validateDraft(record, draft); err != nil {
		return false, e.store.RejectRecord(ctx, record, "invalid_draft", now, time.Time{})
	}
	verified, err := e.writer.Verify(ctx, record, draft)
	if err != nil {
		return false, errors.Join(e.store.RejectRecord(ctx, record, "verification", now, now.Add(time.Hour)), err)
	}
	if !verified {
		return false, e.store.RejectRecord(ctx, record, "unsupported", now, time.Time{})
	}
	if err := e.store.AcceptRecord(ctx, record, draft, GenerationVersion, now); err != nil {
		return false, err
	}
	return true, nil
}

func orderRecords(records []SourceRecord) []SourceRecord {
	tea, culture := make([]SourceRecord, 0), make([]SourceRecord, 0)
	for _, record := range records {
		if record.Category == CategoryTea {
			tea = append(tea, record)
		} else {
			culture = append(culture, record)
		}
	}
	less := func(items []SourceRecord) {
		sort.Slice(items, func(i, j int) bool {
			if items[i].Provider != items[j].Provider {
				return items[i].Provider < items[j].Provider
			}
			return items[i].ExternalID < items[j].ExternalID
		})
	}
	less(tea)
	less(culture)
	ordered := make([]SourceRecord, 0, len(records))
	for len(tea) > 0 || len(culture) > 0 {
		for i := 0; i < 7 && len(tea) > 0; i++ {
			ordered = append(ordered, tea[0])
			tea = tea[1:]
		}
		for i := 0; i < 3 && len(culture) > 0; i++ {
			ordered = append(ordered, culture[0])
			culture = culture[1:]
		}
	}
	return ordered
}

func prepareRecord(record *SourceRecord) error {
	allowedHosts := map[string]string{"met": "metmuseum.org", "cleveland": "clevelandart.org", "wikidata": "wikidata.org"}
	host, ok := allowedHosts[record.Provider]
	parsed, err := url.Parse(record.SourceURL)
	if !ok || err != nil || parsed.Scheme != "https" || (parsed.Hostname() != host && parsed.Hostname() != "www."+host) || parsed.User != nil || record.ExternalID == "" || len(record.ExternalID) > 160 ||
		(record.Category != CategoryTea && record.Category != CategoryCulture) || len(record.Fields) < 2 {
		return errors.New("invalid source record")
	}
	keys := make([]string, 0, len(record.Fields))
	for key, value := range record.Fields {
		if len(value) > 1200 || strings.TrimSpace(value) == "" {
			return errors.New("invalid source field")
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	hash := sha256.New()
	_, _ = hash.Write([]byte(record.Category + "\x00" + record.SourceURL + "\x00"))
	for _, key := range keys {
		_, _ = hash.Write([]byte(key + "\x00" + record.Fields[key] + "\x00"))
	}
	record.Revision = hex.EncodeToString(hash.Sum(nil))
	return nil
}

func validateDraft(record SourceRecord, draft Draft) error {
	text := strings.TrimSpace(draft.TextRU)
	if length := len([]rune(text)); length < 120 || length > 320 || len(draft.Evidence) < 2 || len(draft.Evidence) > 10 {
		return errors.New("draft length or evidence count")
	}
	if strings.Contains(strings.ToLower(text), "входит в список") || strings.Contains(strings.ToLower(text), "относится к") ||
		strings.Contains(strings.ToLower(text), "лечит") || strings.Contains(strings.ToLower(text), "профилактик") {
		return errors.New("generic or medical claim")
	}
	cyrillic := 0
	for _, r := range text {
		if unicode.IsControl(r) || r == '<' || r == '>' {
			return errors.New("unsafe draft text")
		}
		if r >= 'А' && r <= 'я' {
			cyrillic++
		}
	}
	if cyrillic < 30 {
		return errors.New("draft is not Russian")
	}
	seen := make(map[string]bool)
	for _, evidence := range draft.Evidence {
		field := record.Fields[evidence.Field]
		if len([]rune(evidence.Quote)) < 2 || !strings.Contains(field, evidence.Quote) || seen[evidence.Field+"\x00"+evidence.Quote] {
			return errors.New("unsupported evidence")
		}
		seen[evidence.Field+"\x00"+evidence.Quote] = true
	}
	allFields := strings.Join(sortedValues(record.Fields), " ")
	for _, number := range digits.FindAllString(text, -1) {
		if !strings.Contains(allFields, number) {
			return fmt.Errorf("unsupported number %s", number)
		}
	}
	return nil
}

func sortedValues(fields map[string]string) []string {
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	values := make([]string, 0, len(keys))
	for _, key := range keys {
		values = append(values, fields[key])
	}
	return values
}
