package metadata

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Auchrio/opennews-toolkit/internal/manifest"
	"github.com/Auchrio/opennews-toolkit/internal/media"
)

// Overrides are explicit command-line values that take highest precedence.
type Overrides struct {
	ID          string
	Title       string
	Author      string
	Preview     string
	PublishedAt string
	SourceURL   string
	Thumbnail   string
}

// MergeOptions controls merge behavior.
type MergeOptions struct {
	Overwrite  bool
	MaxPreview int
}

// FillChange describes one metadata field that was filled or changed.
type FillChange struct {
	Field  string `json:"field"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

// FillReport describes the outcome of merging metadata into a story.
type FillReport struct {
	Filled  []FillChange `json:"filled,omitempty"`
	Missing []string     `json:"missing,omitempty"`
}

// Sidecar is explicit per-file metadata stored in <file>.meta.json.
type Sidecar struct {
	Title       string
	Author      string
	Preview     string
	PublishedAt string
	Thumbnail   string
	SourceURL   string
}

// LoadSidecar loads <file>.meta.json or <file-without-ext>.meta.json if it
// exists. It returns (nil, nil) when no sidecar exists.
func LoadSidecar(storyPath string) (*Sidecar, error) {
	candidates := []string{
		storyPath + ".meta.json",
		strings.TrimSuffix(storyPath, filepath.Ext(storyPath)) + ".meta.json",
	}
	for _, candidate := range candidates {
		data, err := os.ReadFile(candidate)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		sc, err := ParseSidecar(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", candidate, err)
		}
		return sc, nil
	}
	return nil, nil
}

// ParseSidecar decodes sidecar JSON, accepting common alias field names.
func ParseSidecar(data []byte) (*Sidecar, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("invalid sidecar JSON: %w", err)
	}
	get := func(keys ...string) string {
		for _, k := range keys {
			v, ok := raw[k]
			if !ok {
				continue
			}
			var s string
			if err := json.Unmarshal(v, &s); err == nil && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	sc := &Sidecar{
		Title:       get("title"),
		Author:      get("author"),
		Preview:     get("preview", "description", "summary"),
		PublishedAt: get("publishedAt", "published_at", "date", "published"),
		Thumbnail:   get("thumbnail", "image"),
		SourceURL:   get("sourceUrl", "source_url", "sourceURL", "canonical"),
	}
	return sc, nil
}

func (s *Sidecar) val(field string) string {
	if s == nil {
		return ""
	}
	switch field {
	case "title":
		return s.Title
	case "author":
		return s.Author
	case "preview":
		return s.Preview
	case "publishedAt":
		return s.PublishedAt
	case "thumbnail":
		return s.Thumbnail
	case "sourceUrl":
		return s.SourceURL
	}
	return ""
}

// MergeStory merges CLI overrides, sidecar metadata, existing manifest values,
// and extracted metadata into a story. Precedence:
// overrides > sidecar > existing (unless Overwrite) > extracted > existing.
// Unknown fields in existing are preserved.
func MergeStory(existing manifest.Story, extracted Result, sidecar *Sidecar, overrides Overrides, opts MergeOptions) (manifest.Story, FillReport, error) {
	story := existing
	if story.Extra == nil {
		story.Extra = make(map[string]json.RawMessage)
	}
	report := FillReport{}

	choose := func(override, sidecarVal, current, ext string) (string, string) {
		switch {
		case override != "":
			return override, "override"
		case sidecarVal != "":
			return sidecarVal, "sidecar"
		case current != "" && !opts.Overwrite:
			return current, "existing"
		case ext != "":
			return ext, "extracted"
		default:
			return current, ""
		}
	}

	apply := func(field, override, sidecarVal, current, ext string, set func(string)) error {
		value, source := choose(override, sidecarVal, current, ext)
		if field == "publishedAt" && value != "" {
			normalized, err := NormalizePublishedAt(value)
			if err != nil {
				if source == "override" || source == "sidecar" {
					return fmt.Errorf("invalid %s value %q", field, value)
				}
				normalized = value
			}
			value = normalized
		}
		value = strings.TrimSpace(value)
		if field == "thumbnail" {
			value = manifest.CanonicalizePath(value)
		}
		set(value)
		if value != "" && value != current {
			report.Filled = append(report.Filled, FillChange{Field: field, Value: value, Source: source})
		}
		return nil
	}

	if err := apply("title", overrides.Title, sidecar.val("title"), story.Title, extracted.Title, func(v string) { story.Title = normalizeSpace(v) }); err != nil {
		return story, report, err
	}
	if err := apply("author", overrides.Author, sidecar.val("author"), story.Author, extracted.Author, func(v string) { story.Author = normalizeSpace(v) }); err != nil {
		return story, report, err
	}
	if err := apply("preview", overrides.Preview, sidecar.val("preview"), story.Preview, extracted.Preview, func(v string) { story.Preview = normalizeSpace(v) }); err != nil {
		return story, report, err
	}
	if err := apply("publishedAt", overrides.PublishedAt, sidecar.val("publishedAt"), story.PublishedAt, extracted.PublishedAt, func(v string) { story.PublishedAt = v }); err != nil {
		return story, report, err
	}
	if err := apply("sourceUrl", overrides.SourceURL, sidecar.val("sourceUrl"), story.SourceURL, extracted.SourceURL, func(v string) { story.SourceURL = v }); err != nil {
		return story, report, err
	}
	// Thumbnail may only take a value when a valid image exists; alias existing
	// thumbnail values through canonicalization.
	if err := apply("thumbnail", overrides.Thumbnail, sidecar.val("thumbnail"), story.Thumbnail, extracted.ThumbnailURI, func(v string) { story.Thumbnail = v }); err != nil {
		return story, report, err
	}

	if story.Title == "" {
		report.Missing = append(report.Missing, "title")
	}
	if story.Link == "" {
		report.Missing = append(report.Missing, "link")
	}
	return story, report, nil
}

// IsDataURI reports whether raw is a data URI.
func IsDataURI(raw string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "data:")
}

// SaveDataURIImage decodes an image data URI and writes it to
// <root>/images/<id>.<ext>. It returns the manifest-relative path
// (./images/<id>.<ext>) and the media type. When raw is not a data URI it
// returns ("", "", false, nil).
func SaveDataURIImage(root, id, raw string) (relPath string, mediaType string, saved bool, err error) {
	if !IsDataURI(raw) {
		return "", "", false, nil
	}
	mt, data, ok := DecodeDataURI(raw)
	if !ok || len(data) == 0 {
		return "", "", false, fmt.Errorf("invalid image data URI")
	}
	if !media.IsImageMime(mt) {
		return "", "", false, fmt.Errorf("data URI media type %q is not an image", mt)
	}
	ext := media.ExtForMime(mt)
	filename := sanitizeIDForFilename(id)
	if filename == "" {
		filename = "thumbnail"
	}
	rel := "./images/" + filename + "." + ext
	imagesDir := filepath.Join(root, "images")
	if err := os.MkdirAll(imagesDir, 0o755); err != nil {
		return "", "", false, err
	}
	if err := os.WriteFile(filepath.Join(imagesDir, filename+"."+ext), data, 0o644); err != nil {
		return "", "", false, err
	}
	return rel, mt, true, nil
}

// PlannedDataURIPath returns the manifest-relative path where a data URI image
// would be written for a story id, without writing anything.
func PlannedDataURIPath(id, raw string) (string, bool) {
	if !IsDataURI(raw) {
		return "", false
	}
	mt, data, ok := DecodeDataURI(raw)
	if !ok || len(data) == 0 || !media.IsImageMime(mt) {
		return "", false
	}
	filename := sanitizeIDForFilename(id)
	if filename == "" {
		filename = "thumbnail"
	}
	return "./images/" + filename + "." + media.ExtForMime(mt), true
}

func sanitizeIDForFilename(id string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(id) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), ".-")
	if containsDotDot(out) {
		return ""
	}
	return out
}

func containsDotDot(s string) bool {
	return strings.Contains(s, "..")
}
