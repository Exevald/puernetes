package source

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestCollectRecordsMuseumContracts(t *testing.T) {
	seenTeaOffsets := make(map[string]bool)
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		var body string
		switch {
		case strings.Contains(req.URL.Host, "collectionapi") && strings.HasSuffix(req.URL.Path, "/search"):
			if req.URL.Query().Get("q") == "tea" {
				seenTeaOffsets[req.URL.Query().Get("offset")] = true
				body = `{"objectIDs":[1,2]}`
			} else {
				body = `{"objectIDs":[3]}`
			}
		case strings.HasSuffix(req.URL.Path, "/1"):
			body = `{"objectID":1,"title":"Tea Bowl","culture":"Chinese","objectDate":"12th century","medium":"Stoneware","objectName":"Bowl","objectURL":"https://www.metmuseum.org/art/collection/search/1","isPublicDomain":true}`
		case strings.HasSuffix(req.URL.Path, "/2"):
			body = `{"objectID":2,"title":"Tea Bowl","culture":"Japan","objectURL":"https://www.metmuseum.org/art/collection/search/2","isPublicDomain":true}`
		case strings.HasSuffix(req.URL.Path, "/3"):
			body = `{"objectID":3,"title":"Vase","culture":"China","medium":"Porcelain","objectURL":"https://www.metmuseum.org/art/collection/search/3","isPublicDomain":true}`
		case strings.Contains(req.URL.Host, "clevelandart"):
			if req.URL.Query().Get("q") == "tea" {
				body = `{"data":[{"id":10,"title":"Tea Caddy","culture":["China"],"technique":"Porcelain","type":"Ceramic","url":"https://clevelandart.org/art/10","description":"Used to hold tea.","share_license_status":"CC0"},{"id":11,"title":"Tea Caddy","culture":["England"],"url":"https://clevelandart.org/art/11","share_license_status":"CC0"}]}`
			} else {
				body = `{"data":[{"id":12,"title":"Chinese vase","culture":["China"],"type":"Ceramic","url":"https://evil.example/art/12","share_license_status":"CC0"}]}`
			}
		default:
			t.Fatalf("unexpected request: %s", req.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	records, err := New(client).CollectRecords(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 3 {
		t.Fatalf("got %d records: %+v", len(records), records)
	}
	if len(seenTeaOffsets) != 4 {
		t.Fatalf("expected bounded Met pagination, offsets=%v", seenTeaOffsets)
	}
	if records[0].Provider != "met" || records[0].Category != "TEA" || records[1].Category != "CULTURE" {
		t.Fatalf("unexpected Met records: %+v", records)
	}
	if records[2].Provider != "cleveland" || records[2].Fields["description"] != "Used to hold tea." {
		t.Fatalf("unexpected Cleveland record: %+v", records[2])
	}
	for _, record := range records {
		if len(record.Revision) != 64 {
			t.Fatalf("bad revision: %s", record.Revision)
		}
	}
}

func TestCollectRecordsPartialFailure(t *testing.T) {
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Host, "collectionapi") {
			return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader("unavailable")), Header: make(http.Header)}, nil
		}
		body := `{"data":[{"id":10,"title":"Tea Caddy","culture":["China"],"url":"https://clevelandart.org/art/10","share_license_status":"CC0"}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	records, err := New(client).CollectRecords(context.Background())
	if err == nil || len(records) != 1 {
		t.Fatalf("records=%+v err=%v", records, err)
	}
}

func TestMetStopsAfterAccessDenied(t *testing.T) {
	metCalls := 0
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Host, "collectionapi") {
			metCalls++
			return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader("denied")), Header: make(http.Header)}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[]}`)), Header: make(http.Header)}, nil
	})}
	_, err := New(client).CollectRecords(context.Background())
	if err == nil || metCalls != 1 {
		t.Fatalf("Met calls after access denied: %d, err=%v", metCalls, err)
	}
}

func TestRecordValidationAndRevision(t *testing.T) {
	if chinese("Indochina") || !chinese("China, Fujian") || teaObject("steatite vase") || !teaObject("Tea Caddy") {
		t.Fatal("incorrect relevance matching")
	}
	if validSourceURL("https://metmuseum.org.evil.example/art/1", "metmuseum.org") {
		t.Fatal("accepted foreign URL")
	}
	if validSourceURL("http://www.metmuseum.org/art/1", "metmuseum.org") {
		t.Fatal("accepted insecure URL")
	}
	fields := map[string]string{"title": strings.Repeat("茶", 150), "culture": "China", "description": "<script>bad</script>"}
	first, ok := makeRecord("met", "1", "https://metmuseum.org/art/1", categoryTea, fields)
	if !ok || len([]rune(first.Fields["title"])) != 120 || first.Fields[fieldDescription] != "" {
		t.Fatalf("bad field normalization: %+v", first.Fields)
	}
	fields["title"] = "Different tea bowl"
	second, ok := makeRecord("met", "1", "https://metmuseum.org/art/1", categoryTea, fields)
	if !ok || first.Revision == second.Revision {
		t.Fatal("source changes must change revision")
	}
}
