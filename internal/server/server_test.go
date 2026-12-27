package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Auchrio/opennews-toolkit/internal/envelope"
	"github.com/Auchrio/opennews-toolkit/internal/manifest"
)

const (
	s1Markdown = "# Story One\n\n![Photo](./images/photo.png)\n\nA paragraph that is long enough for serving tests.\n"
	s2HTML     = `<!doctype html><html><body><img src="./images/photo.png" alt="p"><p>Hello</p></body></html>`
)

var testPNG = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3, 4, 5}

func writeFile(t *testing.T, p string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func plainManifestJSON() string {
	return `{
  "source": {"title": "Hosted Source", "logo": "./logo.png"},
  "stories": [
    {"id": "s1", "title": "Story One", "link": "./stories/s1.md", "thumbnail": "./images/photo.png", "publishedAt": "2026-01-02T00:00:00Z"},
    {"id": "s2", "title": "Story Two", "link": "./stories/s2.html"}
  ]
}`
}

func writePlainFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "manifest.json"), []byte(plainManifestJSON()))
	writeFile(t, filepath.Join(root, "logo.png"), testPNG)
	writeFile(t, filepath.Join(root, "stories", "s1.md"), []byte(s1Markdown))
	writeFile(t, filepath.Join(root, "stories", "s2.html"), []byte(s2HTML))
	writeFile(t, filepath.Join(root, "images", "photo.png"), testPNG)
	// A sibling secret outside the root to verify traversal cannot reach it.
	writeFile(t, filepath.Join(filepath.Dir(root), "secret.txt"), []byte("TOP SECRET"))
	return root
}

func doGET(t *testing.T, h http.Handler, target string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func checkCORS(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	h := rec.Header()
	if got := h.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin = %q", got)
	}
	if got := h.Get("Access-Control-Allow-Methods"); !strings.Contains(got, "GET") || !strings.Contains(got, "HEAD") || !strings.Contains(got, "OPTIONS") {
		t.Errorf("Access-Control-Allow-Methods = %q", got)
	}
	if got := h.Get("Access-Control-Allow-Headers"); !strings.Contains(got, "Range") {
		t.Errorf("Access-Control-Allow-Headers = %q", got)
	}
	expose := h.Get("Access-Control-Expose-Headers")
	for _, want := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
		if !strings.Contains(expose, want) {
			t.Errorf("Access-Control-Expose-Headers %q missing %q", expose, want)
		}
	}
	if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
}

func TestPlainModeServeRangeAndCORS(t *testing.T) {
	root := writePlainFixture(t)
	srv, err := New(Config{Root: root, Mode: ModePlain})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := srv.Handler()

	rec := doGET(t, h, "/stories/s1.md", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if rec.Body.String() != s1Markdown {
		t.Errorf("body mismatch: %q", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/markdown") {
		t.Errorf("Content-Type = %q", ct)
	}
	checkCORS(t, rec)

	// Range request returns 206 with the requested bytes.
	rec = doGET(t, h, "/stories/s1.md", map[string]string{"Range": "bytes=0-9"})
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d", rec.Code)
	}
	if rec.Body.String() != s1Markdown[:10] {
		t.Errorf("range body = %q", rec.Body.String())
	}
	if cr := rec.Header().Get("Content-Range"); !strings.HasPrefix(cr, "bytes 0-9/") {
		t.Errorf("Content-Range = %q", cr)
	}
	if ar := rec.Header().Get("Accept-Ranges"); ar != "bytes" {
		t.Errorf("Accept-Ranges = %q", ar)
	}
	checkCORS(t, rec)

	// Manifest is served with a JSON content type.
	rec = doGET(t, h, "/manifest.json", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("manifest Content-Type = %q", ct)
	}

	// OPTIONS returns 204 with CORS headers.
	req := httptest.NewRequest(http.MethodOptions, "/stories/s1.md", nil)
	optRec := httptest.NewRecorder()
	h.ServeHTTP(optRec, req)
	if optRec.Code != http.StatusNoContent {
		t.Errorf("OPTIONS status = %d", optRec.Code)
	}
	checkCORS(t, optRec)

	// HEAD returns headers without a body.
	req = httptest.NewRequest(http.MethodHead, "/stories/s1.md", nil)
	headRec := httptest.NewRecorder()
	h.ServeHTTP(headRec, req)
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 {
		t.Errorf("HEAD status=%d bodylen=%d", headRec.Code, headRec.Body.Len())
	}

	// POST is rejected.
	req = httptest.NewRequest(http.MethodPost, "/stories/s1.md", nil)
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, req)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d", postRec.Code)
	}

	// Missing file and directories are 404.
	if rec := doGET(t, h, "/stories/missing.md", nil); rec.Code != http.StatusNotFound {
		t.Errorf("missing status = %d", rec.Code)
	}
	if rec := doGET(t, h, "/stories/", nil); rec.Code != http.StatusNotFound {
		t.Errorf("dir status = %d", rec.Code)
	}
	if rec := doGET(t, h, "/", nil); rec.Code != http.StatusNotFound {
		t.Errorf("root status = %d", rec.Code)
	}
}

func TestPathTraversalRejected(t *testing.T) {
	root := writePlainFixture(t)
	plain, err := New(Config{Root: root, Mode: ModePlain})
	if err != nil {
		t.Fatal(err)
	}
	enc, err := New(Config{Root: root, Mode: ModeEncrypted, Passphrase: ""})
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := New(Config{Root: root, Mode: ModeProxy, Passphrase: "passphrase"})
	if err != nil {
		t.Fatal(err)
	}
	targets := []string{
		"/../secret.txt",
		"/stories/../../secret.txt",
		"/stories/%2e%2e/%2e%2e/secret.txt",
		"/..%5csecret.txt",
		"/../secret.txt.encrypted",
		"/stories/../../secret.txt.encrypted",
	}
	for _, target := range targets {
		for name, h := range map[string]http.Handler{"plain": plain, "encrypted": enc, "proxy": proxy} {
			rec := doGET(t, h, target, nil)
			if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "TOP SECRET") {
				t.Errorf("%s served traversal target %q: status=%d body=%q", name, target, rec.Code, rec.Body.String())
			}
		}
	}
}

func TestEncryptedMode(t *testing.T) {
	const passphrase = "encrypted store passphrase"
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "images", "photo.png"), testPNG)
	storyEnv, err := envelope.Encrypt(passphrase, []byte(s1Markdown), "")
	if err != nil {
		t.Fatal(err)
	}
	storyBytes, _ := storyEnv.Marshal()
	writeFile(t, filepath.Join(root, "stories", "s1.md.encrypted"), storyBytes)
	imgEnv, err := envelope.Encrypt(passphrase, testPNG, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	imgBytes, _ := imgEnv.Marshal()
	writeFile(t, filepath.Join(root, "images", "photo.png.encrypted"), imgBytes)
	m := &manifest.Manifest{
		Source: manifest.Source{Title: "Encrypted Store"},
		Stories: []manifest.Story{{
			ID: "s1", Title: "Story One", Link: "./stories/s1.md.encrypted",
			Thumbnail: "./images/photo.png.encrypted", Encrypted: true,
		}},
	}
	manifestBytes, err := m.MarshalIndent()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "manifest.json"), manifestBytes)

	srv, err := New(Config{Root: root, Mode: ModeEncrypted})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := srv.Handler()

	rec := doGET(t, h, "/stories/s1.md.encrypted", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	if !bytes.Equal(rec.Body.Bytes(), storyBytes) {
		t.Errorf("served envelope differs from file")
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q", cc)
	}
	if ar := rec.Header().Get("Accept-Ranges"); ar != "none" {
		t.Errorf("Accept-Ranges = %q", ar)
	}
	checkCORS(t, rec)

	// Range requests still return the full envelope.
	recRange := doGET(t, h, "/stories/s1.md.encrypted", map[string]string{"Range": "bytes=0-9"})
	if recRange.Code != http.StatusOK || !bytes.Equal(recRange.Body.Bytes(), storyBytes) {
		t.Errorf("range on envelope: status=%d len=%d", recRange.Code, recRange.Body.Len())
	}

	// HEAD returns content length without a body.
	req := httptest.NewRequest(http.MethodHead, "/stories/s1.md.encrypted", nil)
	headRec := httptest.NewRecorder()
	h.ServeHTTP(headRec, req)
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 {
		t.Errorf("HEAD status=%d bodylen=%d", headRec.Code, headRec.Body.Len())
	}
	if cl := headRec.Header().Get("Content-Length"); cl == "" || cl == "0" {
		t.Errorf("HEAD Content-Length = %q", cl)
	}

	// Encrypted image served as JSON.
	rec = doGET(t, h, "/images/photo.png.encrypted", nil)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), imgBytes) {
		t.Errorf("encrypted image response mismatch: status=%d", rec.Code)
	}

	// Missing files are 404.
	if rec := doGET(t, h, "/stories/missing.md.encrypted", nil); rec.Code != http.StatusNotFound {
		t.Errorf("missing status = %d", rec.Code)
	}
	if rec := doGET(t, h, "/stories/s1.md", nil); rec.Code != http.StatusNotFound {
		t.Errorf("plaintext path status = %d", rec.Code)
	}
}

func TestEncryptedModeWithEncryptedManifestAndKeyVerification(t *testing.T) {
	const passphrase = "manifest passphrase"
	root := t.TempDir()
	storyEnv, err := envelope.Encrypt(passphrase, []byte(s1Markdown), "")
	if err != nil {
		t.Fatal(err)
	}
	storyBytes, _ := storyEnv.Marshal()
	writeFile(t, filepath.Join(root, "stories", "s1.md.encrypted"), storyBytes)
	m := &manifest.Manifest{
		Source: manifest.Source{Title: "Encrypted Manifest"},
		Stories: []manifest.Story{{
			ID: "s1", Title: "Story One", Link: "./stories/s1.md.encrypted", Encrypted: true,
		}},
	}
	plainManifest, _ := m.MarshalIndent()
	manifestEnv, err := envelope.Encrypt(passphrase, plainManifest, "")
	if err != nil {
		t.Fatal(err)
	}
	manifestEnvBytes, _ := manifestEnv.Marshal()
	writeFile(t, filepath.Join(root, "manifest.json"), manifestEnvBytes)

	// Without a passphrase, startup succeeds (key is optional unless --verify-key).
	srv, err := New(Config{Root: root, Mode: ModeEncrypted})
	if err != nil {
		t.Fatalf("New without key: %v", err)
	}
	rec := doGET(t, srv.Handler(), "/manifest.json", nil)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), manifestEnvBytes) {
		t.Errorf("manifest response mismatch: status=%d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("manifest Content-Type = %q", ct)
	}

	// With the correct passphrase, the encrypted manifest is verifiable.
	if _, err := New(Config{Root: root, Mode: ModeEncrypted, Passphrase: passphrase}); err != nil {
		t.Fatalf("New with correct key: %v", err)
	}
	// With a wrong passphrase, startup verification fails.
	if _, err := New(Config{Root: root, Mode: ModeEncrypted, Passphrase: "wrong"}); err == nil {
		t.Fatal("expected error for wrong passphrase")
	}
	// --verify-key requires a passphrase.
	if _, err := New(Config{Root: root, Mode: ModeEncrypted, VerifyKey: true}); err == nil {
		t.Fatal("expected error: verify-key requires passphrase")
	}
	if _, err := New(Config{Root: root, Mode: ModeEncrypted, VerifyKey: true, Passphrase: passphrase}); err != nil {
		t.Fatalf("verify-key with correct passphrase: %v", err)
	}
	if _, err := New(Config{Root: root, Mode: ModeEncrypted, VerifyKey: true, Passphrase: "wrong"}); err == nil {
		t.Fatal("expected error: verify-key with wrong passphrase")
	}
}

func TestEncryptedModeStartupValidation(t *testing.T) {
	// Missing manifest.
	empty := t.TempDir()
	if _, err := New(Config{Root: empty, Mode: ModeEncrypted}); err == nil {
		t.Fatal("expected error for missing manifest")
	}
	// Missing referenced story file.
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "manifest.json"), []byte(`{"source":{"title":"X"},"stories":[{"id":"a","title":"A","link":"./stories/a.md"}]}`))
	if _, err := New(Config{Root: root, Mode: ModeEncrypted}); err == nil {
		t.Fatal("expected error for missing referenced file")
	}
	// Invalid manifest JSON.
	bad := t.TempDir()
	writeFile(t, filepath.Join(bad, "manifest.json"), []byte("{bad"))
	if _, err := New(Config{Root: bad, Mode: ModeEncrypted}); err == nil {
		t.Fatal("expected error for invalid manifest")
	}
	// Non-existent root.
	if _, err := New(Config{Root: filepath.Join(t.TempDir(), "nope"), Mode: ModePlain}); err == nil {
		t.Fatal("expected error for missing root")
	}
	// Unknown mode.
	if _, err := New(Config{Root: root, Mode: Mode("bogus")}); err == nil {
		t.Fatal("expected error for unknown mode")
	}
}

func TestProxyModePlaintextPathsReturn404AndEncryptedPathsWork(t *testing.T) {
	const passphrase = "super secret proxy passphrase"
	root := writePlainFixture(t)
	srv, err := New(Config{Root: root, Mode: ModeProxy, Passphrase: passphrase, EncryptManifest: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := srv.Handler()

	// Plaintext paths are rejected by default.
	for _, target := range []string{"/stories/s1.md", "/stories/s2.html", "/images/photo.png", "/logo.png", "/manifest"} {
		rec := doGET(t, h, target, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("plaintext path %s returned %d", target, rec.Code)
		}
	}

	// Encrypted markdown story: envelope decrypts to rewritten markdown.
	rec := doGET(t, h, "/stories/s1.md.encrypted", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("story status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("story Content-Type = %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("story Cache-Control = %q", cc)
	}
	checkCORS(t, rec)
	env, err := envelope.Parse(rec.Body.Bytes())
	if err != nil {
		t.Fatalf("parse story envelope: %v", err)
	}
	if env.Format != envelope.EnvelopeFormat || env.Iterations != envelope.EnvelopeIterations || env.Salt == "" || env.IV == "" {
		t.Errorf("unexpected story envelope: %+v", env)
	}
	if env.MediaType != "" {
		t.Errorf("story envelope mediaType = %q", env.MediaType)
	}
	plain, err := envelope.Decrypt(passphrase, env)
	if err != nil {
		t.Fatalf("decrypt story: %v", err)
	}
	wantStory := strings.ReplaceAll(s1Markdown, "(./images/photo.png)", "(./images/photo.png.encrypted)")
	if string(plain) != wantStory {
		t.Errorf("decrypted story:\n got: %q\nwant: %q", plain, wantStory)
	}

	// Encrypted HTML story rewrites img src.
	rec = doGET(t, h, "/stories/s2.html.encrypted", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("html status = %d", rec.Code)
	}
	env, err = envelope.Parse(rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	plain, err = envelope.Decrypt(passphrase, env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(plain), `src="./images/photo.png.encrypted"`) {
		t.Errorf("html image ref not rewritten: %s", plain)
	}

	// Encrypted image: envelope has mediaType and decrypts to original bytes.
	rec = doGET(t, h, "/images/photo.png.encrypted", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("image status = %d", rec.Code)
	}
	env, err = envelope.Parse(rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if env.MediaType != "image/png" {
		t.Errorf("image mediaType = %q", env.MediaType)
	}
	plain, err = envelope.Decrypt(passphrase, env)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain, testPNG) {
		t.Errorf("decrypted image differs")
	}

	// Missing underlying file → 404.
	if rec := doGET(t, h, "/images/nope.jpg.encrypted", nil); rec.Code != http.StatusNotFound {
		t.Errorf("missing underlying file status = %d", rec.Code)
	}

	// Encrypted manifest: envelope whose decrypted manifest has .encrypted refs.
	rec = doGET(t, h, "/manifest.json", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("manifest Content-Type = %q", ct)
	}
	if !envelope.IsEnvelope(rec.Body.Bytes()) {
		t.Fatalf("expected encrypted manifest envelope, got: %s", rec.Body.String())
	}
	env, err = envelope.Parse(rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if env.MediaType != "" {
		t.Errorf("manifest envelope mediaType = %q", env.MediaType)
	}
	plainManifest, err := envelope.Decrypt(passphrase, env)
	if err != nil {
		t.Fatalf("decrypt manifest: %v", err)
	}
	pm, err := manifest.Parse(plainManifest)
	if err != nil {
		t.Fatalf("parse decrypted manifest: %v", err)
	}
	if len(pm.Stories) != 2 {
		t.Fatalf("manifest stories = %d", len(pm.Stories))
	}
	if pm.Stories[0].Link != "./stories/s1.md.encrypted" || !pm.Stories[0].Encrypted {
		t.Errorf("manifest story 0 = %+v", pm.Stories[0])
	}
	if pm.Stories[0].Thumbnail != "./images/photo.png.encrypted" {
		t.Errorf("manifest thumbnail = %q", pm.Stories[0].Thumbnail)
	}
	if pm.Stories[1].Link != "./stories/s2.html.encrypted" || !pm.Stories[1].Encrypted {
		t.Errorf("manifest story 1 = %+v", pm.Stories[1])
	}
	if pm.Source.Logo != "./logo.png.encrypted" {
		t.Errorf("manifest logo = %q", pm.Source.Logo)
	}
	// The encrypted logo path works in proxy mode.
	if rec := doGET(t, h, "/logo.png.encrypted", nil); rec.Code != http.StatusOK {
		t.Errorf("encrypted logo status = %d", rec.Code)
	}

	// ETag handling: same ETag allows 304.
	etag := rec.Header().Get("ETag")
	rec = doGET(t, h, "/manifest.json", nil)
	etag = rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("manifest response missing ETag")
	}
	rec304 := doGET(t, h, "/manifest.json", map[string]string{"If-None-Match": etag})
	if rec304.Code != http.StatusNotModified || rec304.Body.Len() != 0 {
		t.Errorf("conditional manifest status=%d bodylen=%d", rec304.Code, rec304.Body.Len())
	}
}

func TestProxyModeUnencryptedManifestAndAllowPlaintext(t *testing.T) {
	const passphrase = "plain manifest proxy passphrase"
	root := writePlainFixture(t)

	srv, err := New(Config{Root: root, Mode: ModeProxy, Passphrase: passphrase})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := srv.Handler()
	rec := doGET(t, h, "/manifest.json", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest status = %d", rec.Code)
	}
	if envelope.IsEnvelope(rec.Body.Bytes()) {
		t.Fatal("manifest should not be encrypted when --encrypt-manifest is off")
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("manifest Content-Type = %q", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`"./stories/s1.md.encrypted"`,
		`"./images/photo.png.encrypted"`,
		`"./stories/s2.html.encrypted"`,
		`"./logo.png.encrypted"`,
		`"encrypted": true`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("rewritten manifest missing %s:\n%s", want, body)
		}
	}
	if strings.Contains(body, passphrase) {
		t.Fatal("manifest response leaked the passphrase")
	}

	// --allow-plaintext serves plaintext paths for debugging.
	debugSrv, err := New(Config{Root: root, Mode: ModeProxy, Passphrase: passphrase, AllowPlaintext: true})
	if err != nil {
		t.Fatal(err)
	}
	rec = doGET(t, debugSrv.Handler(), "/stories/s1.md", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != s1Markdown {
		t.Errorf("allow-plaintext request: status=%d body=%q", rec.Code, rec.Body.String())
	}
}

func TestProxyModeRequiresPassphraseAndPlaintextManifest(t *testing.T) {
	root := writePlainFixture(t)
	if _, err := New(Config{Root: root, Mode: ModeProxy}); err == nil {
		t.Fatal("expected passphrase error")
	}
	// Encrypted manifest on disk is rejected in proxy mode.
	env, err := envelope.Encrypt("key", []byte(plainManifestJSON()), "")
	if err != nil {
		t.Fatal(err)
	}
	envBytes, _ := env.Marshal()
	writeFile(t, filepath.Join(root, "manifest.json"), envBytes)
	if _, err := New(Config{Root: root, Mode: ModeProxy, Passphrase: "key"}); err == nil {
		t.Fatal("expected error for encrypted manifest in proxy mode")
	}
}

func TestProxyModeCacheBehavior(t *testing.T) {
	const passphrase = "cache passphrase"
	root := writePlainFixture(t)

	cachedSrv, err := New(Config{Root: root, Mode: ModeProxy, Passphrase: passphrase})
	if err != nil {
		t.Fatal(err)
	}
	h := cachedSrv.Handler()
	first := doGET(t, h, "/stories/s1.md.encrypted", nil)
	second := doGET(t, h, "/stories/s1.md.encrypted", nil)
	if first.Code != http.StatusOK || second.Code != http.StatusOK {
		t.Fatalf("statuses = %d, %d", first.Code, second.Code)
	}
	if !bytes.Equal(first.Body.Bytes(), second.Body.Bytes()) {
		t.Error("cached envelopes should be byte-identical")
	}
	if first.Header().Get("ETag") == "" || first.Header().Get("ETag") != second.Header().Get("ETag") {
		t.Error("cached responses should share an ETag")
	}

	noCacheSrv, err := New(Config{Root: root, Mode: ModeProxy, Passphrase: passphrase, NoCache: true})
	if err != nil {
		t.Fatal(err)
	}
	h2 := noCacheSrv.Handler()
	a := doGET(t, h2, "/stories/s1.md.encrypted", nil)
	b := doGET(t, h2, "/stories/s1.md.encrypted", nil)
	if bytes.Equal(a.Body.Bytes(), b.Body.Bytes()) {
		t.Error("--no-cache should use a fresh salt/IV per response")
	}
	for _, rec := range []*httptest.ResponseRecorder{a, b} {
		env, err := envelope.Parse(rec.Body.Bytes())
		if err != nil {
			t.Fatalf("parse envelope: %v", err)
		}
		plain, err := envelope.Decrypt(passphrase, env)
		if err != nil {
			t.Fatalf("decrypt: %v", err)
		}
		if !strings.Contains(string(plain), "./images/photo.png.encrypted") {
			t.Errorf("unexpected plaintext: %s", plain)
		}
	}

	// Changing the file invalidates the cache.
	writeFile(t, filepath.Join(root, "stories", "s1.md"), []byte("# Changed Story\n\n![Photo](./images/photo.png)\n"))
	third := doGET(t, h, "/stories/s1.md.encrypted", nil)
	if third.Code != http.StatusOK {
		t.Fatalf("third status = %d", third.Code)
	}
	env, err := envelope.Parse(third.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	plain, err := envelope.Decrypt(passphrase, env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(plain), "# Changed Story") {
		t.Errorf("cache did not invalidate after file change: %s", plain)
	}
}

func TestProxyModeMaxFileSize(t *testing.T) {
	const passphrase = "size passphrase"
	root := writePlainFixture(t)
	srv, err := New(Config{Root: root, Mode: ModeProxy, Passphrase: passphrase, MaxFileSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	rec := doGET(t, srv.Handler(), "/stories/s1.md.encrypted", nil)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("expected 413, got %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), passphrase) {
		t.Error("error response leaked passphrase")
	}
}

func TestProxyModePassphraseNeverLoggedOrLeaked(t *testing.T) {
	const passphrase = "never-log-this-passphrase-42"
	root := writePlainFixture(t)
	var logBuf bytes.Buffer
	srv, err := New(Config{
		Root: root, Mode: ModeProxy, Passphrase: passphrase,
		EncryptManifest: true, AccessLog: true, LogWriter: &logBuf,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	responses := []*httptest.ResponseRecorder{
		doGET(t, h, "/manifest.json?token=secret-query", nil),
		doGET(t, h, "/stories/s1.md.encrypted?key=another-secret", nil),
		doGET(t, h, "/images/photo.png.encrypted", nil),
		doGET(t, h, "/images/missing.jpg.encrypted", nil),
		doGET(t, h, "/stories/s1.md", nil),
	}
	for _, rec := range responses {
		if strings.Contains(rec.Body.String(), passphrase) {
			t.Error("response body leaked passphrase")
		}
		for _, v := range rec.Header().Values("Access-Control-Allow-Origin") {
			if strings.Contains(v, passphrase) {
				t.Error("response header leaked passphrase")
			}
		}
	}
	logs := logBuf.String()
	if logs == "" {
		t.Fatal("expected access log output")
	}
	if strings.Contains(logs, passphrase) {
		t.Error("access log leaked passphrase")
	}
	if strings.Contains(logs, "secret-query") || strings.Contains(logs, "another-secret") {
		t.Errorf("access log leaked query string: %s", logs)
	}
	if !strings.Contains(logs, "/stories/s1.md.encrypted") {
		t.Errorf("access log missing request path: %s", logs)
	}
}

func TestProxyModeConcurrentRequests(t *testing.T) {
	const passphrase = "concurrent passphrase"
	root := writePlainFixture(t)
	srv, err := New(Config{Root: root, Mode: ModeProxy, Passphrase: passphrase, NoCache: true})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	var wg sync.WaitGroup
	errs := make(chan string, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/stories/s1.md.encrypted", nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				errs <- "non-200 status"
				return
			}
			var env envelope.Envelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				errs <- "invalid envelope JSON"
				return
			}
			if _, err := envelope.Decrypt(passphrase, &env); err != nil {
				errs <- "decrypt failed"
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
}
