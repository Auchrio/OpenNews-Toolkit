package manifest

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseArchivesPreservesEntryFormsAndUnknownFields(t *testing.T) {
	input := `{
  "source": {
    "title": "Hub",
    "recommendedSources": ["./nyt/manifest.json", "./wsj/"]
  },
  "stories": [
    {"id": "one", "title": "One", "link": "./stories/one.md"}
  ],
  "archives": [
    "./archive/2025.json",
    {"url": "./archive/2024.json", "label": "2024"},
    {"link": "./archive/2023.json"}
  ]
}`
	m, err := Parse([]byte(input))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(m.Archives) != 3 {
		t.Fatalf("archives = %d", len(m.Archives))
	}
	if !m.Archives[0].Bare || m.Archives[0].URL != "./archive/2025.json" {
		t.Errorf("archive 0 = %+v", m.Archives[0])
	}
	if m.Archives[1].Bare || m.Archives[1].URL != "./archive/2024.json" || m.Archives[1].Key != "url" {
		t.Errorf("archive 1 = %+v", m.Archives[1])
	}
	if string(m.Archives[1].Extra["label"]) != `"2024"` {
		t.Errorf("archive 1 extra = %s", m.Archives[1].Extra["label"])
	}
	if m.Archives[2].Bare || m.Archives[2].URL != "./archive/2023.json" || m.Archives[2].Key != "link" {
		t.Errorf("archive 2 = %+v", m.Archives[2])
	}
	if _, ok := m.Extra["archives"]; ok {
		t.Fatal("archives should not remain in top-level Extra")
	}
	if len(m.Source.RecommendedSources) != 2 || m.Source.RecommendedSources[0] != "./nyt/manifest.json" {
		t.Errorf("recommendedSources = %v", m.Source.RecommendedSources)
	}

	out, err := m.MarshalIndent()
	if err != nil {
		t.Fatalf("MarshalIndent: %v", err)
	}
	var parsed struct {
		Archives []json.RawMessage `json:"archives"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("output invalid JSON: %v\n%s", err, out)
	}
	if len(parsed.Archives) != 3 {
		t.Fatalf("round-trip archives = %d\n%s", len(parsed.Archives), out)
	}
	if string(parsed.Archives[0]) != `"./archive/2025.json"` {
		t.Errorf("string archive changed: %s", parsed.Archives[0])
	}
	text := string(out)
	for _, want := range []string{`"label": "2024"`, `"link": "./archive/2023.json"`, `"recommendedSources"`} {
		if !strings.Contains(text, want) {
			t.Errorf("output missing %s:\n%s", want, text)
		}
	}
}

func TestParseArchiveFileForms(t *testing.T) {
	arrayInput := `[
  {"id": "old", "title": "Old", "link": "../stories/old.md", "custom": "keep"},
  {"id": "older", "title": "Older", "link": "../stories/older.html", "encrypted": true}
]`
	a, err := ParseArchive([]byte(arrayInput))
	if err != nil {
		t.Fatalf("ParseArchive array: %v", err)
	}
	if a.Object || len(a.Stories) != 2 {
		t.Fatalf("unexpected archive: %+v", a)
	}
	if a.Stories[0].ID != "old" || a.Stories[0].Link != "../stories/old.md" || string(a.Stories[0].Extra["custom"]) != `"keep"` {
		t.Errorf("story 0 = %+v", a.Stories[0])
	}
	if !a.Stories[1].IsEncrypted() {
		t.Errorf("story 1 encrypted flag missing: %+v", a.Stories[1])
	}
	out, err := a.MarshalIndent()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(strings.TrimSpace(string(out)), "[") || !strings.Contains(string(out), `"custom": "keep"`) {
		t.Errorf("array archive output:\n%s", out)
	}

	objectInput := `{
  "source": {"title": "Archive Source"},
  "stories": [
    {"id": "x", "title": "X", "link": "../stories/x.md"}
  ],
  "extra": 1
}`
	obj, err := ParseArchive([]byte(objectInput))
	if err != nil {
		t.Fatalf("ParseArchive object: %v", err)
	}
	if !obj.Object || len(obj.Stories) != 1 || obj.Stories[0].ID != "x" {
		t.Fatalf("unexpected object archive: %+v", obj)
	}
	if string(obj.Extra["source"]) == "" || string(obj.Extra["extra"]) != "1" {
		t.Errorf("object archive extras lost: %+v", obj.Extra)
	}
	out, err = obj.MarshalIndent()
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("object archive output invalid: %v\n%s", err, out)
	}
	if _, ok := parsed["source"]; !ok {
		t.Errorf("object archive source lost:\n%s", out)
	}

	for _, input := range []string{"", "null", `"text"`, `{"stories": {}}`, `[5]`} {
		if _, err := ParseArchive([]byte(input)); err == nil {
			t.Errorf("expected error for archive input %q", input)
		}
	}
}

func TestLocalRefRelPathFrom(t *testing.T) {
	cases := []struct {
		base string
		ref  string
		want string
		ok   bool
	}{
		{"archive", "../stories/x.md", "stories/x.md", true},
		{"archive", "./2025.md", "archive/2025.md", true},
		{"archive", "deep/x.md", "archive/deep/x.md", true},
		{"archive", "../../escape.md", "", false},
		{"", "../escape.md", "", false},
		{"archive", "https://example.com/x.md", "", false},
		{"archive", "/abs/x.md", "", false},
		{"archive", "", "", false},
	}
	for _, tc := range cases {
		got, ok := LocalRefRelPathFrom(tc.base, tc.ref)
		if got != tc.want || ok != tc.ok {
			t.Errorf("LocalRefRelPathFrom(%q, %q) = (%q, %v), want (%q, %v)", tc.base, tc.ref, got, ok, tc.want, tc.ok)
		}
	}
}

func TestLocalSubSourceName(t *testing.T) {
	cases := map[string]string{
		"./nyt/manifest.json":               "nyt",
		"./nyt/":                            "nyt",
		"./nyt":                             "nyt",
		"nyt/manifest.json":                 "nyt",
		"./nyt/manifest.json.encrypted":     "nyt",
		"./manifest.json":                   "",
		"manifest.json":                     "",
		"./nyt/sub/manifest.json":           "",
		"./nyt/data.json":                   "",
		"https://example.org/manifest.json": "",
		"":                                  "",
	}
	for ref, want := range cases {
		if got := LocalSubSourceName(ref); got != want {
			t.Errorf("LocalSubSourceName(%q) = %q, want %q", ref, got, want)
		}
	}
}

func TestStoryContentKindHonorsFormatHints(t *testing.T) {
	htmlStory, err := Parse([]byte(`{"stories":[{"id":"a","title":"A","link":"./stories/a.txt","format":"html"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if htmlStory.Stories[0].ContentKind() != KindHTML || htmlStory.Stories[0].LinkFormat() != "html" {
		t.Errorf("format hint not honored: %+v", htmlStory.Stories[0])
	}
	typeStory, err := Parse([]byte(`{"stories":[{"id":"b","title":"B","link":"./stories/b.txt","type":"text/html"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if typeStory.Stories[0].ContentKind() != KindHTML {
		t.Errorf("type hint not honored: %+v", typeStory.Stories[0])
	}
	plain, err := Parse([]byte(`{"stories":[{"id":"c","title":"C","link":"./stories/c.md"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if plain.Stories[0].ContentKind() != KindMarkdown {
		t.Errorf("markdown extension kind = %v", plain.Stories[0].ContentKind())
	}
}
