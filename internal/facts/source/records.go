package source

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var chinaWord = regexp.MustCompile(`(?i)\b(china|chinese)\b`)
var teaWord = regexp.MustCompile(`(?i)\b(tea|teapot|teaware)\b`)
var errSourceBlocked = errors.New("museum API denied further requests")

const (
	metAPI           = "https://collectionapi.metmuseum.org/public/collection/v1.1/search"
	metObjectAPI     = "https://collectionapi.metmuseum.org/public/collection/v1/objects/"
	clevelandAPI     = "https://openaccess-api.clevelandart.org/api/artworks/"
	maxMuseumBody    = 2 << 20
	categoryTea      = "TEA"
	categoryCulture  = "CULTURE"
	fieldTitle       = "title"
	fieldCulture     = "culture"
	fieldDate        = "date"
	fieldMaterial    = "material"
	fieldObjectType  = "object_type"
	fieldDescription = "description"
	queryTea         = "tea"
	queryPorcelain   = "porcelain"
)

// Record contains a bounded, source-backed museum object. Fields has only the
// keys title, culture, date, material, object_type and description.
type Record struct {
	Provider   string
	ExternalID string
	URL        string
	Category   string
	Fields     map[string]string
	Revision   string
}

// CollectRecords obtains tea objects and other Chinese cultural objects from
// two open-data museum APIs. A failed provider does not discard the other one.
func (c *Collector) CollectRecords(ctx context.Context) ([]Record, error) {
	var records []Record
	var errs []error
	for _, collect := range []func(context.Context) ([]Record, error){c.metRecords, c.clevelandRecords} {
		found, err := collect(ctx)
		records = append(records, found...)
		if err != nil {
			errs = append(errs, err)
		}
	}
	return records, errors.Join(errs...)
}

func (c *Collector) museumJSON(ctx context.Context, address string, dst any) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
			return errSourceBlocked
		}
		return fmt.Errorf("museum API status %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxMuseumBody)).Decode(dst)
}

func (c *Collector) metRecords(ctx context.Context) ([]Record, error) {
	var records []Record
	var errs []error
	seen := make(map[int64]bool)
	for _, search := range []struct {
		query, category string
		offset          int
	}{
		{queryTea, categoryTea, 0}, {queryTea, categoryTea, 24}, {queryTea, categoryTea, 48}, {queryTea, categoryTea, 72},
		{queryPorcelain, categoryCulture, 0}, {queryPorcelain, categoryCulture, 24}, {queryPorcelain, categoryCulture, 48},
	} {
		values := url.Values{"q": {search.query}, "geoLocation": {"China"}, "limit": {"24"}, "offset": {strconv.Itoa(search.offset)}}
		var result struct {
			ObjectIDs []int64 `json:"objectIDs"`
		}
		if err := c.museumJSON(ctx, metAPI+"?"+values.Encode(), &result); err != nil {
			errs = append(errs, fmt.Errorf("met search: %w", err))
			if errors.Is(err, errSourceBlocked) {
				break
			}
			continue
		}
		for i, id := range result.ObjectIDs {
			if i >= 24 {
				break
			}
			if id <= 0 || seen[id] {
				continue
			}
			var obj metObject
			if err := c.museumJSON(ctx, metObjectAPI+strconv.FormatInt(id, 10), &obj); err != nil {
				errs = append(errs, fmt.Errorf("met object: %w", err))
				if errors.Is(err, errSourceBlocked) {
					return records, errors.Join(errs...)
				}
				continue
			}
			if rec, ok := obj.record(search.category); ok {
				records = append(records, rec)
				seen[id] = true
			}
		}
	}
	return records, errors.Join(errs...)
}

type metObject struct {
	ObjectID       int64  `json:"objectID"`
	Title          string `json:"title"`
	Culture        string `json:"culture"`
	Country        string `json:"country"`
	ObjectDate     string `json:"objectDate"`
	Medium         string `json:"medium"`
	Classification string `json:"classification"`
	ObjectName     string `json:"objectName"`
	ObjectURL      string `json:"objectURL"`
	IsPublicDomain bool   `json:"isPublicDomain"`
}

func (o metObject) record(category string) (Record, bool) {
	if o.ObjectID <= 0 || !o.IsPublicDomain || !chinese(o.Culture+" "+o.Country) || !validSourceURL(o.ObjectURL, "metmuseum.org") {
		return Record{}, false
	}
	if category == categoryTea && !teaObject(o.Title+" "+o.ObjectName) {
		return Record{}, false
	}
	if category == categoryCulture && teaObject(o.Title+" "+o.ObjectName) {
		return Record{}, false
	}
	return makeRecord("met", strconv.FormatInt(o.ObjectID, 10), o.ObjectURL, category, map[string]string{
		fieldTitle: o.Title, fieldCulture: firstNonempty(o.Culture, o.Country), fieldDate: o.ObjectDate,
		fieldMaterial: o.Medium, fieldObjectType: firstNonempty(o.ObjectName, o.Classification),
	})
}

func (c *Collector) clevelandRecords(ctx context.Context) ([]Record, error) {
	var records []Record
	var errs []error
	seen := make(map[int64]bool)
	for _, search := range []struct {
		query, category string
		skip            int
	}{
		{queryTea, categoryTea, 0}, {queryTea, categoryTea, 100}, {queryTea, categoryTea, 200},
		{"teapot", categoryTea, 0}, {"tea bowl", categoryTea, 0}, {"tea caddy", categoryTea, 0},
		{queryPorcelain, categoryCulture, 0}, {"jade", categoryCulture, 0},
	} {
		values := url.Values{"q": {search.query}, "cc0": {""}, "limit": {"100"}, "skip": {strconv.Itoa(search.skip)}}
		var result struct {
			Data []clevelandObject `json:"data"`
		}
		if err := c.museumJSON(ctx, clevelandAPI+"?"+values.Encode(), &result); err != nil {
			errs = append(errs, fmt.Errorf("cleveland search: %w", err))
			if errors.Is(err, errSourceBlocked) {
				break
			}
			continue
		}
		for i, obj := range result.Data {
			if i >= 100 {
				break
			}
			if seen[obj.ID] {
				continue
			}
			if rec, ok := obj.record(search.category); ok {
				records = append(records, rec)
				seen[obj.ID] = true
			}
		}
	}
	return records, errors.Join(errs...)
}

type clevelandObject struct {
	ID                 int64    `json:"id"`
	Title              string   `json:"title"`
	CreationDate       string   `json:"creation_date"`
	Culture            []string `json:"culture"`
	Technique          string   `json:"technique"`
	Type               string   `json:"type"`
	URL                string   `json:"url"`
	Description        string   `json:"description"`
	ShareLicenseStatus string   `json:"share_license_status"`
}

func (o clevelandObject) record(category string) (Record, bool) {
	if o.ID <= 0 || !strings.EqualFold(o.ShareLicenseStatus, "CC0") || !chinese(strings.Join(o.Culture, " ")) || !validSourceURL(o.URL, "clevelandart.org") {
		return Record{}, false
	}
	if category == categoryTea && !teaObject(o.Title+" "+o.Type) {
		return Record{}, false
	}
	if category == categoryCulture && teaObject(o.Title+" "+o.Type) {
		return Record{}, false
	}
	return makeRecord("cleveland", strconv.FormatInt(o.ID, 10), o.URL, category, map[string]string{
		fieldTitle: o.Title, fieldCulture: strings.Join(o.Culture, "; "), fieldDate: o.CreationDate,
		fieldMaterial: o.Technique, fieldObjectType: o.Type, fieldDescription: o.Description,
	})
}

func makeRecord(provider, id, address, category string, fields map[string]string) (Record, bool) {
	clean := make(map[string]string, len(fields))
	for key, value := range fields {
		value = cleanField(value, 120)
		if key == fieldDescription {
			value = cleanField(fields[key], 1200)
		}
		if value != "" {
			clean[key] = value
		}
	}
	if clean[fieldTitle] == "" || clean[fieldCulture] == "" {
		return Record{}, false
	}
	h := sha256.New()
	for _, key := range []string{fieldTitle, fieldCulture, fieldDate, fieldMaterial, fieldObjectType, fieldDescription} {
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00", key, clean[key])
	}
	return Record{
		Provider: provider, ExternalID: id, URL: address, Category: category,
		Fields: clean, Revision: hex.EncodeToString(h.Sum(nil)),
	}, true
}

func cleanField(value string, maxRunes int) string {
	value = strings.TrimSpace(value)
	if strings.ContainsAny(value, "<>") {
		return ""
	}
	for _, r := range value {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return ""
		}
	}
	runes := []rune(strings.Join(strings.Fields(value), " "))
	if len(runes) > maxRunes {
		runes = runes[:maxRunes]
	}
	return string(runes)
}

func validSourceURL(raw, host string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && (u.Hostname() == host || strings.HasSuffix(u.Hostname(), "."+host)) && u.User == nil && u.Fragment == ""
}

func chinese(value string) bool {
	return chinaWord.MatchString(value)
}

func teaObject(value string) bool {
	return teaWord.MatchString(value)
}

func firstNonempty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
