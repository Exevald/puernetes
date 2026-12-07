package source

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/Exevald/puernetes/internal/facts/app"
)

const endpoint = "https://query.wikidata.org/sparql"
const userAgent = "Puernetes/1.0 (https://github.com/Exevald/puernetes)"
const maxResponseBytes = 1 << 20

// Queries use fixed Wikidata relations. Source pages are never fetched from response data.
const teaQuery = `SELECT DISTINCT ?item ?label ?kind WHERE {
 VALUES ?kind { wd:Q484083 wd:Q203415 wd:Q231587 wd:Q238306 wd:Q824529 }
 ?item wdt:P31 ?kind ; rdfs:label ?label .
 FILTER(LANG(?label)="ru")
} LIMIT 200`

const culturalHeritageQuery = `SELECT DISTINCT ?item ?label ?identifier WHERE {
 ?item wdt:P17 wd:Q148 ; wdt:P757 ?identifier ; rdfs:label ?label .
 FILTER(LANG(?label)="ru" && REGEX(STR(?identifier),"^[0-9]+$"))
} LIMIT 200`

const intangibleHeritageQuery = `SELECT DISTINCT ?item ?label ?identifier WHERE {
 ?item wdt:P17 wd:Q148 ; wdt:P10221 ?identifier ; rdfs:label ?label .
 FILTER(LANG(?label)="ru" && REGEX(STR(?identifier),"^RL/[0-9]+$"))
 FILTER NOT EXISTS { ?item wdt:P17 ?other . FILTER(?other != wd:Q148) }
} LIMIT 200`

var entityID = regexp.MustCompile(`^Q[1-9]\d*$`)
var heritageID = regexp.MustCompile(`^[1-9]\d*$`)
var intangibleID = regexp.MustCompile(`^RL/\d+$`)

var teaKinds = map[string]string{
	"Q484083": "зелёному чаю",
	"Q203415": "чёрному чаю",
	"Q231587": "улуну",
	"Q238306": "белому чаю",
	"Q824529": "жёлтому чаю",
}

// These entries were checked against UNESCO's cultural or cultural-landscape listings.
// Natural-only sites are deliberately absent even when Wikidata marks them as World Heritage.
var culturalSites = map[string]bool{
	"Q817164": true, "Q1046818": true, "Q308805": true, "Q1025339": true,
	"Q4132": true, "Q464904": true, "Q910180": true, "Q1551411": true,
	"Q2601433": true, "Q3271236": true, "Q3313058": true, "Q3504601": true,
	"Q5934942": true, "Q6730196": true, "Q31347": true, "Q11605230": true,
	"Q1632877": true, "Q120314": true, "Q125445": true, "Q17277933": true,
	"Q19852428": true, "Q48928978": true, "Q140693109": true, "Q1038473": true,
	"Q43286": true, "Q273834": true, "Q1069411": true, "Q71229": true,
	"Q471765": true, "Q499552": true, "Q651278": true,
}

// culturalSeed is a snapshot of the curated Wikidata P757 claims from 7 December 2026.
//
//go:embed cultural_seed.json
var culturalSeed []byte

// Seed supplies a starter corpus when the remote endpoint is temporarily unavailable.
func Seed() ([]app.Candidate, error) {
	var rows []struct {
		ID       string `json:"id"`
		Label    string `json:"label"`
		UNESCOID string `json:"unesco_id"`
	}
	if err := json.Unmarshal(culturalSeed, &rows); err != nil {
		return nil, fmt.Errorf("decode cultural seed: %w", err)
	}
	if len(rows) != len(culturalSites) {
		return nil, errors.New("cultural seed is incomplete")
	}
	candidates := make([]app.Candidate, 0, len(rows))
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		if seen[row.ID] {
			return nil, errors.New("duplicate cultural seed ID")
		}
		seen[row.ID] = true
		candidate, ok := culturalCandidate(binding{
			Item:       bindingValue{Value: "http://www.wikidata.org/entity/" + row.ID},
			Label:      bindingValue{Value: row.Label, Lang: "ru"},
			Identifier: bindingValue{Value: row.UNESCOID},
		})
		if !ok {
			return nil, errors.New("invalid cultural seed claim")
		}
		candidates = append(candidates, candidate)
	}
	return candidates, nil
}

type Collector struct{ client *http.Client }

func New(client *http.Client) *Collector {
	if client == nil {
		client = &http.Client{Timeout: 35 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &Collector{client: client}
}

// Collect returns only typed claims with Russian labels and a traceable source.
func (c *Collector) Collect(ctx context.Context) ([]app.Candidate, error) {
	queries := []struct {
		query string
		parse func(binding) (app.Candidate, bool)
	}{
		{culturalHeritageQuery, culturalCandidate},
		{intangibleHeritageQuery, intangibleCandidate},
		{teaQuery, teaCandidate},
	}
	var candidates []app.Candidate
	var queryErrors []error
	seen := make(map[string]bool)
	for _, query := range queries {
		bindings, err := c.fetch(ctx, query.query)
		if err != nil {
			queryErrors = append(queryErrors, err)
			continue
		}
		for _, row := range bindings {
			candidate, ok := query.parse(row)
			if ok && !seen[candidate.SourceID] {
				candidates = append(candidates, candidate)
				seen[candidate.SourceID] = true
			}
		}
	}
	return candidates, errors.Join(queryErrors...)
}

type bindingValue struct {
	Value string `json:"value"`
	Lang  string `json:"xml:lang"`
}

type binding struct {
	Item       bindingValue `json:"item"`
	Label      bindingValue `json:"label"`
	Kind       bindingValue `json:"kind"`
	Identifier bindingValue `json:"identifier"`
}

func (c *Collector) fetch(ctx context.Context, query string) ([]binding, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	values := url.Values{"query": {query}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+values.Encode(), http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/sparql-results+json")
	req.Header.Set("User-Agent", userAgent)
	response, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query Wikidata: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("query Wikidata: status %d", response.StatusCode)
	}
	if !strings.Contains(response.Header.Get("Content-Type"), "json") {
		return nil, errors.New("query Wikidata: non-JSON response")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxResponseBytes {
		return nil, errors.New("query Wikidata: response too large")
	}
	var result struct {
		Results struct {
			Bindings []binding `json:"bindings"`
		} `json:"results"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("query Wikidata: %w", err)
	}
	if result.Results.Bindings == nil {
		return nil, errors.New("query Wikidata: missing bindings")
	}
	if len(result.Results.Bindings) > 200 {
		return nil, errors.New("query Wikidata: too many results")
	}
	return result.Results.Bindings, nil
}

func candidateIdentity(row binding) (id, label string, ok bool) {
	const prefix = "http://www.wikidata.org/entity/"
	id = strings.TrimPrefix(row.Item.Value, prefix)
	label = strings.TrimSpace(row.Label.Value)
	if !strings.HasPrefix(row.Item.Value, prefix) || !entityID.MatchString(id) || row.Label.Lang != "ru" || label == "" || len([]rune(label)) > 80 {
		return "", "", false
	}
	for _, r := range label {
		if unicode.IsControl(r) || r == '<' || r == '>' {
			return "", "", false
		}
	}
	return id, label, true
}

func teaCandidate(row binding) (app.Candidate, bool) {
	id, label, ok := candidateIdentity(row)
	if !ok {
		return app.Candidate{}, false
	}
	kind := strings.TrimPrefix(row.Kind.Value, "http://www.wikidata.org/entity/")
	description, known := teaKinds[kind]
	if row.Kind.Value != "http://www.wikidata.org/entity/"+kind || !known {
		return app.Candidate{}, false
	}
	return app.Candidate{Category: "TEA", TextRU: "«" + label + "» относится к " + description + ".",
		SourceURL: "https://www.wikidata.org/wiki/" + id, SourceID: "wikidata:" + id + ":P31:" + kind}, true
}

func culturalCandidate(row binding) (app.Candidate, bool) {
	id, label, ok := candidateIdentity(row)
	if !ok || !culturalSites[id] || !heritageID.MatchString(row.Identifier.Value) {
		return app.Candidate{}, false
	}
	return app.Candidate{Category: "CULTURE",
		TextRU:    "«" + label + "» входит в список объектов Всемирного наследия ЮНЕСКО в Китае.",
		SourceURL: "https://whc.unesco.org/en/list/" + row.Identifier.Value,
		SourceID:  "wikidata:" + id + ":P757:" + row.Identifier.Value}, true
}

func intangibleCandidate(row binding) (app.Candidate, bool) {
	id, label, ok := candidateIdentity(row)
	if !ok || !intangibleID.MatchString(row.Identifier.Value) {
		return app.Candidate{}, false
	}
	return app.Candidate{Category: "CULTURE",
		TextRU:    "«" + label + "» входит в список нематериального культурного наследия ЮНЕСКО.",
		SourceURL: "https://ich.unesco.org/en/RL/" + strings.TrimPrefix(row.Identifier.Value, "RL/"),
		SourceID:  "wikidata:" + id + ":P10221:" + row.Identifier.Value}, true
}
