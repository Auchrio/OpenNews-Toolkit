// Package manifest reads, normalizes, saves, and rewrites OpenNews manifests.
package manifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Source is the metadata block of a standard manifest.
type Source struct {
	Title              string                     `json:"title,omitempty"`
	Description        string                     `json:"description,omitempty"`
	Author             string                     `json:"author,omitempty"`
	Logo               string                     `json:"logo,omitempty"`
	Avatar             string                     `json:"avatar,omitempty"`
	Key                string                     `json:"key,omitempty"`
	RecommendedSources []string                   `json:"recommendedSources,omitempty"`
	Extra              map[string]json.RawMessage `json:"-"`
}

// ArchiveEntry is one entry in a manifest's "archives" array. It is either a
// bare URL string or an object with a "url" or "link" field.
type ArchiveEntry struct {
	URL   string
	Bare  bool // written as a bare string
	Key   string
	Extra map[string]json.RawMessage
}

// Story is one entry in a standard manifest. Known fields are normalized while
// unknown fields are retained in Extra.
type Story struct {
	ID          string                     `json:"id"`
	Title       string                     `json:"title"`
	Author      string                     `json:"author,omitempty"`
	Link        string                     `json:"link"`
	Thumbnail   string                     `json:"thumbnail,omitempty"`
	Preview     string                     `json:"preview,omitempty"`
	PublishedAt string                     `json:"publishedAt,omitempty"`
	Encrypted   bool                       `json:"encrypted,omitempty"`
	Key         string                     `json:"key,omitempty"`
	SourceURL   string                     `json:"sourceUrl,omitempty"`
	Extra       map[string]json.RawMessage `json:"-"`
}

// Manifest is a normalized standard OpenNews manifest.
type Manifest struct {
	Source   Source                     `json:"source"`
	Stories  []Story                    `json:"stories"`
	Archives []ArchiveEntry             `json:"archives,omitempty"`
	Extra    map[string]json.RawMessage `json:"-"`
	Legacy   bool                       `json:"-"`
}

var sourceKnown = map[string]bool{
	"title": true, "description": true, "author": true, "logo": true,
	"avatar": true, "key": true, "recommendedSources": true,
}

var storyKnown = map[string]bool{
	"id": true, "title": true, "author": true, "link": true, "thumbnail": true,
	"preview": true, "publishedAt": true, "date": true, "published": true,
	"encrypted": true, "key": true, "sourceUrl": true,
}

// Parse decodes either a standard manifest or a legacy map manifest and
// normalizes it into the standard form.
func Parse(data []byte) (*Manifest, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("manifest: expected a JSON object")
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &top); err != nil {
		return nil, fmt.Errorf("manifest: invalid JSON: %w", err)
	}
	if top == nil {
		return nil, fmt.Errorf("manifest: expected a JSON object")
	}

	_, hasStories := top["stories"]
	_, hasSource := top["source"]
	if hasStories || hasSource || len(top) == 0 {
		return parseStandard(top)
	}
	return parseLegacy(top)
}

func parseStandard(top map[string]json.RawMessage) (*Manifest, error) {
	m := &Manifest{
		Stories: make([]Story, 0),
		Extra:   make(map[string]json.RawMessage),
	}
	if raw, ok := top["source"]; ok {
		src, err := parseSourceRaw(raw)
		if err != nil {
			return nil, err
		}
		m.Source = src
	}
	if raw, ok := top["stories"]; ok && !isJSONNull(raw) {
		var list []json.RawMessage
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, fmt.Errorf("manifest: stories must be an array: %w", err)
		}
		m.Stories = make([]Story, 0, len(list))
		for i, item := range list {
			story, err := parseStoryRaw(item, "")
			if err != nil {
				return nil, fmt.Errorf("manifest: story %d: %w", i, err)
			}
			m.Stories = append(m.Stories, story)
		}
	}
	if raw, ok := top["archives"]; ok && !isJSONNull(raw) {
		entries, err := parseArchivesRaw(raw)
		if err != nil {
			return nil, err
		}
		m.Archives = entries
	}
	for key, raw := range top {
		if key == "source" || key == "stories" || key == "archives" {
			continue
		}
		m.Extra[key] = raw
	}
	return m, nil
}

func parseArchivesRaw(raw json.RawMessage) ([]ArchiveEntry, error) {
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("manifest: archives must be an array: %w", err)
	}
	entries := make([]ArchiveEntry, 0, len(list))
	for i, item := range list {
		entry, err := parseArchiveEntry(item)
		if err != nil {
			return nil, fmt.Errorf("manifest: archive %d: %w", i, err)
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func parseArchiveEntry(raw json.RawMessage) (ArchiveEntry, error) {
	if isJSONNull(raw) {
		return ArchiveEntry{}, fmt.Errorf("archive entry must be a string or object")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var value string
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return ArchiveEntry{}, fmt.Errorf("archive entry must be a string")
		}
		return ArchiveEntry{URL: value, Bare: true}, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil || fields == nil {
		return ArchiveEntry{}, fmt.Errorf("archive entry must be a string or object")
	}
	entry := ArchiveEntry{Key: "url", Extra: make(map[string]json.RawMessage)}
	for _, key := range []string{"url", "link"} {
		value, ok := fields[key]
		if !ok {
			continue
		}
		var text string
		if err := decodeString(value, "archives."+key, &text); err != nil {
			return ArchiveEntry{}, err
		}
		if text != "" {
			entry.URL = text
			entry.Key = key
			break
		}
	}
	if entry.URL == "" {
		return ArchiveEntry{}, fmt.Errorf("archive object must have a string url or link")
	}
	for key, value := range fields {
		if key == "url" || key == "link" {
			continue
		}
		entry.Extra[key] = value
	}
	return entry, nil
}

func parseLegacy(top map[string]json.RawMessage) (*Manifest, error) {
	m := &Manifest{
		Stories: make([]Story, 0, len(top)),
		Extra:   make(map[string]json.RawMessage),
		Legacy:  true,
	}
	keys := make([]string, 0, len(top))
	for key := range top {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, id := range keys {
		if id == "archives" {
			entries, err := parseArchivesRaw(top[id])
			if err != nil {
				return nil, err
			}
			m.Archives = entries
			continue
		}
		story, err := parseStoryRaw(top[id], id)
		if err != nil {
			return nil, fmt.Errorf("manifest: legacy story %q: %w", id, err)
		}
		m.Stories = append(m.Stories, story)
	}
	return m, nil
}

func parseSourceRaw(raw json.RawMessage) (Source, error) {
	var src Source
	if isJSONNull(raw) {
		return src, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return src, fmt.Errorf("manifest: source must be an object: %w", err)
	}
	if fields == nil {
		return src, fmt.Errorf("manifest: source must be an object")
	}
	targets := []struct {
		key string
		dst *string
	}{
		{"title", &src.Title},
		{"description", &src.Description},
		{"author", &src.Author},
		{"logo", &src.Logo},
		{"avatar", &src.Avatar},
		{"key", &src.Key},
	}
	for _, target := range targets {
		if value, ok := fields[target.key]; ok {
			if err := decodeString(value, "source."+target.key, target.dst); err != nil {
				return src, err
			}
		}
	}
	if value, ok := fields["recommendedSources"]; ok && !isJSONNull(value) {
		if err := json.Unmarshal(value, &src.RecommendedSources); err != nil {
			return src, fmt.Errorf("manifest: source.recommendedSources must be an array of strings: %w", err)
		}
	}
	src.Extra = make(map[string]json.RawMessage)
	for key, value := range fields {
		if !sourceKnown[key] {
			src.Extra[key] = value
		}
	}
	return src, nil
}

func parseStoryRaw(raw json.RawMessage, forcedID string) (Story, error) {
	var story Story
	if isJSONNull(raw) {
		return story, fmt.Errorf("story entry must be an object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return story, fmt.Errorf("story entry must be an object: %w", err)
	}
	if fields == nil {
		return story, fmt.Errorf("story entry must be an object")
	}
	strFields := []struct {
		key string
		dst *string
	}{
		{"id", &story.ID},
		{"title", &story.Title},
		{"author", &story.Author},
		{"link", &story.Link},
		{"thumbnail", &story.Thumbnail},
		{"preview", &story.Preview},
		{"publishedAt", &story.PublishedAt},
		{"key", &story.Key},
		{"sourceUrl", &story.SourceURL},
	}
	for _, field := range strFields {
		if value, ok := fields[field.key]; ok {
			if err := decodeString(value, field.key, field.dst); err != nil {
				return story, err
			}
		}
	}
	if story.PublishedAt == "" {
		for _, alias := range []string{"date", "published"} {
			if value, ok := fields[alias]; ok {
				var parsed string
				if err := decodeString(value, alias, &parsed); err != nil {
					return story, err
				}
				if parsed != "" {
					story.PublishedAt = parsed
					break
				}
			}
		}
	}
	if value, ok := fields["encrypted"]; ok {
		if err := decodeBool(value, "encrypted", &story.Encrypted); err != nil {
			return story, err
		}
	}
	if forcedID != "" {
		story.ID = forcedID
	}
	story.Extra = make(map[string]json.RawMessage)
	for key, value := range fields {
		if !storyKnown[key] {
			story.Extra[key] = value
		}
	}
	return story, nil
}

func decodeString(raw json.RawMessage, field string, dst *string) error {
	if isJSONNull(raw) {
		return nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return fmt.Errorf("manifest: %s must be a string", field)
	}
	*dst = value
	return nil
}

func decodeBool(raw json.RawMessage, field string, dst *bool) error {
	if isJSONNull(raw) {
		return nil
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return fmt.Errorf("manifest: %s must be a boolean", field)
	}
	*dst = value
	return nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// MarshalJSON serializes the manifest in standard form while preserving
// unknown fields at every level.
func (m Manifest) MarshalJSON() ([]byte, error) {
	out := make(map[string]json.RawMessage)
	for key, raw := range m.Extra {
		if key == "source" || key == "stories" || key == "archives" || raw == nil {
			continue
		}
		out[key] = raw
	}
	sourceRaw, err := m.Source.marshalRaw()
	if err != nil {
		return nil, err
	}
	out["source"] = sourceRaw

	storyList := make([]json.RawMessage, 0, len(m.Stories))
	for i := range m.Stories {
		raw, err := m.Stories[i].marshalRaw()
		if err != nil {
			return nil, err
		}
		storyList = append(storyList, raw)
	}
	storiesRaw, err := json.Marshal(storyList)
	if err != nil {
		return nil, err
	}
	out["stories"] = storiesRaw
	if len(m.Archives) > 0 {
		archivesRaw, err := marshalArchives(m.Archives)
		if err != nil {
			return nil, err
		}
		out["archives"] = archivesRaw
	}
	return json.Marshal(out)
}

func marshalArchives(entries []ArchiveEntry) (json.RawMessage, error) {
	list := make([]json.RawMessage, 0, len(entries))
	for _, entry := range entries {
		if entry.Bare {
			raw, err := json.Marshal(entry.URL)
			if err != nil {
				return nil, err
			}
			list = append(list, raw)
			continue
		}
		obj := make(map[string]json.RawMessage)
		for key, raw := range entry.Extra {
			if raw != nil {
				obj[key] = raw
			}
		}
		key := entry.Key
		if key == "" {
			key = "url"
		}
		rawURL, err := json.Marshal(entry.URL)
		if err != nil {
			return nil, err
		}
		obj[key] = rawURL
		raw, err := json.Marshal(obj)
		if err != nil {
			return nil, err
		}
		list = append(list, raw)
	}
	return json.Marshal(list)
}

func (s Source) marshalRaw() (json.RawMessage, error) {
	out := make(map[string]json.RawMessage)
	for key, raw := range s.Extra {
		if !sourceKnown[key] && raw != nil {
			out[key] = raw
		}
	}
	setString(out, "title", s.Title)
	setString(out, "description", s.Description)
	setString(out, "author", s.Author)
	setString(out, "logo", s.Logo)
	setString(out, "avatar", s.Avatar)
	setString(out, "key", s.Key)
	if len(s.RecommendedSources) > 0 {
		raw, err := json.Marshal(s.RecommendedSources)
		if err != nil {
			return nil, err
		}
		out["recommendedSources"] = raw
	}
	return json.Marshal(out)
}

func (s Story) marshalRaw() (json.RawMessage, error) {
	out := make(map[string]json.RawMessage)
	for key, raw := range s.Extra {
		if !storyKnown[key] && raw != nil {
			out[key] = raw
		}
	}
	setStringAlways(out, "id", s.ID)
	setStringAlways(out, "title", s.Title)
	setStringAlways(out, "link", s.Link)
	setString(out, "author", s.Author)
	setString(out, "thumbnail", s.Thumbnail)
	setString(out, "preview", s.Preview)
	setString(out, "publishedAt", s.PublishedAt)
	if s.Encrypted {
		out["encrypted"] = json.RawMessage("true")
	}
	setString(out, "key", s.Key)
	setString(out, "sourceUrl", s.SourceURL)
	return json.Marshal(out)
}

func setString(out map[string]json.RawMessage, key, value string) {
	if value == "" {
		return
	}
	raw, _ := json.Marshal(value)
	out[key] = raw
}

func setStringAlways(out map[string]json.RawMessage, key, value string) {
	raw, _ := json.Marshal(value)
	out[key] = raw
}

// MarshalIndent serializes the manifest as indented JSON with a trailing
// newline.
func (m *Manifest) MarshalIndent() ([]byte, error) {
	compact, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, compact, "", "  "); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// Load reads and parses a manifest file.
func Load(manifestPath string) (*Manifest, error) {
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, err
	}
	m, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", manifestPath, err)
	}
	return m, nil
}

// SaveAtomic writes the manifest using a temp file in the same directory,
// fsync, close, and rename.
func SaveAtomic(manifestPath string, m *Manifest) error {
	data, err := m.MarshalIndent()
	if err != nil {
		return err
	}
	dir := filepath.Dir(manifestPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(manifestPath); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, ".manifest-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, manifestPath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// IsEncrypted reports whether a story is treated as encrypted by the reader:
// explicit encrypted:true or a link ending in .encrypted.
func (s Story) IsEncrypted() bool {
	if s.Encrypted {
		return true
	}
	link := s.Link
	if i := strings.IndexAny(link, "?#"); i >= 0 {
		link = link[:i]
	}
	return strings.HasSuffix(link, ".encrypted")
}

// ContentKind returns the story format, honoring the optional OpenNews "format"
// or "type" hints before falling back to the link extension.
func (s Story) ContentKind() ContentKind {
	for _, key := range []string{"format", "type"} {
		raw, ok := s.Extra[key]
		if !ok {
			continue
		}
		var hint string
		if err := json.Unmarshal(raw, &hint); err != nil {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(hint)) {
		case "html", "text/html":
			return KindHTML
		}
	}
	return ContentKindForPath(s.Link)
}

// LinkFormat returns "html", "md", or another extension for the story link.
func (s Story) LinkFormat() string {
	if s.ContentKind() == KindHTML {
		return "html"
	}
	link := s.Link
	if i := strings.IndexAny(link, "?#"); i >= 0 {
		link = link[:i]
	}
	link = strings.TrimSuffix(link, ".encrypted")
	ext := strings.ToLower(path.Ext(link))
	switch ext {
	case ".html", ".htm":
		return "html"
	case ".md", ".markdown":
		return "md"
	case "":
		return ""
	default:
		return strings.TrimPrefix(ext, ".")
	}
}

// CanonicalStoryURL normalizes a source URL for duplicate detection.
func CanonicalStoryURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	for _, prefix := range []string{
		"https://unwall.app/", "http://unwall.app/",
		"https://www.unwall.app/", "http://www.unwall.app/",
	} {
		if strings.HasPrefix(lower, prefix) {
			raw = raw[len(prefix):]
			break
		}
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if u, err := parseAbsoluteURL(raw); err == nil {
		return u
	}
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	return strings.TrimRight(raw, "/")
}

func parseAbsoluteURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("not absolute")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String(), nil
}

// NormalizedTitle lowercases, trims, and collapses whitespace in a title.
func NormalizedTitle(title string) string {
	return strings.ToLower(strings.Join(strings.Fields(title), " "))
}

// NormalizedDateKey reduces an ISO date or timestamp to YYYY-MM-DD when
// possible.
func NormalizedDateKey(publishedAt string) string {
	value := strings.TrimSpace(publishedAt)
	if value == "" {
		return ""
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t.Format("2006-01-02")
		}
	}
	if len(value) >= 10 && value[4] == '-' && value[7] == '-' {
		return value[:10]
	}
	return strings.ToLower(value)
}

// TitleDateKey builds a duplicate-detection key from title and published date.
func (s Story) TitleDateKey() string {
	title := NormalizedTitle(s.Title)
	date := NormalizedDateKey(s.PublishedAt)
	if title == "" || date == "" {
		return ""
	}
	return title + "|" + date
}

// Index is the duplicate-detection view of a manifest.
type Index struct {
	IDs       map[string]int
	URLs      map[string]string
	TitleDate map[string]string
}

// BuildIndex builds duplicate-detection indexes. First occurrences win.
func (m *Manifest) BuildIndex() *Index {
	idx := &Index{
		IDs:       make(map[string]int, len(m.Stories)),
		URLs:      make(map[string]string, len(m.Stories)),
		TitleDate: make(map[string]string, len(m.Stories)),
	}
	for i := range m.Stories {
		s := &m.Stories[i]
		if s.ID != "" {
			if _, exists := idx.IDs[s.ID]; !exists {
				idx.IDs[s.ID] = i
			}
		}
		if canonical := CanonicalStoryURL(s.SourceURL); canonical != "" {
			if _, exists := idx.URLs[canonical]; !exists {
				idx.URLs[canonical] = s.ID
			}
		}
		if key := s.TitleDateKey(); key != "" {
			if _, exists := idx.TitleDate[key]; !exists {
				idx.TitleDate[key] = s.ID
			}
		}
	}
	return idx
}

// FromStory records a story at index i in the duplicate indexes.
func (idx *Index) FromStory(s Story, i int) {
	if s.ID != "" {
		idx.IDs[s.ID] = i
	}
	if canonical := CanonicalStoryURL(s.SourceURL); canonical != "" {
		idx.URLs[canonical] = s.ID
	}
	if key := s.TitleDateKey(); key != "" {
		idx.TitleDate[key] = s.ID
	}
}

// FindByIDOrURL finds a story by ID, exact sourceUrl, or canonical sourceUrl.
func (m *Manifest) FindByIDOrURL(query string) int {
	query = strings.TrimSpace(query)
	if query == "" {
		return -1
	}
	for i := range m.Stories {
		if m.Stories[i].ID == query {
			return i
		}
	}
	for i := range m.Stories {
		if m.Stories[i].SourceURL == query {
			return i
		}
	}
	canonical := CanonicalStoryURL(query)
	if canonical == "" {
		return -1
	}
	for i := range m.Stories {
		if CanonicalStoryURL(m.Stories[i].SourceURL) == canonical {
			return i
		}
	}
	return -1
}

// CanonicalizePath rewrites relative paths to start with "./".
func CanonicalizePath(value string) string {
	if value == "" {
		return value
	}
	trimmed := strings.TrimSpace(value)
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") ||
		strings.Contains(lower, "://") || strings.HasPrefix(lower, "data:") ||
		strings.HasPrefix(lower, "mailto:") {
		return trimmed
	}
	suffix := ""
	if i := strings.IndexAny(trimmed, "?#"); i >= 0 {
		suffix = trimmed[i:]
		trimmed = trimmed[:i]
	}
	if trimmed == "" {
		return value
	}
	if strings.HasPrefix(trimmed, "/") {
		return trimmed + suffix
	}
	trimmed = strings.ReplaceAll(trimmed, "\\", "/")
	cleaned := path.Clean(trimmed)
	if cleaned == "." {
		return "." + suffix
	}
	if !strings.HasPrefix(cleaned, "./") && !strings.HasPrefix(cleaned, "../") {
		cleaned = "./" + cleaned
	}
	return cleaned + suffix
}
