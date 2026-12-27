package metadata

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Auchrio/opennews-toolkit/internal/manifest"
)

func TestMergeStoryPrecedence(t *testing.T) {
	existing := manifest.Story{
		ID:          "abc",
		Title:       "Existing Title",
		Author:      "",
		Preview:     "",
		PublishedAt: "",
		SourceURL:   "https://example.com/existing",
		Link:        "./stories/abc.md",
		Extra:       map[string]json.RawMessage{"custom": json.RawMessage(`"keep"`)},
	}
	extracted := Result{
		Title:       "Extracted Title",
		Author:      "Extracted Author",
		Preview:     "Extracted preview text.",
		PublishedAt: "2026-01-02T00:00:00Z",
		SourceURL:   "https://example.com/extracted",
	}
	sidecar := &Sidecar{Author: "Sidecar Author"}

	// Without overwrite: existing title and sourceUrl win over extracted; the
	// sidecar author wins over extracted; preview falls back to extracted.
	story, report, err := MergeStory(existing, extracted, sidecar, Overrides{}, MergeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if story.Title != "Existing Title" {
		t.Errorf("Title = %q", story.Title)
	}
	if story.Author != "Sidecar Author" {
		t.Errorf("Author = %q", story.Author)
	}
	if story.Preview != "Extracted preview text." {
		t.Errorf("Preview = %q", story.Preview)
	}
	if story.PublishedAt != "2026-01-02T00:00:00Z" {
		t.Errorf("PublishedAt = %q", story.PublishedAt)
	}
	if story.SourceURL != "https://example.com/existing" {
		t.Errorf("SourceURL = %q", story.SourceURL)
	}
	if string(story.Extra["custom"]) != `"keep"` {
		t.Errorf("unknown field lost: %s", story.Extra["custom"])
	}
	if story.Link != "./stories/abc.md" || story.ID != "abc" {
		t.Errorf("identity fields changed: %+v", story)
	}
	filled := map[string]string{}
	for _, c := range report.Filled {
		filled[c.Field] = c.Source
	}
	if filled["author"] != "sidecar" || filled["preview"] != "extracted" {
		t.Errorf("unexpected report: %+v", report.Filled)
	}
	if len(report.Missing) != 0 {
		t.Errorf("Missing = %v", report.Missing)
	}

	// With overwrite: extracted replaces existing unless sidecar/override wins.
	story, _, err = MergeStory(existing, extracted, sidecar, Overrides{}, MergeOptions{Overwrite: true})
	if err != nil {
		t.Fatal(err)
	}
	if story.Title != "Extracted Title" {
		t.Errorf("overwrite Title = %q", story.Title)
	}
	if story.SourceURL != "https://example.com/extracted" {
		t.Errorf("overwrite SourceURL = %q", story.SourceURL)
	}
	if story.Author != "Sidecar Author" {
		t.Errorf("overwrite Author = %q", story.Author)
	}

	// CLI overrides win over everything.
	story, _, err = MergeStory(existing, extracted, sidecar, Overrides{
		Title: "Override Title", Author: "Override Author", PublishedAt: "2026-02-03",
	}, MergeOptions{Overwrite: true})
	if err != nil {
		t.Fatal(err)
	}
	if story.Title != "Override Title" || story.Author != "Override Author" {
		t.Errorf("override failed: %+v", story)
	}
	if story.PublishedAt != "2026-02-03T00:00:00Z" {
		t.Errorf("override PublishedAt = %q", story.PublishedAt)
	}
}

func TestMergeStoryNormalizesDateAndThumbnailPath(t *testing.T) {
	story, _, err := MergeStory(manifest.Story{Link: "./stories/x.md"}, Result{}, nil, Overrides{
		Title:       "  Spaced   Title ",
		PublishedAt: "Dec. 25, 2026",
		Thumbnail:   "images/photo.jpg",
	}, MergeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if story.Title != "Spaced Title" {
		t.Errorf("Title = %q", story.Title)
	}
	if story.PublishedAt != "2026-12-25T00:00:00Z" {
		t.Errorf("PublishedAt = %q", story.PublishedAt)
	}
	if story.Thumbnail != "./images/photo.jpg" {
		t.Errorf("Thumbnail = %q", story.Thumbnail)
	}
}

func TestMergeStoryRejectsInvalidOverrideDate(t *testing.T) {
	_, _, err := MergeStory(manifest.Story{}, Result{}, nil, Overrides{PublishedAt: "not a date"}, MergeOptions{})
	if err == nil {
		t.Fatal("expected error for invalid override date")
	}
}

func TestMergeStoryReportsMissing(t *testing.T) {
	story, report, err := MergeStory(manifest.Story{}, Result{}, nil, Overrides{}, MergeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if story.Title != "" {
		t.Errorf("Title = %q", story.Title)
	}
	if !reflect.DeepEqual(report.Missing, []string{"title", "link"}) {
		t.Errorf("Missing = %v", report.Missing)
	}
}

func TestMergeStoryDoesNotWipeExistingWhenExtractedEmpty(t *testing.T) {
	story, _, err := MergeStory(manifest.Story{Title: "Keep", Author: "Keep Author"}, Result{}, nil, Overrides{}, MergeOptions{Overwrite: true})
	if err != nil {
		t.Fatal(err)
	}
	if story.Title != "Keep" || story.Author != "Keep Author" {
		t.Errorf("existing values wiped: %+v", story)
	}
}

func TestLoadSidecar(t *testing.T) {
	dir := t.TempDir()
	storyPath := filepath.Join(dir, "article.html")
	if err := os.WriteFile(storyPath, []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	sc, err := LoadSidecar(storyPath)
	if err != nil {
		t.Fatal(err)
	}
	if sc != nil {
		t.Fatalf("expected nil sidecar, got %+v", sc)
	}
	sidecarPath := storyPath + ".meta.json"
	if err := os.WriteFile(sidecarPath, []byte(`{"title":"T","author":"A","date":"2026-01-01","source_url":"https://x/y","image":"./img.png"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	sc, err = LoadSidecar(storyPath)
	if err != nil {
		t.Fatal(err)
	}
	if sc == nil || sc.Title != "T" || sc.Author != "A" || sc.PublishedAt != "2026-01-01" || sc.SourceURL != "https://x/y" || sc.Thumbnail != "./img.png" {
		t.Fatalf("unexpected sidecar: %+v", sc)
	}

	// <file-without-ext>.meta.json also works.
	other := filepath.Join(dir, "story.md")
	if err := os.WriteFile(other, []byte("# T"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "story.meta.json"), []byte(`{"author":"Alt"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	sc, err = LoadSidecar(other)
	if err != nil {
		t.Fatal(err)
	}
	if sc == nil || sc.Author != "Alt" {
		t.Fatalf("unexpected alt sidecar: %+v", sc)
	}
}

func TestSaveDataURIImage(t *testing.T) {
	root := t.TempDir()
	rel, mt, saved, err := SaveDataURIImage(root, "story-1", "data:image/png;base64,"+tinyPNGBase64)
	if err != nil || !saved {
		t.Fatalf("SaveDataURIImage: %v saved=%v", err, saved)
	}
	if rel != "./images/story-1.png" || mt != "image/png" {
		t.Fatalf("rel=%q mt=%q", rel, mt)
	}
	data, err := os.ReadFile(filepath.Join(root, "images", "story-1.png"))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 || data[0] != 0x89 {
		t.Fatalf("unexpected image bytes: %x", data)
	}

	// Non-data URI is a no-op.
	rel, _, saved, err = SaveDataURIImage(root, "story-1", "./images/x.jpg")
	if err != nil || saved || rel != "" {
		t.Fatalf("non-data URI should be skipped: rel=%q saved=%v err=%v", rel, saved, err)
	}
	// Non-image data URI errors.
	if _, _, _, err := SaveDataURIImage(root, "story-1", "data:text/plain;base64,aGk="); err == nil {
		t.Fatal("expected error for non-image data URI")
	}
}
