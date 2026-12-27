package source

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Auchrio/opennews-toolkit/internal/manifest"
)

const testPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="

var testPNGBytes, _ = base64.StdEncoding.DecodeString(testPNGBase64)

func newSource(t *testing.T, title string) (Paths, string) {
	t.Helper()
	dir := t.TempDir()
	if _, err := Init(dir, InitOptions{Title: title}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	paths, err := ResolvePaths(dir, "")
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	return paths, dir
}

func writeTestFile(t *testing.T, p, content string) {
	t.Helper()
	writeTestBytes(t, p, []byte(content))
}

func writeTestBytes(t *testing.T, p string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(b)
}

func loadTestManifest(t *testing.T, paths Paths) *manifest.Manifest {
	t.Helper()
	m, err := paths.LoadManifest()
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	return m
}

func mdStory(title, author, sourceURL string) string {
	return fmt.Sprintf("---\nsourceUrl: %s\n---\n\n# %s\n\nBy %s\n\nPublished: Dec. 25, 2026\n\nThis is a sufficiently long introductory paragraph with enough words for preview extraction.\n",
		sourceURL, title, author)
}

func TestInitCreatesLayout(t *testing.T) {
	dir := t.TempDir()
	mp, err := Init(dir, InitOptions{Title: "The Daily Example", Author: "Example Staff"})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if mp != filepath.Join(dir, "manifest.json") {
		t.Fatalf("manifest path = %q", mp)
	}
	for _, sub := range []string{"manifest.json", "stories", "images"} {
		if _, err := os.Stat(filepath.Join(dir, sub)); err != nil {
			t.Errorf("missing %s: %v", sub, err)
		}
	}
	paths, _ := ResolvePaths(dir, "")
	m := loadTestManifest(t, paths)
	if m.Source.Title != "The Daily Example" || m.Source.Author != "Example Staff" {
		t.Errorf("unexpected source: %+v", m.Source)
	}
	if len(m.Stories) != 0 {
		t.Errorf("stories = %d", len(m.Stories))
	}
	if _, err := Init(dir, InitOptions{}); err == nil {
		t.Fatal("expected error when manifest exists")
	}
	if _, err := Init(dir, InitOptions{Title: "Reset", Force: true}); err != nil {
		t.Fatalf("force init: %v", err)
	}
	if m := loadTestManifest(t, paths); m.Source.Title != "Reset" {
		t.Errorf("force init title = %q", m.Source.Title)
	}
}

func TestAddExtractsMetadataAndIsIdempotentByCanonicalURL(t *testing.T) {
	paths, dir := newSource(t, "Source")
	incoming := filepath.Join(t.TempDir(), "incoming.md")
	writeTestFile(t, incoming, mdStory("Big Story", "Jane Reporter", "https://publisher.example/2026/12/25/big-story"))

	res, err := Add(paths, incoming, AddOptions{SourceURL: "https://www.publisher.example/2026/12/25/big-story/?utm=1"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if res.Action != "added" {
		t.Fatalf("Action = %q", res.Action)
	}
	wantID := IDForSourceURL("https://www.publisher.example/2026/12/25/big-story/?utm=1")
	if res.ID != wantID {
		t.Errorf("ID = %q, want %q", res.ID, wantID)
	}
	if len(res.ID) != 32 {
		t.Errorf("ID length = %d", len(res.ID))
	}
	m := loadTestManifest(t, paths)
	if len(m.Stories) != 1 {
		t.Fatalf("stories = %d", len(m.Stories))
	}
	s := m.Stories[0]
	if s.Title != "Big Story" || s.Author != "Jane Reporter" || s.Preview == "" || s.PublishedAt != "2026-12-25T00:00:00Z" {
		t.Errorf("metadata not filled: %+v", s)
	}
	if s.Link != "./stories/"+wantID+".md" {
		t.Errorf("Link = %q", s.Link)
	}
	storyAbs := filepath.Join(dir, "stories", wantID+".md")
	if _, err := os.Stat(storyAbs); err != nil {
		t.Errorf("story file missing: %v", err)
	}

	// Same canonical URL with www and fragment: idempotent skip.
	res, err = Add(paths, incoming, AddOptions{SourceURL: "https://www.publisher.example/2026/12/25/big-story#frag"})
	if err != nil {
		t.Fatalf("Add again: %v", err)
	}
	if res.Action != "skipped" || res.Duplicate != "sourceUrl" {
		t.Errorf("second add = %+v", res)
	}
	if m := loadTestManifest(t, paths); len(m.Stories) != 1 {
		t.Errorf("stories after idempotent add = %d", len(m.Stories))
	}

	// Error mode without dry-run returns an error.
	if _, err := Add(paths, incoming, AddOptions{SourceURL: "https://publisher.example/2026/12/25/big-story", OnDuplicate: "error"}); err == nil {
		t.Fatal("expected duplicate error")
	}
	// Error mode dry-run previews the conflict without failing.
	res, err = Add(paths, incoming, AddOptions{SourceURL: "https://publisher.example/2026/12/25/big-story", OnDuplicate: "error", DryRun: true})
	if err != nil {
		t.Fatalf("dry-run conflict should not error: %v", err)
	}
	if res.Action != "conflict" {
		t.Errorf("Action = %q", res.Action)
	}

	// Replace keeps the ID and updates metadata.
	res, err = Add(paths, incoming, AddOptions{
		SourceURL:   "https://publisher.example/2026/12/25/big-story",
		Title:       "Big Story Revised",
		OnDuplicate: "replace",
	})
	if err != nil {
		t.Fatalf("replace: %v", err)
	}
	if res.Action != "replaced" || res.ID != wantID {
		t.Errorf("replace result = %+v", res)
	}
	m = loadTestManifest(t, paths)
	if len(m.Stories) != 1 || m.Stories[0].Title != "Big Story Revised" {
		t.Errorf("manifest after replace: %+v", m.Stories)
	}
}

func TestAddHTMLEmbeddedThumbnailAndDryRun(t *testing.T) {
	paths, dir := newSource(t, "Source")
	fixture := filepath.Join("..", "..", "testdata", "single-file-story.html")
	data, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	incoming := filepath.Join(t.TempDir(), "story.html")
	writeTestBytes(t, incoming, data)

	rawBefore := readTestFile(t, paths.ManifestPath)
	res, err := Add(paths, incoming, AddOptions{DryRun: true})
	if err != nil {
		t.Fatalf("dry-run add: %v", err)
	}
	if res.ID == "" {
		t.Fatal("dry-run should compute an ID")
	}
	wantThumb := "./images/" + res.ID + ".png"
	if res.Story == nil || res.Story.Thumbnail != wantThumb {
		t.Errorf("dry-run thumbnail = %+v, want %s", res.Story, wantThumb)
	}
	if readTestFile(t, paths.ManifestPath) != rawBefore {
		t.Fatal("dry-run modified manifest")
	}
	if _, err := os.Stat(filepath.Join(dir, "images", res.ID+".png")); !os.IsNotExist(err) {
		t.Fatal("dry-run wrote thumbnail file")
	}

	res, err = Add(paths, incoming, AddOptions{})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if res.Action != "added" {
		t.Errorf("Action = %q", res.Action)
	}
	m := loadTestManifest(t, paths)
	s := m.Stories[0]
	if s.Title != "U.S. Chip Crackdown Reshapes Global Supply Chains" || s.Author != "Mara Chen" {
		t.Errorf("unexpected metadata: %+v", s)
	}
	if s.Thumbnail != wantThumb {
		t.Errorf("Thumbnail = %q, want %q", s.Thumbnail, wantThumb)
	}
	thumbBytes, err := os.ReadFile(filepath.Join(dir, "images", res.ID+".png"))
	if err != nil || string(thumbBytes) != string(testPNGBytes) {
		t.Errorf("thumbnail bytes mismatch: err=%v len=%d", err, len(thumbBytes))
	}
	if s.SourceURL != "https://publisher.example/2026/12/25/chip-crackdown.html" {
		t.Errorf("SourceURL = %q", s.SourceURL)
	}
}

func TestAddNoAutofillKeepsEmptyMetadata(t *testing.T) {
	paths, _ := newSource(t, "Source")
	incoming := filepath.Join(t.TempDir(), "raw.md")
	writeTestFile(t, incoming, "# Should Not Be Extracted\n\nSome long paragraph with plenty of words for preview purposes here.\n")
	res, err := Add(paths, incoming, AddOptions{NoAutofill: true, Title: "Explicit Title"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if res.ID != IDForPath("raw.md") && len(res.ID) != 32 {
		t.Errorf("ID = %q", res.ID)
	}
	m := loadTestManifest(t, paths)
	s := m.Stories[0]
	if s.Title != "Explicit Title" || s.Preview != "" || s.Author != "" {
		t.Errorf("unexpected story: %+v", s)
	}
}

func TestAddDirDuplicateModes(t *testing.T) {
	paths, dir := newSource(t, "Source")
	incoming := filepath.Join(t.TempDir(), "today")
	writeTestFile(t, filepath.Join(incoming, "a.md"), mdStory("Story A", "Alice", "https://publisher.example/2026/12/25/a"))
	writeTestFile(t, filepath.Join(incoming, "b.md"), mdStory("Story B", "Bob", "https://publisher.example/2026/12/25/b"))
	// Ignored files.
	writeTestFile(t, filepath.Join(incoming, ".hidden.md"), mdStory("Hidden", "X", "https://publisher.example/hidden"))
	writeTestFile(t, filepath.Join(incoming, "temp.tmp"), "# Temp")
	writeTestFile(t, filepath.Join(incoming, "manifest.json"), `{}`)
	writeTestFile(t, filepath.Join(incoming, "images", "x.md"), mdStory("Image Dir", "X", "https://publisher.example/imgdir"))
	writeTestFile(t, filepath.Join(incoming, "stories", "y.md"), mdStory("Stories Dir", "X", "https://publisher.example/sdir"))
	writeTestFile(t, filepath.Join(incoming, "sub", "c.md"), mdStory("Story C", "Carol", "https://publisher.example/2026/12/25/c"))

	res, err := AddDir(paths, incoming, AddDirOptions{})
	if err != nil {
		t.Fatalf("AddDir: %v", err)
	}
	if res.Added != 2 || res.Skipped != 0 || len(res.Items) != 2 {
		t.Fatalf("non-recursive first run = %+v", res)
	}
	m := loadTestManifest(t, paths)
	if len(m.Stories) != 2 {
		t.Fatalf("stories = %d", len(m.Stories))
	}
	firstID := m.Stories[0].ID
	firstContent := readTestFile(t, filepath.Join(dir, "stories", firstID+".md"))

	// Second run: default skip.
	res, err = AddDir(paths, incoming, AddDirOptions{})
	if err != nil {
		t.Fatalf("AddDir skip: %v", err)
	}
	if res.Skipped != 2 || res.Added != 0 {
		t.Fatalf("second run = %+v", res)
	}
	if m := loadTestManifest(t, paths); len(m.Stories) != 2 {
		t.Fatalf("stories after skip = %d", len(m.Stories))
	}

	// Modify a.md and replace.
	writeTestFile(t, filepath.Join(incoming, "a.md"), mdStory("Story A Updated", "Alice", "https://publisher.example/2026/12/25/a"))
	res, err = AddDir(paths, incoming, AddDirOptions{OnDuplicate: "replace"})
	if err != nil {
		t.Fatalf("AddDir replace: %v", err)
	}
	if res.Replaced != 2 {
		t.Fatalf("replace run = %+v", res)
	}
	m = loadTestManifest(t, paths)
	if len(m.Stories) != 2 {
		t.Fatalf("stories after replace = %d", len(m.Stories))
	}
	foundUpdated := false
	for _, s := range m.Stories {
		if s.ID == firstID {
			if s.Title != "Story A Updated" {
				t.Errorf("title not replaced: %q", s.Title)
			}
			foundUpdated = true
		}
	}
	if !foundUpdated {
		t.Error("replace changed the story ID")
	}
	if readTestFile(t, filepath.Join(dir, "stories", firstID+".md")) == firstContent {
		t.Error("story file was not overwritten on replace")
	}

	// Duplicate by title+date only (different file, no sourceUrl).
	writeTestFile(t, filepath.Join(incoming, "dup.md"), "# Story A Updated\n\nBy Alice\n\nPublished: Dec. 25, 2026\n\nAnother long paragraph with enough words for preview extraction purposes.\n")
	res, err = AddDir(paths, incoming, AddDirOptions{})
	if err != nil {
		t.Fatalf("AddDir titleDate: %v", err)
	}
	if res.Skipped == 0 {
		t.Errorf("expected title+date duplicate to be skipped: %+v", res)
	}

	// Error mode with a new conflicting file aborts before writing anything.
	writeTestFile(t, filepath.Join(incoming, "conflict.md"), mdStory("Conflict Copy", "Eve", "https://publisher.example/2026/12/25/a"))
	writeTestFile(t, filepath.Join(incoming, "fresh.md"), mdStory("Fresh Story", "Frank", "https://publisher.example/2026/12/25/fresh"))
	before := readTestFile(t, paths.ManifestPath)
	_, err = AddDir(paths, incoming, AddDirOptions{OnDuplicate: "error"})
	var dupErr *DuplicateError
	if !errors.As(err, &dupErr) {
		t.Fatalf("expected DuplicateError, got %v", err)
	}
	if len(dupErr.Conflicts) == 0 {
		t.Fatal("expected conflicts")
	}
	if readTestFile(t, paths.ManifestPath) != before {
		t.Fatal("error mode modified the manifest")
	}
	if _, err := os.Stat(filepath.Join(dir, "stories", IDForSourceURL("https://publisher.example/2026/12/25/fresh")+".md")); !os.IsNotExist(err) {
		t.Fatal("error mode wrote a story file before aborting")
	}

	// Dry-run in error mode previews the conflict without failing.
	res, err = AddDir(paths, incoming, AddDirOptions{OnDuplicate: "error", DryRun: true})
	if err != nil {
		t.Fatalf("dry-run error mode: %v", err)
	}
	if res.Conflicts == 0 {
		t.Errorf("dry-run conflicts = %+v", res)
	}
	if readTestFile(t, paths.ManifestPath) != before {
		t.Fatal("dry-run error mode modified manifest")
	}

	// Recursive import picks up sub/c.md.
	res, err = AddDir(paths, incoming, AddDirOptions{Recursive: true, OnDuplicate: "skip"})
	if err != nil {
		t.Fatalf("recursive add-dir: %v", err)
	}
	if res.Added == 0 {
		t.Errorf("recursive run should add sub/c.md and fresh.md: %+v", res)
	}
	m = loadTestManifest(t, paths)
	if _, err := paths.LoadManifest(); err != nil {
		t.Fatalf("manifest invalid after add-dir: %v", err)
	}
	foundC := false
	for _, s := range m.Stories {
		if s.Title == "Story C" {
			foundC = true
		}
	}
	if !foundC {
		t.Error("recursive import did not add sub/c.md")
	}
}

func TestAddDirContinuesAfterPerItemAnalysisError(t *testing.T) {
	paths, _ := newSource(t, "Source")
	incoming := filepath.Join(t.TempDir(), "batch")
	writeTestFile(t, filepath.Join(incoming, "a.md"), mdStory("Good Story", "Alice", "https://publisher.example/good"))
	writeTestFile(t, filepath.Join(incoming, "b.md"), mdStory("Bad Sidecar", "Bob", "https://publisher.example/bad"))
	writeTestFile(t, filepath.Join(incoming, "b.md.meta.json"), `{invalid json`)

	res, err := AddDir(paths, incoming, AddDirOptions{})
	if err != nil {
		t.Fatalf("AddDir: %v", err)
	}
	if res.Added != 1 {
		t.Fatalf("Added = %d, items = %+v", res.Added, res.Items)
	}
	hasErrorItem := false
	for _, item := range res.Items {
		if item.Action == "error" {
			hasErrorItem = true
		}
	}
	if !hasErrorItem {
		t.Errorf("expected an error item for invalid sidecar: %+v", res.Items)
	}
	m := loadTestManifest(t, paths)
	if len(m.Stories) != 1 || m.Stories[0].Title != "Good Story" {
		t.Errorf("unexpected manifest: %+v", m.Stories)
	}
}

func TestAddDirURLMap(t *testing.T) {
	paths, _ := newSource(t, "Source")
	incoming := filepath.Join(t.TempDir(), "batch")
	writeTestFile(t, filepath.Join(incoming, "e.md"), "# Mapped Story\n\nBy Gina\n\nA sufficiently long paragraph with plenty of words for the preview extraction.\n")
	mapFile := filepath.Join(t.TempDir(), "urls.txt")
	writeTestFile(t, mapFile, "# comment\ne.md\thttps://publisher.example/2026/01/02/mapped\n")

	res, err := AddDir(paths, incoming, AddDirOptions{SourceURLFile: mapFile})
	if err != nil {
		t.Fatalf("AddDir: %v", err)
	}
	if res.Added != 1 {
		t.Fatalf("Added = %d: %+v", res.Added, res.Items)
	}
	m := loadTestManifest(t, paths)
	s := m.Stories[0]
	if s.SourceURL != "https://publisher.example/2026/01/02/mapped" {
		t.Errorf("SourceURL = %q", s.SourceURL)
	}
	if s.ID != IDForSourceURL("https://publisher.example/2026/01/02/mapped") {
		t.Errorf("ID = %q", s.ID)
	}
	if s.PublishedAt != "2026-01-02T00:00:00Z" {
		t.Errorf("PublishedAt from mapped URL = %q", s.PublishedAt)
	}
}

func TestAddDirEncryptInPlace(t *testing.T) {
	paths, dir := newSource(t, "Source")
	writeTestBytes(t, filepath.Join(dir, "images", "photo.png"), testPNGBytes)
	incoming := filepath.Join(t.TempDir(), "batch")
	writeTestFile(t, filepath.Join(incoming, "enc.md"), "---\nsourceUrl: https://publisher.example/2026/02/03/enc\n---\n\n# Encrypted Story\n\nBy Hank\n\nPublished: Feb. 3, 2026\n\n![Photo](./images/photo.png)\n\nThis paragraph is long enough to serve as the preview for the encrypted story.\n")

	const passphrase = "correct horse battery staple"
	res, err := AddDir(paths, incoming, AddDirOptions{Encrypt: true, Passphrase: passphrase})
	if err != nil {
		t.Fatalf("AddDir encrypt: %v", err)
	}
	if res.Added != 1 || !res.Items[0].Encrypted {
		t.Fatalf("result = %+v", res)
	}
	m := loadTestManifest(t, paths)
	s := m.Stories[0]
	if !s.Encrypted || !strings.HasSuffix(s.Link, ".encrypted") {
		t.Fatalf("story not marked encrypted: %+v", s)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(s.Link, "./")))); err != nil {
		t.Fatalf("encrypted story file missing: %v", err)
	}
	plainLink := strings.TrimSuffix(strings.TrimPrefix(s.Link, "./"), ".encrypted")
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(plainLink))); !os.IsNotExist(err) {
		t.Error("plaintext story file should be removed after in-place encryption")
	}
	if _, err := os.Stat(filepath.Join(dir, "images", "photo.png.encrypted")); err != nil {
		t.Errorf("encrypted image missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "images", "photo.png")); !os.IsNotExist(err) {
		t.Error("plaintext image should be removed after in-place encryption")
	}
	vr, err := Validate(paths, ValidateOptions{Deep: true, Passphrase: passphrase})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !vr.OK {
		t.Fatalf("deep validation failed: %+v", vr.Errors)
	}
}

func TestRemoveDeleteAssetsShared(t *testing.T) {
	paths, dir := newSource(t, "Source")
	writeTestBytes(t, filepath.Join(dir, "images", "shared.png"), testPNGBytes)

	temp := t.TempDir()
	fa := filepath.Join(temp, "a.md")
	writeTestFile(t, fa, "---\nsourceUrl: https://publisher.example/a\n---\n\n# Story A\n\nBy Alice\n\nThis paragraph is long enough to serve as the preview for story A.\n")
	fb := filepath.Join(temp, "b.md")
	writeTestFile(t, fb, "---\nsourceUrl: https://publisher.example/b\n---\n\n# Story B\n\nBy Bob\n\nThis paragraph is long enough to serve as the preview for story B.\n")

	ra, err := Add(paths, fa, AddOptions{SourceURL: "https://publisher.example/a", Thumbnail: "./images/shared.png"})
	if err != nil {
		t.Fatal(err)
	}
	rb, err := Add(paths, fb, AddOptions{SourceURL: "https://publisher.example/b", Thumbnail: "./images/shared.png"})
	if err != nil {
		t.Fatal(err)
	}

	// Dry run reports but does not remove anything.
	dry, err := Remove(paths, ra.ID, RemoveOptions{DeleteAssets: true, DryRun: true})
	if err != nil {
		t.Fatalf("dry-run remove: %v", err)
	}
	if len(dry.RemovedFiles) != 1 {
		t.Fatalf("dry-run should list only the story file: %+v", dry)
	}
	if len(dry.SkippedFiles) != 1 || dry.SkippedFiles[0] != "images/shared.png" {
		t.Fatalf("dry-run should keep shared thumbnail: %+v", dry)
	}
	if m := loadTestManifest(t, paths); len(m.Stories) != 2 {
		t.Fatal("dry-run remove modified manifest")
	}

	res, err := Remove(paths, "https://www.publisher.example/a/", RemoveOptions{DeleteAssets: true})
	if err != nil {
		t.Fatalf("Remove by canonical URL: %v", err)
	}
	if res.ID != ra.ID {
		t.Errorf("removed ID = %q, want %q", res.ID, ra.ID)
	}
	m := loadTestManifest(t, paths)
	if len(m.Stories) != 1 || m.Stories[0].ID != rb.ID {
		t.Fatalf("manifest after remove: %+v", m.Stories)
	}
	// Story file is removed.
	if _, err := os.Stat(filepath.Join(dir, "stories", ra.ID+".md")); !os.IsNotExist(err) {
		t.Error("story file was not deleted")
	}
	// Shared thumbnail must survive.
	if _, err := os.Stat(filepath.Join(dir, "images", "shared.png")); err != nil {
		t.Error("shared thumbnail was deleted")
	}
	if len(res.Warnings) == 0 || len(res.SkippedFiles) == 0 {
		t.Errorf("expected shared asset warning: %+v", res)
	}

	// Removing the last referencing story deletes the shared image.
	res, err = Remove(paths, rb.ID, RemoveOptions{DeleteAssets: true})
	if err != nil {
		t.Fatalf("Remove b: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "images", "shared.png")); !os.IsNotExist(err) {
		t.Error("shared thumbnail should be deleted once unreferenced")
	}
	if len(loadTestManifest(t, paths).Stories) != 0 {
		t.Error("manifest should be empty")
	}

	// Removing an unknown story errors.
	if _, err := Remove(paths, "does-not-exist", RemoveOptions{}); err == nil {
		t.Fatal("expected not-found error")
	}
}

func TestRemoveWithoutDeleteAssetsKeepsFiles(t *testing.T) {
	paths, dir := newSource(t, "Source")
	incoming := filepath.Join(t.TempDir(), "s.md")
	writeTestFile(t, incoming, mdStory("Keep Files", "Kim", "https://publisher.example/keep"))
	res, err := Add(paths, incoming, AddOptions{SourceURL: "https://publisher.example/keep"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Remove(paths, res.ID, RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "stories", res.ID+".md")); err != nil {
		t.Error("story file should remain without --delete-assets")
	}
}

func TestLockContentionReturnsClearError(t *testing.T) {
	paths, _ := newSource(t, "Source")
	lock, err := AcquireLock(paths.Root)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	defer lock.Unlock()

	incoming := filepath.Join(t.TempDir(), "locked.md")
	writeTestFile(t, incoming, mdStory("Locked Story", "Lee", "https://publisher.example/locked"))
	_, err = Add(paths, incoming, AddOptions{SourceURL: "https://publisher.example/locked"})
	if err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("expected lock contention error, got %v", err)
	}
	// Dry-run does not take the lock.
	if _, err := Add(paths, incoming, AddOptions{SourceURL: "https://publisher.example/locked", DryRun: true}); err != nil {
		t.Fatalf("dry-run should work while locked: %v", err)
	}
}

func TestListAndLegacyManifest(t *testing.T) {
	dir := t.TempDir()
	legacy := `{
  "story-one": {"title": "Legacy One", "link": "./stories/one.html", "published": "2026-01-02", "encrypted": true},
  "story-two": {"title": "Legacy Two", "link": "./stories/two.md", "thumbnail": "./images/two.jpg"}
}`
	writeTestFile(t, filepath.Join(dir, "manifest.json"), legacy)
	paths, err := ResolvePaths(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := List(paths)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(res.Stories) != 2 {
		t.Fatalf("rows = %d", len(res.Stories))
	}
	if res.Stories[0].ID != "story-one" || res.Stories[0].Format != "html" || !res.Stories[0].Encrypted || res.Stories[0].Published != "2026-01-02" {
		t.Errorf("row0 = %+v", res.Stories[0])
	}
	if res.Stories[1].ID != "story-two" || res.Stories[1].Format != "md" || res.Stories[1].Encrypted {
		t.Errorf("row1 = %+v", res.Stories[1])
	}

	// Adding to a legacy manifest rewrites it in standard form.
	incoming := filepath.Join(t.TempDir(), "new.md")
	writeTestFile(t, incoming, mdStory("New Standard", "Nia", "https://publisher.example/new"))
	if _, err := Add(paths, incoming, AddOptions{SourceURL: "https://publisher.example/new"}); err != nil {
		t.Fatalf("Add on legacy: %v", err)
	}
	raw := readTestFile(t, paths.ManifestPath)
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("manifest invalid after migration: %v", err)
	}
	if _, ok := parsed["stories"]; !ok {
		t.Fatalf("manifest not migrated to standard form: %s", raw)
	}
	if _, ok := parsed["source"]; !ok {
		t.Fatalf("standard manifest missing source: %s", raw)
	}
}

func TestDeterministicIDHelpers(t *testing.T) {
	if got := IDForSourceURL(""); got != "" {
		t.Errorf("IDForSourceURL('') = %q", got)
	}
	a := IDForSourceURL("https://www.example.com/x/")
	b := IDForSourceURL("https://example.com/x")
	if a == "" || a != b {
		t.Errorf("canonical URL IDs differ: %q vs %q", a, b)
	}
	if len(a) != 32 {
		t.Errorf("ID length = %d", len(a))
	}
	if IDForPath(`a\b.md`) != IDForPath("./A/B.md") {
		t.Error("path IDs should be normalized and case-insensitive")
	}
	if IDForTitleDate("Title", "") != "" {
		t.Error("title+date ID requires both values")
	}
	if IDForTitleDate("  My   Title ", "2026-01-02T00:00:00Z") != IDForTitleDate("my title", "2026-01-02") {
		t.Error("title+date IDs should normalize")
	}
	idx := &manifest.Index{IDs: map[string]int{"base": 0}, URLs: map[string]string{}, TitleDate: map[string]string{}}
	resolved := resolveGeneratedID("base", idx, "seed")
	if resolved == "base" || len(resolved) <= len("base") {
		t.Errorf("collision suffix not applied: %q", resolved)
	}
	if ValidateID("bad/id") == nil || ValidateID("..") == nil || ValidateID("ok-id_1") != nil {
		t.Error("ValidateID misbehaved")
	}
}

func TestResolvePathsManifestOverride(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "nested", "custom.json")
	paths, err := ResolvePaths(dir, other)
	if err != nil {
		t.Fatal(err)
	}
	if paths.Root != filepath.Join(dir, "nested") || paths.ManifestPath != other {
		t.Errorf("paths = %+v", paths)
	}
	if _, rel, ok := paths.ResolveRef("../escape.md"); ok {
		t.Errorf("escape ref allowed: %q", rel)
	}
	if _, rel, ok := paths.ResolveRef("./stories/a.html"); !ok || rel != "stories/a.html" {
		t.Errorf("local ref = %q ok=%v", rel, ok)
	}
}
