package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Auchrio/opennews-toolkit/internal/envelope"
	"github.com/Auchrio/opennews-toolkit/internal/manifest"
)

var (
	alphaPNG = append(append([]byte{}, testPNG...), 0xAA)
	betaPNG  = append(append([]byte{}, testPNG...), 0xBB)
)

const (
	alphaMarkdown = "# Alpha Story\n\n![Photo](./images/photo.png)\n\nAlpha paragraph.\n"
	alphaHTML     = `<!doctype html><html><body><img src="./images/photo.png" alt="p"><p>Alpha HTML</p></body></html>`
	betaMarkdown  = "# Beta Story\n\n![Beta](./images/beta.png)\n\nBeta paragraph.\n"
)

const multiSecretName = "onkit-secret-multi.txt"

func writeMultiFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	alpha := filepath.Join(root, "alpha")
	beta := filepath.Join(root, "beta")

	writeFile(t, filepath.Join(alpha, "manifest.json"), []byte(`{
  "source": {"title": "Alpha Source"},
  "stories": [
    {"id": "a1", "title": "Alpha Story", "link": "./stories/a1.md", "thumbnail": "./images/photo.png"},
    {"id": "a2", "title": "Alpha HTML", "link": "./stories/a2.html"}
  ]
}`))
	writeFile(t, filepath.Join(alpha, "stories", "a1.md"), []byte(alphaMarkdown))
	writeFile(t, filepath.Join(alpha, "stories", "a2.html"), []byte(alphaHTML))
	writeFile(t, filepath.Join(alpha, "images", "photo.png"), alphaPNG)

	writeFile(t, filepath.Join(beta, "manifest.json"), []byte(`{
  "source": {"title": "Beta Source"},
  "stories": [
    {"id": "b1", "title": "Beta Story", "link": "./stories/b1.md", "thumbnail": "./images/beta.png"}
  ]
}`))
	writeFile(t, filepath.Join(beta, "stories", "b1.md"), []byte(betaMarkdown))
	writeFile(t, filepath.Join(beta, "images", "beta.png"), betaPNG)

	// Ignored entries: a directory without a manifest, a hidden directory with
	// a manifest, and a loose file.
	writeFile(t, filepath.Join(root, "notes", "readme.txt"), []byte("notes"))
	writeFile(t, filepath.Join(root, ".hidden", "manifest.json"), []byte("{}"))
	writeFile(t, filepath.Join(root, "loose.txt"), []byte("loose"))
	// Sibling secret outside the root for traversal checks.
	writeFile(t, filepath.Join(filepath.Dir(root), multiSecretName), []byte("TOP SECRET"))
	return root
}

func writeMultiEncryptedFixture(t *testing.T, passA, passB string) (root string, alphaStory, betaManifest, betaStory []byte) {
	t.Helper()
	root = t.TempDir()
	alpha := filepath.Join(root, "alpha")
	beta := filepath.Join(root, "beta")

	envA, err := envelope.Encrypt(passA, []byte("# Alpha Encrypted\n\nEncrypted alpha content.\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	alphaStory, _ = envA.Marshal()
	writeFile(t, filepath.Join(alpha, "stories", "a1.md.encrypted"), alphaStory)
	alphaManifest := &manifest.Manifest{
		Source:  manifest.Source{Title: "Alpha Source"},
		Stories: []manifest.Story{{ID: "a1", Title: "Alpha Encrypted", Link: "./stories/a1.md.encrypted", Encrypted: true}},
	}
	alphaManifestBytes, err := alphaManifest.MarshalIndent()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(alpha, "manifest.json"), alphaManifestBytes)

	envB, err := envelope.Encrypt(passB, []byte("# Beta Encrypted\n\nEncrypted beta content.\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	betaStory, _ = envB.Marshal()
	writeFile(t, filepath.Join(beta, "stories", "b1.md.encrypted"), betaStory)
	betaManifestPlain := &manifest.Manifest{
		Source:  manifest.Source{Title: "Beta Source"},
		Stories: []manifest.Story{{ID: "b1", Title: "Beta Encrypted", Link: "./stories/b1.md.encrypted", Encrypted: true}},
	}
	plainBytes, err := betaManifestPlain.MarshalIndent()
	if err != nil {
		t.Fatal(err)
	}
	envM, err := envelope.Encrypt(passB, plainBytes, "")
	if err != nil {
		t.Fatal(err)
	}
	betaManifest, _ = envM.Marshal()
	writeFile(t, filepath.Join(beta, "manifest.json"), betaManifest)

	writeFile(t, filepath.Join(filepath.Dir(root), multiSecretName), []byte("TOP SECRET"))
	return root, alphaStory, betaManifest, betaStory
}

type parsedIndex struct {
	Sources []struct {
		Name              string `json:"name"`
		Manifest          string `json:"manifest"`
		ManifestEncrypted bool   `json:"manifestEncrypted"`
	} `json:"sources"`
}

func TestDiscoverSources(t *testing.T) {
	root := writeMultiFixture(t)
	names, multi, err := DiscoverSources(root)
	if err != nil {
		t.Fatalf("DiscoverSources: %v", err)
	}
	if !multi || len(names) != 2 || names[0] != "alpha" || names[1] != "beta" {
		t.Fatalf("names=%v multi=%v", names, multi)
	}

	// A root with its own manifest.json is single-source even if subdirectories
	// also contain manifests.
	single := writePlainFixture(t)
	writeFile(t, filepath.Join(single, "nested", "manifest.json"), []byte(`{"source":{"title":"N"}}`))
	names, multi, err = DiscoverSources(single)
	if err != nil || multi || len(names) != 0 {
		t.Fatalf("single root: names=%v multi=%v err=%v", names, multi, err)
	}

	// Empty directory and nonexistent path fail clearly.
	if _, _, err := DiscoverSources(t.TempDir()); err == nil || !strings.Contains(err.Error(), "no manifest.json") {
		t.Fatalf("expected no-manifest error, got %v", err)
	}
	if _, _, err := DiscoverSources(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected error for nonexistent root")
	}
	// A file path is not a directory.
	fileRoot := filepath.Join(t.TempDir(), "file.txt")
	writeFile(t, fileRoot, []byte("x"))
	if _, _, err := DiscoverSources(fileRoot); err == nil {
		t.Fatal("expected error for non-directory root")
	}
}

func TestMultiSourcePlainMode(t *testing.T) {
	root := writeMultiFixture(t)
	srv, err := New(Config{Root: root, Mode: ModePlain})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := srv.Handler()

	rec := doGET(t, h, "/alpha/manifest.json", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Alpha Source") {
		t.Fatalf("alpha manifest: status=%d body=%s", rec.Code, rec.Body.String())
	}
	checkCORS(t, rec)
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("manifest Content-Type = %q", ct)
	}

	rec = doGET(t, h, "/alpha/stories/a1.md", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != alphaMarkdown {
		t.Fatalf("alpha story: status=%d body=%q", rec.Code, rec.Body.String())
	}
	checkCORS(t, rec)

	rec = doGET(t, h, "/beta/stories/b1.md", map[string]string{"Range": "bytes=0-4"})
	if rec.Code != http.StatusPartialContent || rec.Body.String() != betaMarkdown[:5] {
		t.Fatalf("beta range: status=%d body=%q", rec.Code, rec.Body.String())
	}

	// Root index lists the hosted sources.
	rec = doGET(t, h, "/", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("index status = %d", rec.Code)
	}
	checkCORS(t, rec)
	var idx parsedIndex
	if err := json.Unmarshal(rec.Body.Bytes(), &idx); err != nil {
		t.Fatalf("index JSON: %v\n%s", err, rec.Body.String())
	}
	if len(idx.Sources) != 2 ||
		idx.Sources[0].Name != "alpha" || idx.Sources[1].Name != "beta" ||
		idx.Sources[0].Manifest != "/alpha/manifest.json" || idx.Sources[1].Manifest != "/beta/manifest.json" ||
		idx.Sources[0].ManifestEncrypted || idx.Sources[1].ManifestEncrypted {
		t.Errorf("unexpected index: %+v", idx.Sources)
	}
	// HEAD on the index returns headers without a body.
	req := httptest.NewRequest(http.MethodHead, "/", nil)
	headRec := httptest.NewRecorder()
	h.ServeHTTP(headRec, req)
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 {
		t.Errorf("HEAD index status=%d bodylen=%d", headRec.Code, headRec.Body.Len())
	}
	// OPTIONS is handled for sub-source paths too.
	optReq := httptest.NewRequest(http.MethodOptions, "/beta/manifest.json", nil)
	optRec := httptest.NewRecorder()
	h.ServeHTTP(optRec, optReq)
	if optRec.Code != http.StatusNoContent {
		t.Errorf("OPTIONS status = %d", optRec.Code)
	}
	checkCORS(t, optRec)

	// Unknown sources and missing sub-paths are 404.
	for _, target := range []string{
		"/missing/manifest.json",
		"/alpha",
		"/alpha/",
		"/stories/a1.md",
		"/notes/readme.txt",
		"/loose.txt",
	} {
		if rec := doGET(t, h, target, nil); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, rec.Code)
		}
	}

	// Traversal cannot reach files outside the root.
	for _, target := range []string{
		"/../" + multiSecretName,
		"/alpha/../../" + multiSecretName,
		"/alpha/%2e%2e/%2e%2e/" + multiSecretName,
		"/..%5c" + multiSecretName,
	} {
		rec := doGET(t, h, target, nil)
		if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "TOP SECRET") {
			t.Errorf("served traversal target %q: status=%d", target, rec.Code)
		}
	}
}

func TestMultiSourceEncryptedMode(t *testing.T) {
	const passA = "alpha passphrase"
	const passB = "beta passphrase"
	root, alphaStory, betaManifest, betaStory := writeMultiEncryptedFixture(t, passA, passB)

	srv, err := New(Config{Root: root, Mode: ModeEncrypted})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := srv.Handler()

	rec := doGET(t, h, "/alpha/stories/a1.md.encrypted", nil)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), alphaStory) {
		t.Fatalf("alpha story response mismatch: status=%d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	rec = doGET(t, h, "/beta/stories/b1.md.encrypted", nil)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), betaStory) {
		t.Fatalf("beta story response mismatch: status=%d", rec.Code)
	}
	env, err := envelope.Parse(rec.Body.Bytes())
	if err != nil {
		t.Fatalf("parse beta envelope: %v", err)
	}
	plain, err := envelope.Decrypt(passB, env)
	if err != nil || !strings.Contains(string(plain), "Encrypted beta content") {
		t.Errorf("decrypt beta story: plain=%q err=%v", plain, err)
	}

	rec = doGET(t, h, "/beta/manifest.json", nil)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), betaManifest) {
		t.Fatalf("beta manifest response mismatch: status=%d", rec.Code)
	}

	rec = doGET(t, h, "/", nil)
	var idx parsedIndex
	if err := json.Unmarshal(rec.Body.Bytes(), &idx); err != nil {
		t.Fatalf("index JSON: %v", err)
	}
	if len(idx.Sources) != 2 || idx.Sources[0].ManifestEncrypted || !idx.Sources[1].ManifestEncrypted {
		t.Errorf("unexpected index encryption flags: %+v", idx.Sources)
	}

	// Plaintext and unknown paths are 404.
	for _, target := range []string{"/alpha/stories/a1.md", "/beta/manifest.json.encrypted", "/missing/manifest.json"} {
		if rec := doGET(t, h, target, nil); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, rec.Code)
		}
	}

	// Per-source passphrases allow --verify-key across different keys.
	if _, err := New(Config{
		Root: root, Mode: ModeEncrypted, VerifyKey: true,
		Passphrases: map[string]string{"alpha": passA, "beta": passB},
	}); err != nil {
		t.Fatalf("verify-key with per-source passphrases: %v", err)
	}
	if _, err := New(Config{
		Root: root, Mode: ModeEncrypted, VerifyKey: true,
		Passphrase: passA, Passphrases: map[string]string{"beta": "wrong"},
	}); err == nil || !strings.Contains(err.Error(), `source "beta"`) {
		t.Fatalf("expected beta verify failure, got %v", err)
	}
	if _, err := New(Config{
		Root: root, Mode: ModeEncrypted, VerifyKey: true,
		Passphrases: map[string]string{"alpha": passA},
	}); err == nil || !strings.Contains(err.Error(), `source "beta"`) || !strings.Contains(err.Error(), "passphrase") {
		t.Fatalf("expected missing passphrase for beta, got %v", err)
	}

	// A missing referenced file in one sub-source is reported with its name.
	if err := os.Remove(filepath.Join(root, "alpha", "stories", "a1.md.encrypted")); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Config{Root: root, Mode: ModeEncrypted}); err == nil || !strings.Contains(err.Error(), `source "alpha"`) {
		t.Fatalf("expected alpha reference error, got %v", err)
	}
}

func TestMultiSourceProxyMode(t *testing.T) {
	const shared = "shared multi passphrase"
	root := writeMultiFixture(t)
	srv, err := New(Config{Root: root, Mode: ModeProxy, Passphrase: shared, EncryptManifest: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := srv.Handler()

	// Index reports two sources with encrypted manifests.
	rec := doGET(t, h, "/", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("index status = %d", rec.Code)
	}
	var idx parsedIndex
	if err := json.Unmarshal(rec.Body.Bytes(), &idx); err != nil {
		t.Fatalf("index JSON: %v", err)
	}
	if len(idx.Sources) != 2 || !idx.Sources[0].ManifestEncrypted || !idx.Sources[1].ManifestEncrypted {
		t.Errorf("unexpected proxy index: %+v", idx.Sources)
	}

	// Encrypted manifests decrypt to rewritten references.
	for _, tc := range []struct {
		path      string
		wantLink  string
		wantThumb string
	}{
		{"/alpha/manifest.json", "./stories/a1.md.encrypted", "./images/photo.png.encrypted"},
		{"/beta/manifest.json", "./stories/b1.md.encrypted", "./images/beta.png.encrypted"},
	} {
		rec := doGET(t, h, tc.path, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", tc.path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
			t.Errorf("%s Content-Type = %q", tc.path, ct)
		}
		if !envelope.IsEnvelope(rec.Body.Bytes()) {
			t.Fatalf("%s expected envelope, got %s", tc.path, rec.Body.String())
		}
		env, err := envelope.Parse(rec.Body.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		plain, err := envelope.Decrypt(shared, env)
		if err != nil {
			t.Fatalf("%s decrypt: %v", tc.path, err)
		}
		m, err := manifest.Parse(plain)
		if err != nil {
			t.Fatalf("%s parse manifest: %v", tc.path, err)
		}
		if len(m.Stories) == 0 || m.Stories[0].Link != tc.wantLink || m.Stories[0].Thumbnail != tc.wantThumb || !m.Stories[0].Encrypted {
			t.Errorf("%s story = %+v", tc.path, m.Stories[0])
		}
	}

	// Encrypted story content has image references rewritten.
	rec = doGET(t, h, "/alpha/stories/a1.md.encrypted", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("alpha story status = %d", rec.Code)
	}
	env, err := envelope.Parse(rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	plain, err := envelope.Decrypt(shared, env)
	if err != nil {
		t.Fatal(err)
	}
	wantAlpha := strings.ReplaceAll(alphaMarkdown, "(./images/photo.png)", "(./images/photo.png.encrypted)")
	if string(plain) != wantAlpha {
		t.Errorf("alpha story plaintext:\n got: %q\nwant: %q", plain, wantAlpha)
	}

	rec = doGET(t, h, "/alpha/stories/a2.html.encrypted", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("alpha html status = %d", rec.Code)
	}
	env, err = envelope.Parse(rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	plain, err = envelope.Decrypt(shared, env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(plain), `src="./images/photo.png.encrypted"`) {
		t.Errorf("alpha html plaintext: %s", plain)
	}

	// Images stay isolated per sub-source.
	for _, tc := range []struct {
		path string
		want []byte
	}{
		{"/alpha/images/photo.png.encrypted", alphaPNG},
		{"/beta/images/beta.png.encrypted", betaPNG},
	} {
		rec := doGET(t, h, tc.path, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", tc.path, rec.Code)
		}
		env, err := envelope.Parse(rec.Body.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		if env.MediaType != "image/png" {
			t.Errorf("%s mediaType = %q", tc.path, env.MediaType)
		}
		plain, err := envelope.Decrypt(shared, env)
		if err != nil || !bytes.Equal(plain, tc.want) {
			t.Errorf("%s decrypt mismatch: err=%v len=%d", tc.path, err, len(plain))
		}
	}

	// Plaintext and unknown paths are 404.
	for _, target := range []string{
		"/alpha/stories/a1.md",
		"/beta/images/beta.png",
		"/stories/a1.md.encrypted",
		"/gamma/manifest.json",
		"/gamma/stories/x.md.encrypted",
	} {
		if rec := doGET(t, h, target, nil); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, rec.Code)
		}
	}
	// Traversal is rejected.
	for _, target := range []string{
		"/../" + multiSecretName,
		"/alpha/../../" + multiSecretName + ".encrypted",
	} {
		rec := doGET(t, h, target, nil)
		if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "TOP SECRET") {
			t.Errorf("served traversal target %q: status=%d", target, rec.Code)
		}
	}

	// Without --encrypt-manifest the rewritten manifest is plaintext JSON.
	plainSrv, err := New(Config{Root: root, Mode: ModeProxy, Passphrase: shared})
	if err != nil {
		t.Fatal(err)
	}
	rec = doGET(t, plainSrv.Handler(), "/alpha/manifest.json", nil)
	if rec.Code != http.StatusOK || envelope.IsEnvelope(rec.Body.Bytes()) {
		t.Fatalf("plain rewritten manifest: status=%d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"./stories/a1.md.encrypted"`) {
		t.Errorf("plain rewritten manifest missing encrypted link:\n%s", rec.Body.String())
	}

	// Per-source passphrase override: beta uses a different key.
	const betaOnly = "beta-only passphrase"
	overrideSrv, err := New(Config{
		Root: root, Mode: ModeProxy, Passphrase: shared, EncryptManifest: true,
		Passphrases: map[string]string{"beta": betaOnly},
	})
	if err != nil {
		t.Fatalf("New with per-source passphrase: %v", err)
	}
	oh := overrideSrv.Handler()

	rec = doGET(t, oh, "/alpha/stories/a1.md.encrypted", nil)
	env, err = envelope.Parse(rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := envelope.Decrypt(shared, env); err != nil {
		t.Errorf("alpha story should use the shared passphrase: %v", err)
	}
	rec = doGET(t, oh, "/beta/stories/b1.md.encrypted", nil)
	env, err = envelope.Parse(rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := envelope.Decrypt(shared, env); err == nil {
		t.Error("beta story should not decrypt with the shared passphrase")
	}
	if _, err := envelope.Decrypt(betaOnly, env); err != nil {
		t.Errorf("beta story should decrypt with the beta passphrase: %v", err)
	}
	rec = doGET(t, oh, "/beta/manifest.json", nil)
	env, err = envelope.Parse(rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := envelope.Decrypt(betaOnly, env); err != nil {
		t.Errorf("beta manifest should decrypt with the beta passphrase: %v", err)
	}

	// A source without a passphrase fails startup clearly.
	if _, err := New(Config{
		Root: root, Mode: ModeProxy,
		Passphrases: map[string]string{"alpha": "alpha-only"},
	}); err == nil || !strings.Contains(err.Error(), `source "beta"`) {
		t.Fatalf("expected beta passphrase error, got %v", err)
	}
}
