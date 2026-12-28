package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Auchrio/opennews-toolkit/internal/envelope"
	"github.com/Auchrio/opennews-toolkit/internal/manifest"
)

const (
	hubStoryMarkdown    = "# Alpha Story\n\n![Photo](./images/photo.png)\n\nAlpha body.\n"
	hubOldStoryMarkdown = "# Archived Story\n\nOld body.\n"
)

func writeHubFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "manifest.json"), []byte(`{
  "source": {
    "title": "Hub",
    "recommendedSources": ["./alpha/manifest.json", "./beta/"]
  },
  "stories": []
}`))
	writeFile(t, filepath.Join(root, "logo.png"), testPNG)

	writeFile(t, filepath.Join(root, "alpha", "manifest.json"), []byte(`{
  "source": {"title": "Alpha Source"},
  "stories": [
    {"id": "a1", "title": "Alpha Story", "link": "./stories/a1.md", "thumbnail": "./images/photo.png"}
  ],
  "archives": ["./archive/2025.json"]
}`))
	writeFile(t, filepath.Join(root, "alpha", "stories", "a1.md"), []byte(hubStoryMarkdown))
	writeFile(t, filepath.Join(root, "alpha", "stories", "old1.md"), []byte(hubOldStoryMarkdown))
	writeFile(t, filepath.Join(root, "alpha", "images", "photo.png"), testPNG)
	writeFile(t, filepath.Join(root, "alpha", "archive", "2025.json"), []byte(`[
  {"id": "old1", "title": "Archived Story", "link": "../stories/old1.md", "thumbnail": "../images/photo.png"}
]`))

	writeFile(t, filepath.Join(root, "beta", "manifest.json"), []byte(`{
  "source": {"title": "Beta Source"},
  "stories": [
    {"id": "b1", "title": "Beta Story", "link": "./stories/b1.md"}
  ]
}`))
	writeFile(t, filepath.Join(root, "beta", "stories", "b1.md"), []byte("# Beta Story\n"))
	return root
}

type hubIndex struct {
	Manifest          string `json:"manifest"`
	ManifestEncrypted bool   `json:"manifestEncrypted"`
	Sources           []struct {
		Name string `json:"name"`
	} `json:"sources"`
}

func TestDiscoverSourcesHubAndSingleWithExternalRecommendations(t *testing.T) {
	root := writeHubFixture(t)
	names, multi, err := DiscoverSources(root)
	if err != nil {
		t.Fatalf("DiscoverSources hub: %v", err)
	}
	if !multi || !reflect.DeepEqual(names, []string{"alpha", "beta"}) {
		t.Fatalf("names=%v multi=%v", names, multi)
	}

	// External recommendedSources do not turn a normal source into a hub.
	single := writePlainFixture(t)
	writeFile(t, filepath.Join(single, "manifest.json"), []byte(`{
  "source": {"title": "Single", "recommendedSources": ["https://example.org/other/manifest.json"]},
  "stories": [{"id": "s1", "title": "Story", "link": "./stories/s1.md"}]
}`))
	names, multi, err = DiscoverSources(single)
	if err != nil || multi || len(names) != 0 {
		t.Fatalf("single with external recommendations: names=%v multi=%v err=%v", names, multi, err)
	}
}

func TestHubMultiSourcePlainMode(t *testing.T) {
	root := writeHubFixture(t)
	srv, err := New(Config{Root: root, Mode: ModePlain})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := srv.Handler()

	rec := doGET(t, h, "/manifest.json", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"title": "Hub"`) ||
		!strings.Contains(rec.Body.String(), "./alpha/manifest.json") {
		t.Fatalf("hub manifest: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("hub Content-Type = %q", ct)
	}

	rec = doGET(t, h, "/alpha/manifest.json", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Alpha Source") {
		t.Fatalf("alpha manifest: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doGET(t, h, "/alpha/archive/2025.json", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Archived Story") {
		t.Fatalf("alpha archive: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("archive Content-Type = %q", ct)
	}
	rec = doGET(t, h, "/alpha/stories/old1.md", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != hubOldStoryMarkdown {
		t.Fatalf("archived story: status=%d body=%q", rec.Code, rec.Body.String())
	}
	if rec := doGET(t, h, "/beta/stories/b1.md", nil); rec.Code != http.StatusOK {
		t.Fatalf("beta story status = %d", rec.Code)
	}

	rec = doGET(t, h, "/", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("index status = %d", rec.Code)
	}
	var idx hubIndex
	if err := json.Unmarshal(rec.Body.Bytes(), &idx); err != nil {
		t.Fatalf("index JSON: %v\n%s", err, rec.Body.String())
	}
	if idx.Manifest != "/manifest.json" || len(idx.Sources) != 2 || idx.Sources[0].Name != "alpha" || idx.Sources[1].Name != "beta" {
		t.Errorf("unexpected index: %+v", idx)
	}

	for _, target := range []string{"/missing/manifest.json", "/alpha", "/alpha/", "/stories/a1.md"} {
		if rec := doGET(t, h, target, nil); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, rec.Code)
		}
	}
}

func TestHubMultiSourceProxyModeWithArchives(t *testing.T) {
	const passphrase = "hub proxy passphrase"
	root := writeHubFixture(t)
	srv, err := New(Config{Root: root, Mode: ModeProxy, Passphrase: passphrase, EncryptManifest: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := srv.Handler()

	decryptBody := func(target string) []byte {
		t.Helper()
		rec := doGET(t, h, target, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d body=%s", target, rec.Code, rec.Body.String())
		}
		if !envelope.IsEnvelope(rec.Body.Bytes()) {
			t.Fatalf("%s expected envelope, got %s", target, rec.Body.String())
		}
		env, err := envelope.Parse(rec.Body.Bytes())
		if err != nil {
			t.Fatalf("%s parse envelope: %v", target, err)
		}
		plain, err := envelope.Decrypt(passphrase, env)
		if err != nil {
			t.Fatalf("%s decrypt: %v", target, err)
		}
		return plain
	}

	hubManifest, err := manifest.Parse(decryptBody("/manifest.json"))
	if err != nil {
		t.Fatalf("parse hub manifest: %v", err)
	}
	if hubManifest.Source.Title != "Hub" ||
		!reflect.DeepEqual(hubManifest.Source.RecommendedSources, []string{"./alpha/manifest.json", "./beta/"}) {
		t.Errorf("hub manifest = %+v", hubManifest.Source)
	}

	alphaManifest, err := manifest.Parse(decryptBody("/alpha/manifest.json"))
	if err != nil {
		t.Fatalf("parse alpha manifest: %v", err)
	}
	if len(alphaManifest.Stories) != 1 || alphaManifest.Stories[0].Link != "./stories/a1.md.encrypted" || !alphaManifest.Stories[0].Encrypted {
		t.Errorf("alpha story = %+v", alphaManifest.Stories)
	}
	if len(alphaManifest.Archives) != 1 || alphaManifest.Archives[0].URL != "./archive/2025.json" {
		t.Errorf("alpha archives = %+v", alphaManifest.Archives)
	}

	archive, err := manifest.ParseArchive(decryptBody("/alpha/archive/2025.json"))
	if err != nil {
		t.Fatalf("parse archive: %v", err)
	}
	if len(archive.Stories) != 1 {
		t.Fatalf("archive stories = %d", len(archive.Stories))
	}
	st := archive.Stories[0]
	if st.ID != "old1" || st.Link != "../stories/old1.md.encrypted" || st.Thumbnail != "../images/photo.png.encrypted" || !st.Encrypted {
		t.Errorf("archived story = %+v", st)
	}

	if got := string(decryptBody("/alpha/stories/a1.md.encrypted")); !strings.Contains(got, "./images/photo.png.encrypted") {
		t.Errorf("alpha story content = %q", got)
	}
	if got := string(decryptBody("/alpha/stories/old1.md.encrypted")); got != hubOldStoryMarkdown {
		t.Errorf("archived story content = %q", got)
	}
	rec := doGET(t, h, "/alpha/images/photo.png.encrypted", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("image status = %d", rec.Code)
	}
	env, err := envelope.Parse(rec.Body.Bytes())
	if err != nil {
		t.Fatalf("parse image envelope: %v", err)
	}
	if env.MediaType != "image/png" {
		t.Errorf("image mediaType = %q", env.MediaType)
	}
	if plain, err := envelope.Decrypt(passphrase, env); err != nil || !bytes.Equal(plain, testPNG) {
		t.Errorf("image decrypt mismatch: err=%v", err)
	}

	for _, target := range []string{"/alpha/stories/a1.md", "/alpha/stories/old1.md", "/alpha/archive/missing.json"} {
		if rec := doGET(t, h, target, nil); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, rec.Code)
		}
	}

	// Without --encrypt-manifest, archives are served as rewritten plaintext.
	plainSrv, err := New(Config{Root: root, Mode: ModeProxy, Passphrase: passphrase})
	if err != nil {
		t.Fatal(err)
	}
	rec = doGET(t, plainSrv.Handler(), "/alpha/archive/2025.json", nil)
	if rec.Code != http.StatusOK || envelope.IsEnvelope(rec.Body.Bytes()) {
		t.Fatalf("plain archive: status=%d body=%s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{`"../stories/old1.md.encrypted"`, `"../images/photo.png.encrypted"`, `"encrypted": true`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("plain archive missing %s:\n%s", want, rec.Body.String())
		}
	}
}

func TestHubMultiSourceEncryptedModeWithArchive(t *testing.T) {
	const passphrase = "encrypted hub passphrase"
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "manifest.json"), []byte(`{
  "source": {"title": "Hub", "recommendedSources": ["./alpha/manifest.json"]},
  "stories": []
}`))
	writeFile(t, filepath.Join(root, "alpha", "manifest.json"), []byte(`{
  "source": {"title": "Alpha Source"},
  "stories": [],
  "archives": ["./archive/2025.json"]
}`))
	storyEnv, err := envelope.Encrypt(passphrase, []byte(hubOldStoryMarkdown), "")
	if err != nil {
		t.Fatal(err)
	}
	storyBytes, _ := storyEnv.Marshal()
	writeFile(t, filepath.Join(root, "alpha", "stories", "old1.md.encrypted"), storyBytes)
	imgEnv, err := envelope.Encrypt(passphrase, testPNG, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	imgBytes, _ := imgEnv.Marshal()
	writeFile(t, filepath.Join(root, "alpha", "images", "photo.png.encrypted"), imgBytes)
	archiveJSON := `[{"id":"old1","title":"Archived","link":"../stories/old1.md.encrypted","thumbnail":"../images/photo.png.encrypted","encrypted":true}]`
	archiveEnv, err := envelope.Encrypt(passphrase, []byte(archiveJSON), "")
	if err != nil {
		t.Fatal(err)
	}
	archiveBytes, _ := archiveEnv.Marshal()
	writeFile(t, filepath.Join(root, "alpha", "archive", "2025.json"), archiveBytes)

	srv, err := New(Config{Root: root, Mode: ModeEncrypted, Passphrase: passphrase})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := srv.Handler()
	rec := doGET(t, h, "/alpha/archive/2025.json", nil)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), archiveBytes) {
		t.Fatalf("archive response mismatch: status=%d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("archive Content-Type = %q", ct)
	}
	if ar := rec.Header().Get("Accept-Ranges"); ar != "none" {
		t.Errorf("archive Accept-Ranges = %q", ar)
	}
	if rec := doGET(t, h, "/manifest.json", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Hub") {
		t.Errorf("hub manifest: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doGET(t, h, "/alpha/stories/old1.md.encrypted", nil); rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), storyBytes) {
		t.Errorf("archived story response mismatch: status=%d", rec.Code)
	}

	if err := os.Remove(filepath.Join(root, "alpha", "archive", "2025.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Config{Root: root, Mode: ModeEncrypted, Passphrase: passphrase}); err == nil ||
		!strings.Contains(err.Error(), `source "alpha"`) || !strings.Contains(err.Error(), "archive") {
		t.Fatalf("expected archive reference error, got %v", err)
	}
}
