package manifest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseStandardPreservesUnknownFieldsAndAliases(t *testing.T) {
	input := `{
  "version": 2,
  "source": {
    "title": "Example",
    "author": "Staff",
    "avatar": "./avatar.png",
    "customSource": {"x": 1}
  },
  "stories": [
    {
      "id": "one",
      "title": "Story One",
      "link": "./stories/one.html",
      "date": "2026-12-25",
      "thumbnail": "./images/one.jpg",
      "published": "ignored-because-date-wins",
      "encrypted": true,
      "customStory": [1, 2, 3]
    }
  ],
  "extraTop": "keep"
}`
	m, err := Parse([]byte(input))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if m.Source.Title != "Example" || m.Source.Avatar != "./avatar.png" {
		t.Fatalf("unexpected source: %+v", m.Source)
	}
	if len(m.Stories) != 1 {
		t.Fatalf("stories = %d", len(m.Stories))
	}
	s := m.Stories[0]
	if s.PublishedAt != "2026-12-25" {
		t.Fatalf("alias date not normalized: %q", s.PublishedAt)
	}
	if !s.IsEncrypted() || s.LinkFormat() != "html" {
		t.Fatalf("unexpected story flags: %+v", s)
	}
	if string(s.Extra["customStory"]) != "[1, 2, 3]" {
		t.Fatalf("story unknown field lost: %s", s.Extra["customStory"])
	}
	if string(m.Source.Extra["customSource"]) != `{"x": 1}` {
		t.Fatalf("source unknown field lost: %s", m.Source.Extra["customSource"])
	}
	if string(m.Extra["extraTop"]) != `"keep"` {
		t.Fatalf("top unknown field lost: %s", m.Extra["extraTop"])
	}

	out, err := m.MarshalIndent()
	if err != nil {
		t.Fatalf("MarshalIndent: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("output invalid JSON: %v\n%s", err, out)
	}
	text := string(out)
	for _, want := range []string{`"customStory"`, `"customSource"`, `"extraTop"`, `"publishedAt"`, `"encrypted": true`} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %s:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{`"date"`, `"published":`} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("alias %s should be normalized away:\n%s", unwanted, text)
		}
	}
}

func TestParseStripsUTF8BOM(t *testing.T) {
	input := "\ufeff" + `{"source":{"title":"BOM Source"},"stories":[{"id":"a","title":"A","link":"./stories/a.md"}]}`
	m, err := Parse([]byte(input))
	if err != nil {
		t.Fatalf("Parse with BOM: %v", err)
	}
	if m.Source.Title != "BOM Source" || len(m.Stories) != 1 || m.Stories[0].ID != "a" {
		t.Fatalf("unexpected manifest: %+v", m)
	}
}

func TestParseLegacyMapManifest(t *testing.T) {
	input := `{
  "zebra": {"title": "Zebra", "link": "./stories/z.md", "sourceUrl": "https://example.com/z", "extra": true},
  "alpha": {"title": "Alpha", "link": "./stories/a.html", "published": "2026-01-02T03:04:05Z"}
}`
	m, err := Parse([]byte(input))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !m.Legacy {
		t.Fatal("expected Legacy=true")
	}
	if len(m.Stories) != 2 || m.Stories[0].ID != "alpha" || m.Stories[1].ID != "zebra" {
		t.Fatalf("legacy IDs not sorted/normalized: %+v", m.Stories)
	}
	if m.Stories[1].Extra["extra"] == nil {
		t.Fatal("legacy unknown field lost")
	}
	out, err := m.MarshalIndent()
	if err != nil {
		t.Fatal(err)
	}
	var standard struct {
		Source  map[string]any   `json:"source"`
		Stories []map[string]any `json:"stories"`
	}
	if err := json.Unmarshal(out, &standard); err != nil {
		t.Fatalf("normalized manifest invalid: %v\n%s", err, out)
	}
	if len(standard.Stories) != 2 || standard.Stories[0]["id"] != "alpha" {
		t.Fatalf("unexpected normalized stories: %+v", standard.Stories)
	}
}

func TestParseRejectsInvalidManifests(t *testing.T) {
	cases := []string{
		``,
		`[]`,
		`null`,
		`{"stories": {}}`,
		`{"source": []}`,
		`{"source": {"title": 5}}`,
		`{"stories": [5]}`,
		`{"stories": [{"title": "x", "encrypted": "yes"}]}`,
		`{"id1": "not-an-object"}`,
	}
	for _, input := range cases {
		if _, err := Parse([]byte(input)); err == nil {
			t.Errorf("expected error for %q", input)
		}
	}
}

func TestEmptyObjectBecomesStandardEmptyManifest(t *testing.T) {
	m, err := Parse([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.Legacy || len(m.Stories) != 0 {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	out, err := m.MarshalIndent()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"stories": []`) {
		t.Fatalf("stories must marshal as an empty array:\n%s", out)
	}
}

func TestStoreHelperAndEffectiveEncrypted(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "manifest.json")
	m := &Manifest{Source: Source{Title: "T"}, Stories: []Story{
		{ID: "a", Title: "A", Link: "./stories/a.md", PublishedAt: "2026-01-02T03:04:05Z"},
		{ID: "b", Title: "B", Link: "./stories/b.html.encrypted"},
		{ID: "c", Title: "C", Link: "./stories/c.html?x=1"},
	}}
	if err := SaveAtomic(p, m); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Stories) != 3 {
		t.Fatalf("stories = %d", len(loaded.Stories))
	}
	if loaded.Stories[0].IsEncrypted() || loaded.Stories[0].LinkFormat() != "md" {
		t.Fatalf("story 0 wrong: %+v", loaded.Stories[0])
	}
	if !loaded.Stories[1].IsEncrypted() || loaded.Stories[1].LinkFormat() != "html" {
		t.Fatalf("story 1 wrong: %+v", loaded.Stories[1])
	}
	if loaded.Stories[2].IsEncrypted() || loaded.Stories[2].LinkFormat() != "html" {
		t.Fatalf("story 2 wrong: %+v", loaded.Stories[2])
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "manifest.json" {
		t.Fatalf("temp files left behind: %v", entries)
	}
}

func TestCanonicalStoryURL(t *testing.T) {
	cases := map[string]string{
		"https://www.Example.com/News/Story/?utm=1#frag":    "https://example.com/News/Story",
		"http://example.com/":                               "http://example.com",
		"https://unwall.app/https://publisher.example/a/b/": "https://publisher.example/a/b",
		"https://www.unwall.app/publisher/article?x=1":      "publisher/article",
		"  https://example.com/path///  ":                   "https://example.com/path",
		"":                                                  "",
	}
	for input, want := range cases {
		if got := CanonicalStoryURL(input); got != want {
			t.Errorf("CanonicalStoryURL(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestDuplicateIndexAndLookup(t *testing.T) {
	m := &Manifest{Stories: []Story{
		{ID: "one", Title: "  Big  Story ", PublishedAt: "2026-12-25T09:00:00Z", SourceURL: "https://www.example.com/story/?a=1"},
		{ID: "two", Title: "Other", PublishedAt: "2026-12-25", SourceURL: "https://example.com/other"},
	}}
	idx := m.BuildIndex()
	if idx.IDs["one"] != 0 || idx.IDs["two"] != 1 {
		t.Fatalf("IDs index: %+v", idx.IDs)
	}
	if idx.URLs["https://example.com/story"] != "one" {
		t.Fatalf("URLs index: %+v", idx.URLs)
	}
	if idx.TitleDate["big story|2026-12-25"] != "one" {
		t.Fatalf("TitleDate index: %+v", idx.TitleDate)
	}
	if got := m.FindByIDOrURL("one"); got != 0 {
		t.Fatalf("lookup by id = %d", got)
	}
	if got := m.FindByIDOrURL("https://www.example.com/story?x=2"); got != 0 {
		t.Fatalf("lookup by canonical URL = %d", got)
	}
	if got := m.FindByIDOrURL("missing"); got != -1 {
		t.Fatalf("lookup missing = %d", got)
	}
}

func TestCanonicalizePath(t *testing.T) {
	cases := map[string]string{
		"images/a.jpg":              "./images/a.jpg",
		"./stories/x.html":          "./stories/x.html",
		"stories/../images/a.jpg":   "./images/a.jpg",
		"../outside.jpg":            "../outside.jpg",
		"https://example.com/a.jpg": "https://example.com/a.jpg",
		"data:image/png;base64,AA":  "data:image/png;base64,AA",
		"/absolute/path.jpg":        "/absolute/path.jpg",
		"./a.jpg?v=1#x":             "./a.jpg?v=1#x",
	}
	for input, want := range cases {
		if got := CanonicalizePath(input); got != want {
			t.Errorf("CanonicalizePath(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestRewriteURL(t *testing.T) {
	cases := []struct {
		ref  string
		mode RewriteMode
		opts RewriteOptions
		want string
	}{
		{"./images/a.jpg", RewriteEncrypt, RewriteOptions{}, "./images/a.jpg.encrypted"},
		{"images/a.jpg?x=1#y", RewriteEncrypt, RewriteOptions{}, "images/a.jpg.encrypted?x=1#y"},
		{"./images/a.jpg.encrypted", RewriteEncrypt, RewriteOptions{}, "./images/a.jpg.encrypted"},
		{"data:image/png;base64,AA", RewriteEncrypt, RewriteOptions{}, "data:image/png;base64,AA"},
		{"https://cdn.example/a.jpg", RewriteEncrypt, RewriteOptions{}, "https://cdn.example/a.jpg"},
		{"https://cdn.example/a.jpg?x=1", RewriteEncrypt, RewriteOptions{EncryptRemote: true}, "https://cdn.example/a.jpg.encrypted?x=1"},
		{"/absolute/a.jpg", RewriteEncrypt, RewriteOptions{}, "/absolute/a.jpg"},
		{"#anchor", RewriteEncrypt, RewriteOptions{}, "#anchor"},
		{"./images/a.jpg.encrypted?v=2", RewriteDecrypt, RewriteOptions{}, "./images/a.jpg?v=2"},
		{"https://cdn.example/a.jpg.encrypted", RewriteDecrypt, RewriteOptions{}, "https://cdn.example/a.jpg"},
	}
	for _, tc := range cases {
		if got := RewriteURL(tc.ref, tc.mode, tc.opts); got != tc.want {
			t.Errorf("RewriteURL(%q, %v) = %q, want %q", tc.ref, tc.mode, got, tc.want)
		}
	}
}

func TestRewriteMarkdownImages(t *testing.T) {
	input := "# Story\n\n![alt](./images/photo.jpg \"Title\")\n\n![[images/wiki.png|100]]\n\n<img src=\"./images/unchanged.jpg\">\n"
	out, err := RewriteContent([]byte(input), KindMarkdown, RewriteEncrypt, RewriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{
		`![alt](./images/photo.jpg.encrypted "Title")`,
		`![[images/wiki.png.encrypted|100]]`,
		`<img src="./images/unchanged.jpg">`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	back, err := RewriteContent(out, KindMarkdown, RewriteDecrypt, RewriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if string(back) != input {
		t.Fatalf("decrypt rewrite did not round-trip:\n got: %s\nwant: %s", back, input)
	}
	refs, err := CollectMediaRefs([]byte(input), KindMarkdown)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 || refs[0] != "./images/photo.jpg" || refs[1] != "images/wiki.png" {
		t.Fatalf("refs = %v", refs)
	}
}

func TestRewriteHTMLImagesAndSrcset(t *testing.T) {
	input := `<!doctype html><html><head><title>T</title></head><body>
<img src="./images/a.jpg" alt="A">
<img srcset="data:image/png;base64,AAAA 1x, ./images/b.jpg 2x" src="./images/c.jpg"/>
<video poster="images/poster.jpg"></video><p>Text &amp; more</p>
</body></html>`
	out, err := RewriteContent([]byte(input), KindHTML, RewriteEncrypt, RewriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{
		`src="./images/a.jpg.encrypted"`,
		`srcset="data:image/png;base64,AAAA 1x, ./images/b.jpg.encrypted 2x"`,
		`src="./images/c.jpg.encrypted"`,
		`poster="images/poster.jpg.encrypted"`,
		`<p>Text &amp; more</p>`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	back, err := RewriteContent(out, KindHTML, RewriteDecrypt, RewriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`src="./images/a.jpg"`, `./images/b.jpg 2x`, `poster="images/poster.jpg"`} {
		if !strings.Contains(string(back), want) {
			t.Errorf("decrypt rewrite missing %q in:\n%s", want, back)
		}
	}
	refs, err := CollectMediaRefs([]byte(input), KindHTML)
	if err != nil {
		t.Fatal(err)
	}
	wantRefs := []string{
		"./images/a.jpg",
		"data:image/png;base64,AAAA",
		"./images/b.jpg",
		"./images/c.jpg",
		"images/poster.jpg",
	}
	if len(refs) != len(wantRefs) {
		t.Fatalf("refs = %v, want %v", refs, wantRefs)
	}
	for i := range wantRefs {
		if refs[i] != wantRefs[i] {
			t.Errorf("ref[%d] = %q, want %q", i, refs[i], wantRefs[i])
		}
	}
}

func TestLocalRefRelPath(t *testing.T) {
	cases := []struct {
		ref  string
		want string
		ok   bool
	}{
		{"./images/a.jpg", "images/a.jpg", true},
		{"images/my%20photo.jpg?x=1", "images/my photo.jpg", true},
		{"../escape.jpg", "", false},
		{"/abs.jpg", "", false},
		{"https://example.com/a.jpg", "", false},
		{"data:image/png;base64,AA", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := LocalRefRelPath(tc.ref)
		if got != tc.want || ok != tc.ok {
			t.Errorf("LocalRefRelPath(%q) = (%q, %v), want (%q, %v)", tc.ref, got, ok, tc.want, tc.ok)
		}
	}
}
