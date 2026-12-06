package domain

import (
	"errors"
	"net/url"
	"strings"
)

var ErrInvalidItem = errors.New("invalid tea item")
var ErrInvalidStatus = errors.New("invalid tea availability")

type Status string

const (
	Available   Status = "AVAILABLE"
	Unavailable Status = "UNAVAILABLE"
	Archived    Status = "ARCHIVED"
)

func (s Status) Valid() bool {
	return s == Available || s == Unavailable || s == Archived
}

type Details struct {
	Name, Category, Season, Region, Producer, Description, SourceURL, PhotoFileID string
	Tags                                                                          []string
	HarvestYear                                                                   *int
}

func (d Details) Normalize() Details {
	d.Name = strings.TrimSpace(d.Name)
	d.Category = strings.TrimSpace(d.Category)
	d.Season = strings.TrimSpace(d.Season)
	d.Region = strings.TrimSpace(d.Region)
	d.Producer = strings.TrimSpace(d.Producer)
	d.Description = strings.TrimSpace(d.Description)
	d.SourceURL = strings.TrimSpace(d.SourceURL)
	d.PhotoFileID = strings.TrimSpace(d.PhotoFileID)
	d.Tags = append([]string(nil), d.Tags...)
	for i := range d.Tags {
		d.Tags[i] = strings.TrimSpace(d.Tags[i])
	}
	return d
}

type Item struct {
	ID, WorkspaceID string
	Details
	Status  Status
	Version int64
}

func (d Details) Validate() error {
	name := strings.TrimSpace(d.Name)
	if name == "" || len([]rune(name)) > 160 || len([]rune(d.Category)) > 80 ||
		len([]rune(d.Season)) > 40 || len([]rune(d.Region)) > 120 || len([]rune(d.Producer)) > 120 ||
		len([]rune(d.Description)) > 2000 || len(d.SourceURL) > 500 || len(d.PhotoFileID) > 256 || len(d.Tags) > 20 {
		return ErrInvalidItem
	}
	if d.HarvestYear != nil && (*d.HarvestYear < 1800 || *d.HarvestYear > 2200) {
		return ErrInvalidItem
	}
	if d.SourceURL != "" {
		parsed, err := url.Parse(d.SourceURL)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
			return ErrInvalidItem
		}
	}
	seen := make(map[string]bool, len(d.Tags))
	for _, tag := range d.Tags {
		tag = strings.TrimSpace(tag)
		if tag == "" || len([]rune(tag)) > 40 || seen[strings.ToLower(tag)] {
			return ErrInvalidItem
		}
		seen[strings.ToLower(tag)] = true
	}
	return nil
}

func (i *Item) ChangeStatus(next Status) (bool, error) {
	if !next.Valid() {
		return false, ErrInvalidStatus
	}
	if i.Status == next {
		return false, nil
	}
	i.Status = next
	i.Version++
	return true, nil
}
