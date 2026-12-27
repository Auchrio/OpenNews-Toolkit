package metadata

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var dateLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05Z07:00",
	"2006-01-02 15:04:05",
	"2006-01-02",
	"2006/01/02",
	time.RFC1123Z,
	time.RFC1123,
	time.RFC822Z,
	time.RFC822,
	time.RFC850,
	time.ANSIC,
	"January 2, 2006",
	"January 2 2006",
	"Jan 2, 2006",
	"Jan. 2, 2006",
	"Jan 2 2006",
	"Jan. 2 2006",
	"2 January 2006",
	"2 Jan 2006",
	"2 Jan. 2006",
	"January 2, 2006 15:04",
	"Jan 2, 2006 15:04",
	"Jan. 2, 2006 15:04",
}

var (
	reISODate     = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`)
	reMonthFirst  = regexp.MustCompile(`(?i)\b(?:January|February|March|April|May|June|July|August|September|October|November|December|Sept|Jan|Feb|Mar|Apr|Jun|Jul|Aug|Sep|Oct|Nov|Dec)\.?\s+\d{1,2},\s+\d{4}\b`)
	reDayFirst    = regexp.MustCompile(`(?i)\b\d{1,2}\s+(?:January|February|March|April|May|June|July|August|September|October|November|December|Sept|Jan|Feb|Mar|Apr|Jun|Jul|Aug|Sep|Oct|Nov|Dec)\.?\s+\d{4}\b`)
	reURLPathDate = regexp.MustCompile(`/(\d{4})/(\d{1,2})/(\d{1,2})(?:/|$)`)
	reURLISODate  = regexp.MustCompile(`/(\d{4})-(\d{2})-(\d{2})(?:/|$)`)
	reSept        = regexp.MustCompile(`(?i)\bSept(\.?)\s+`)
)

// ParseDate attempts to parse common date representations. Dates without a
// timezone are treated as UTC.
func ParseDate(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	value = reSept.ReplaceAllString(value, "Sep$1 ")
	for _, layout := range dateLayouts {
		if t, err := time.Parse(layout, value); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// NormalizePublishedAt converts a date or timestamp to ISO 8601
// (time.RFC3339). An empty input returns an empty string.
func NormalizePublishedAt(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	t, ok := ParseDate(value)
	if !ok {
		return "", fmt.Errorf("unrecognized date %q", value)
	}
	return t.Format(time.RFC3339), nil
}

// DateFromText finds the earliest date pattern in text and normalizes it.
func DateFromText(text string) string {
	type match struct {
		index int
		value string
	}
	var best *match
	for _, re := range []*regexp.Regexp{reISODate, reMonthFirst, reDayFirst} {
		loc := re.FindStringIndex(text)
		if loc == nil {
			continue
		}
		val := text[loc[0]:loc[1]]
		if _, ok := ParseDate(val); !ok {
			continue
		}
		if best == nil || loc[0] < best.index {
			best = &match{index: loc[0], value: val}
		}
	}
	if best == nil {
		return ""
	}
	normalized, err := NormalizePublishedAt(best.value)
	if err != nil {
		return ""
	}
	return normalized
}

// DateFromURL extracts a date from a /YYYY/MM/DD/ style path.
func DateFromURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	pathPart := raw
	if u, err := url.Parse(raw); err == nil && u.Path != "" {
		pathPart = u.Path
	}
	if loc := reURLPathDate.FindStringSubmatch(pathPart); loc != nil {
		if normalized, err := NormalizePublishedAt(fmt.Sprintf("%s-%s-%s", loc[1], loc[2], loc[3])); err == nil {
			if _, err := time.Parse("2006-01-02", fmt.Sprintf("%s-%s-%s", loc[1], loc[2], loc[3])); err == nil {
				return normalized
			}
		}
	}
	if loc := reURLISODate.FindStringSubmatch(pathPart); loc != nil {
		if normalized, err := NormalizePublishedAt(loc[1] + "-" + loc[2] + "-" + loc[3]); err == nil {
			return normalized
		}
	}
	return ""
}
