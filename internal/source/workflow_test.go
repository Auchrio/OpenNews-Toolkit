package source

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Auchrio/opennews-toolkit/internal/envelope"
	"github.com/Auchrio/opennews-toolkit/internal/manifest"
)

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatalf("copyTree: %v", err)
	}
}

func tamperEnvelope(t *testing.T, p string, fn func(map[string]any)) {
	t.Helper()
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("tamper %s: %v", p, err)
	}
	fn(m)
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAutofillFillsMissingAndPreservesExisting(t *testing.T) {
	paths, dir := newSource(t, "Source")

	autoMD := "---\nfoo: bar\n---\n\n# Auto Title\n\nBy Auto Author\n\nPublished: Dec. 25, 2026\n\n![Pixel](data:image/png;base64," + testPNGBase64 + ")\n\nThis paragraph is long enough to be selected as the story preview during autofill.\n"
	filledMD := "# File Title\n\nBy File Author\n\nPublished: Jan. 5, 2026\n\nAnother paragraph with plenty of words to be selected as the preview text.\n"
	writeTestFile(t, filepath.Join(dir, "stories", "auto.md"), autoMD)
	writeTestFile(t, filepath.Join(dir, "stories", "filled.md"), filledMD)
	writeTestFile(t, filepath.Join(dir, "loose.md"), "# Loose Story\n\nBy Loose Author\n\nA loose paragraph with enough words to be a preview for discovery.\n")

	m := &manifest.Manifest{
		Source: manifest.Source{Title: "Source"},
		Stories: []manifest.Story{
			{ID: "auto1", Title: "", Link: "./stories/auto.md"},
			{ID: "filled1", Title: "Keep Me", Author: "Keep Author", Link: "./stories/filled.md", Extra: map[string]json.RawMessage{"custom": json.RawMessage(`"preserved"`)}},
		},
	}
	if err := manifest.SaveAtomic(paths.ManifestPath, m); err != nil {
		t.Fatal(err)
	}
	before := readTestFile(t, paths.ManifestPath)

	// Dry run: reports changes but writes nothing.
	dry, err := Autofill(paths, AutofillOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Autofill dry-run: %v", err)
	}
	if !dry.Changed {
		t.Fatal("dry-run should report pending changes")
	}
	if readTestFile(t, paths.ManifestPath) != before {
		t.Fatal("dry-run modified the manifest")
	}
	if _, err := os.Stat(filepath.Join(dir, "images", "auto1.png")); !os.IsNotExist(err) {
		t.Fatal("dry-run wrote a thumbnail image")
	}
	if len(dry.Discovered) != 1 || dry.Discovered[0].File != "loose.md" {
		t.Errorf("discovered = %+v", dry.Discovered)
	}

	res, err := Autofill(paths, AutofillOptions{})
	if err != nil {
		t.Fatalf("Autofill: %v", err)
	}
	if !res.Changed {
		t.Fatal("expected changes")
	}
	m = loadTestManifest(t, paths)
	auto := m.Stories[0]
	if auto.Title != "Auto Title" || auto.Author != "Auto Author" || auto.PublishedAt != "2026-12-25T00:00:00Z" {
		t.Errorf("auto story not filled: %+v", auto)
	}
	if auto.Preview == "" || auto.Thumbnail != "./images/auto1.png" {
		t.Errorf("auto story preview/thumbnail: %+v", auto)
	}
	thumb, err := os.ReadFile(filepath.Join(dir, "images", "auto1.png"))
	if err != nil || !bytes.Equal(thumb, testPNGBytes) {
		t.Errorf("thumbnail not exported: err=%v len=%d", err, len(thumb))
	}
	filled := m.Stories[1]
	if filled.Title != "Keep Me" || filled.Author != "Keep Author" {
		t.Errorf("existing values overwritten without --overwrite: %+v", filled)
	}
	if filled.Preview == "" {
		t.Errorf("missing preview should still be filled: %+v", filled)
	}
	if string(filled.Extra["custom"]) != `"preserved"` {
		t.Errorf("unknown field lost: %s", filled.Extra["custom"])
	}

	// Overwrite replaces existing values with extracted ones.
	if _, err := Autofill(paths, AutofillOptions{Overwrite: true}); err != nil {
		t.Fatalf("Autofill overwrite: %v", err)
	}
	m = loadTestManifest(t, paths)
	filled = m.Stories[1]
	if filled.Title != "File Title" || filled.Author != "File Author" || filled.PublishedAt != "2026-01-05T00:00:00Z" {
		t.Errorf("overwrite did not replace values: %+v", filled)
	}
}

func TestAutofillSkipsEncryptedStories(t *testing.T) {
	paths, dir := newSource(t, "Source")
	enc, err := envelope.Encrypt("pass", []byte("# Secret\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	envBytes, _ := enc.Marshal()
	writeTestBytes(t, filepath.Join(dir, "stories", "s.md.encrypted"), envBytes)
	m := &manifest.Manifest{
		Source:  manifest.Source{Title: "Source"},
		Stories: []manifest.Story{{ID: "s", Title: "Secret", Link: "./stories/s.md.encrypted", Encrypted: true}},
	}
	if err := manifest.SaveAtomic(paths.ManifestPath, m); err != nil {
		t.Fatal(err)
	}
	res, err := Autofill(paths, AutofillOptions{})
	if err != nil {
		t.Fatalf("Autofill: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Note == "" || res.Changed {
		t.Errorf("unexpected autofill result: %+v", res)
	}
}

func TestValidateBasicChecks(t *testing.T) {
	paths, dir := newSource(t, "Source")
	writeTestBytes(t, filepath.Join(dir, "stories", "missing2.md"), []byte("# Two"))
	writeTestFile(t, filepath.Join(dir, "stories", "enc.html"), "<html><body>plain</body></html>")
	m := &manifest.Manifest{
		Source: manifest.Source{Title: "Source"},
		Stories: []manifest.Story{
			{ID: "dup", Title: "", Link: "./stories/missing.md", SourceURL: "https://example.com/same"},
			{ID: "dup", Title: "Second", Link: "./stories/missing2.md", SourceURL: "https://www.example.com/same/?x=1", PublishedAt: "2026-01-01T00:00:00Z"},
			{ID: "third", Title: "Second", Link: "./stories/missing2.md", PublishedAt: "2026-01-01T00:00:00Z"},
			{ID: "enc", Title: "Encrypted Flag", Link: "./stories/enc.html", Encrypted: true},
		},
	}
	if err := manifest.SaveAtomic(paths.ManifestPath, m); err != nil {
		t.Fatal(err)
	}
	res, err := Validate(paths, ValidateOptions{})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if res.OK {
		t.Fatal("expected validation errors")
	}
	codes := map[string]int{}
	for _, e := range res.Errors {
		codes[e.Code]++
	}
	for _, want := range []string{"missing-title", "duplicate-id", "missing-story-file", "encrypted-flag-mismatch"} {
		if codes[want] == 0 {
			t.Errorf("missing error code %q; got %v", want, codes)
		}
	}
	warnCodes := map[string]int{}
	for _, w := range res.Warnings {
		warnCodes[w.Code]++
	}
	for _, want := range []string{"duplicate-source-url", "duplicate-title-date"} {
		if warnCodes[want] == 0 {
			t.Errorf("missing warning code %q; got %v", want, warnCodes)
		}
	}

	// Valid source passes without errors.
	paths2, dir2 := newSource(t, "Valid")
	incoming := filepath.Join(t.TempDir(), "valid.md")
	writeTestFile(t, incoming, mdStory("Valid Story", "Val", "https://publisher.example/valid"))
	if _, err := Add(paths2, incoming, AddOptions{SourceURL: "https://publisher.example/valid"}); err != nil {
		t.Fatal(err)
	}
	writeTestBytes(t, filepath.Join(dir2, "images", "t.png"), testPNGBytes)
	res, err = Validate(paths2, ValidateOptions{})
	if err != nil {
		t.Fatalf("Validate valid: %v", err)
	}
	if !res.OK || len(res.Errors) != 0 {
		t.Fatalf("valid source failed validation: %+v", res.Errors)
	}
	if res.Stories != 1 {
		t.Errorf("Stories = %d", res.Stories)
	}

	// Invalid manifest JSON.
	writeTestFile(t, paths2.ManifestPath, "{not valid")
	res, err = Validate(paths2, ValidateOptions{})
	if err != nil {
		t.Fatalf("Validate invalid manifest: %v", err)
	}
	if res.OK || len(res.Errors) == 0 || res.Errors[0].Code != "invalid-manifest" {
		t.Errorf("unexpected invalid manifest result: %+v", res)
	}
}

func TestValidateMissingManifestReturnsError(t *testing.T) {
	paths, _ := ResolvePaths(t.TempDir(), "")
	if _, err := Validate(paths, ValidateOptions{}); err == nil {
		t.Fatal("expected error for missing manifest")
	}
}

// buildEncryptedSource creates a source with one markdown story, a body image,
// and a thumbnail, then returns the paths and the story ID.
func buildEncryptedSource(t *testing.T) (Paths, string, string, string) {
	t.Helper()
	paths, dir := newSource(t, "Source")
	writeTestBytes(t, filepath.Join(dir, "images", "photo.png"), testPNGBytes)
	writeTestBytes(t, filepath.Join(dir, "images", "thumb.png"), testPNGBytes)
	writeTestBytes(t, filepath.Join(dir, "images", "unused.png"), testPNGBytes)
	incoming := filepath.Join(t.TempDir(), "story.md")
	writeTestFile(t, incoming, "---\nsourceUrl: https://publisher.example/2026/04/05/story\n---\n\n# Encrypt Story\n\nBy Ivy\n\nPublished: Apr. 5, 2026\n\n![Photo](./images/photo.png)\n\nThis paragraph is long enough to serve as the preview for the encrypted story.\n")
	res, err := Add(paths, incoming, AddOptions{SourceURL: "https://publisher.example/2026/04/05/story", Thumbnail: "./images/thumb.png"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	return paths, dir, res.ID, readTestFile(t, incoming)
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	paths, dir, id, originalStory := buildEncryptedSource(t)
	const passphrase = "test passphrase 123"
	base := t.TempDir()
	publish := filepath.Join(base, "publish")
	restored := filepath.Join(base, "restored")

	// Dry-run: no output dir created, planned files listed.
	dry, err := Encrypt(paths, EncryptOptions{Out: publish, EncryptManifest: true, DryRun: true})
	if err != nil {
		t.Fatalf("Encrypt dry-run: %v", err)
	}
	if _, err := os.Stat(publish); !os.IsNotExist(err) {
		t.Fatal("dry-run created the output directory")
	}
	wantFiles := []string{
		"images/photo.png.encrypted",
		"images/thumb.png.encrypted",
		"manifest.json",
		"stories/" + id + ".md.encrypted",
	}
	if !reflect.DeepEqual(dry.Files, wantFiles) {
		t.Errorf("dry-run files = %v, want %v", dry.Files, wantFiles)
	}

	// Encrypt without encrypting the manifest.
	res, err := Encrypt(paths, EncryptOptions{Out: publish, Passphrase: passphrase})
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if res.ManifestEncrypted {
		t.Error("ManifestEncrypted = true")
	}
	publishPaths, _ := ResolvePaths(publish, "")
	pm := loadTestManifest(t, publishPaths)
	if len(pm.Stories) != 1 {
		t.Fatalf("publish stories = %d", len(pm.Stories))
	}
	ps := pm.Stories[0]
	if !ps.Encrypted || ps.Link != "./stories/"+id+".md.encrypted" || ps.Thumbnail != "./images/thumb.png.encrypted" {
		t.Errorf("publish story = %+v", ps)
	}
	// Encrypted story file is an envelope and decrypts to rewritten markdown.
	storyEnvPath := filepath.Join(publish, "stories", id+".md.encrypted")
	envRaw := readTestFile(t, storyEnvPath)
	if strings.Contains(envRaw, "Encrypt Story") {
		t.Fatal("encrypted story leaks plaintext")
	}
	env, err := envelope.Parse([]byte(envRaw))
	if err != nil {
		t.Fatalf("parse story envelope: %v", err)
	}
	if env.Format != envelope.EnvelopeFormat || env.Iterations != envelope.EnvelopeIterations || env.MediaType != "" {
		t.Errorf("story envelope fields: %+v", env)
	}
	plain, err := envelope.Decrypt(passphrase, env)
	if err != nil {
		t.Fatalf("decrypt story: %v", err)
	}
	if !strings.Contains(string(plain), "./images/photo.png.encrypted") {
		t.Errorf("story image ref not rewritten: %s", plain)
	}
	if strings.Contains(string(plain), "(./images/photo.png)") {
		t.Errorf("plaintext image ref remained: %s", plain)
	}
	// Encrypted image envelope has mediaType and round-trips to original bytes.
	imgEnv, err := envelope.Parse([]byte(readTestFile(t, filepath.Join(publish, "images", "photo.png.encrypted"))))
	if err != nil {
		t.Fatal(err)
	}
	if imgEnv.MediaType != "image/png" {
		t.Errorf("image mediaType = %q", imgEnv.MediaType)
	}
	imgPlain, err := envelope.Decrypt(passphrase, imgEnv)
	if err != nil || !bytes.Equal(imgPlain, testPNGBytes) {
		t.Errorf("image round trip failed: err=%v len=%d", err, len(imgPlain))
	}
	// Plaintext files must not be copied by default.
	if _, err := os.Stat(filepath.Join(publish, "stories", id+".md")); !os.IsNotExist(err) {
		t.Error("plaintext story copied to publish")
	}
	if _, err := os.Stat(filepath.Join(publish, "images", "photo.png")); !os.IsNotExist(err) {
		t.Error("plaintext image copied to publish")
	}

	// Deep validation passes with the passphrase.
	vr, err := Validate(publishPaths, ValidateOptions{Deep: true, Passphrase: passphrase})
	if err != nil {
		t.Fatalf("Validate deep: %v", err)
	}
	if !vr.OK {
		t.Fatalf("deep validation failed: %+v", vr.Errors)
	}
	// Deep validation with wrong passphrase fails.
	vr, err = Validate(publishPaths, ValidateOptions{Deep: true, Passphrase: "wrong"})
	if err != nil {
		t.Fatal(err)
	}
	if vr.OK {
		t.Fatal("deep validation should fail with the wrong passphrase")
	}
	// Basic validation without deep passes (no passphrase required).
	vr, err = Validate(publishPaths, ValidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !vr.OK {
		t.Fatalf("basic validation of encrypted publish failed: %+v", vr.Errors)
	}

	// Decrypt back and compare with the original source.
	dres, err := Decrypt(publishPaths, DecryptOptions{Out: restored, Passphrase: passphrase})
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if len(dres.Files) == 0 {
		t.Fatal("decrypt wrote no files")
	}
	restoredPaths, _ := ResolvePaths(restored, "")
	rm := loadTestManifest(t, restoredPaths)
	if len(rm.Stories) != 1 {
		t.Fatalf("restored stories = %d", len(rm.Stories))
	}
	rs := rm.Stories[0]
	if rs.Encrypted || rs.Link != "./stories/"+id+".md" || rs.Thumbnail != "./images/thumb.png" {
		t.Errorf("restored story = %+v", rs)
	}
	if got := readTestFile(t, filepath.Join(restored, "stories", id+".md")); got != originalStory {
		t.Errorf("restored story content differs:\n got: %q\nwant: %q", got, originalStory)
	}
	for _, img := range []string{"photo.png", "thumb.png"} {
		got, err := os.ReadFile(filepath.Join(restored, "images", img))
		if err != nil || !bytes.Equal(got, testPNGBytes) {
			t.Errorf("restored image %s mismatch: err=%v", img, err)
		}
	}
	// Compare manifest metadata round-trip.
	origManifest := loadTestManifest(t, paths)
	if !reflect.DeepEqual(origManifest.Stories[0].Title, rs.Title) ||
		origManifest.Stories[0].Author != rs.Author ||
		origManifest.Stories[0].Preview != rs.Preview ||
		origManifest.Stories[0].PublishedAt != rs.PublishedAt ||
		origManifest.Stories[0].SourceURL != rs.SourceURL {
		t.Errorf("restored metadata differs:\n orig: %+v\n got:  %+v", origManifest.Stories[0], rs)
	}

	// Non-empty out is refused without Force, and overwritten with Force.
	if _, err := Encrypt(paths, EncryptOptions{Out: publish, Passphrase: passphrase}); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("expected non-empty output error, got %v", err)
	}
	dummy := filepath.Join(publish, "stale.txt")
	writeTestFile(t, dummy, "stale")
	if _, err := Encrypt(paths, EncryptOptions{Out: publish, Passphrase: passphrase, Force: true}); err != nil {
		t.Fatalf("Encrypt with Force: %v", err)
	}
	if _, err := os.Stat(dummy); !os.IsNotExist(err) {
		t.Error("Force encrypt should replace the output directory")
	}
	// Output equal to source is refused.
	if _, err := Encrypt(paths, EncryptOptions{Out: dir, Passphrase: passphrase}); err == nil {
		t.Fatal("expected error when out == source")
	}
	// Encrypt requires a passphrase.
	if _, err := Encrypt(paths, EncryptOptions{Out: filepath.Join(base, "nopass")}); err == nil {
		t.Fatal("expected passphrase error")
	}
}

func TestEncryptManifestAndDecrypt(t *testing.T) {
	paths, _, id, originalStory := buildEncryptedSource(t)
	const passphrase = "another passphrase 456"
	base := t.TempDir()
	publish := filepath.Join(base, "publish")
	restored := filepath.Join(base, "restored")

	if _, err := Encrypt(paths, EncryptOptions{Out: publish, EncryptManifest: true, Passphrase: passphrase}); err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	rawManifest := readTestFile(t, filepath.Join(publish, "manifest.json"))
	if !envelope.IsEnvelope([]byte(rawManifest)) {
		t.Fatalf("publish manifest is not an envelope: %s", rawManifest)
	}
	if strings.Contains(rawManifest, "Encrypt Story") {
		t.Fatal("encrypted manifest leaks story titles")
	}
	publishPaths, _ := ResolvePaths(publish, "")
	env, err := envelope.Parse([]byte(rawManifest))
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
	dm, err := manifest.Parse(plainManifest)
	if err != nil {
		t.Fatalf("parse decrypted manifest: %v", err)
	}
	if len(dm.Stories) != 1 || dm.Stories[0].Link != "./stories/"+id+".md.encrypted" {
		t.Errorf("decrypted manifest story = %+v", dm.Stories)
	}

	// Validate deep succeeds with passphrase.
	vr, err := Validate(publishPaths, ValidateOptions{Deep: true, Passphrase: passphrase})
	if err != nil {
		t.Fatal(err)
	}
	if !vr.OK {
		t.Fatalf("deep validation failed: %+v", vr.Errors)
	}
	if !vr.ManifestEncrypted {
		t.Error("ManifestEncrypted = false")
	}
	// Without passphrase validation reports missing-passphrase.
	vr, err = Validate(publishPaths, ValidateOptions{Deep: true})
	if err != nil {
		t.Fatal(err)
	}
	if vr.OK {
		t.Fatal("validation should fail without passphrase")
	}
	foundMissingPassphrase := false
	for _, e := range vr.Errors {
		if e.Code == "missing-passphrase" {
			foundMissingPassphrase = true
		}
	}
	if !foundMissingPassphrase {
		t.Errorf("expected missing-passphrase error: %+v", vr.Errors)
	}

	// Decrypt encrypted manifest requires the passphrase.
	if _, err := Decrypt(publishPaths, DecryptOptions{Out: restored}); err == nil {
		t.Fatal("expected passphrase error on decrypt")
	}
	if _, err := Decrypt(publishPaths, DecryptOptions{Out: restored, Passphrase: "wrong"}); err == nil {
		t.Fatal("expected wrong-passphrase error on decrypt")
	}
	dres, err := Decrypt(publishPaths, DecryptOptions{Out: restored, Passphrase: passphrase})
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if len(dres.Files) == 0 {
		t.Fatal("no files restored")
	}
	restoredPaths, _ := ResolvePaths(restored, "")
	rm := loadTestManifest(t, restoredPaths)
	if len(rm.Stories) != 1 || rm.Stories[0].Encrypted || rm.Stories[0].Link != "./stories/"+id+".md" {
		t.Errorf("restored story = %+v", rm.Stories)
	}
	if got := readTestFile(t, filepath.Join(restored, "stories", id+".md")); got != originalStory {
		t.Errorf("restored story content differs")
	}
}

func TestEncryptKeepPlaintextAllAssetsAndRemoteRefs(t *testing.T) {
	paths, _, id, _ := buildEncryptedSource(t)
	const passphrase = "passphrase"
	base := t.TempDir()
	publish := filepath.Join(base, "publish")

	res, err := Encrypt(paths, EncryptOptions{
		Out: publish, Passphrase: passphrase, KeepPlaintext: true, AllAssets: true,
	})
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	files := map[string]bool{}
	for _, f := range res.Files {
		files[f] = true
	}
	for _, want := range []string{
		"stories/" + id + ".md",
		"stories/" + id + ".md.encrypted",
		"images/photo.png",
		"images/photo.png.encrypted",
		"images/unused.png.encrypted",
		"images/thumb.png.encrypted",
		"manifest.json",
	} {
		if !files[want] {
			t.Errorf("missing output %s in %v", want, res.Files)
		}
	}
	if _, err := os.Stat(filepath.Join(publish, "stories", id+".md")); err != nil {
		t.Errorf("keep-plaintext story missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(publish, "images", "unused.png.encrypted")); err != nil {
		t.Errorf("--all-assets image missing: %v", err)
	}

	// Remote image refs are left untouched unless --encrypt-remote.
	paths2, dir2 := newSource(t, "Remote")
	incoming := filepath.Join(t.TempDir(), "remote.md")
	writeTestFile(t, incoming, "---\nsourceUrl: https://publisher.example/remote\n---\n\n# Remote Story\n\nBy Remy\n\n![Remote](https://cdn.example.com/photo.jpg)\n\nA long paragraph with enough words to serve as the preview for this story.\n")
	if _, err := Add(paths2, incoming, AddOptions{SourceURL: "https://publisher.example/remote"}); err != nil {
		t.Fatal(err)
	}
	publish2 := filepath.Join(base, "publish2")
	if _, err := Encrypt(paths2, EncryptOptions{Out: publish2, Passphrase: passphrase}); err != nil {
		t.Fatalf("Encrypt remote: %v", err)
	}
	p2paths, _ := ResolvePaths(publish2, "")
	pm := loadTestManifest(t, p2paths)
	env, err := envelope.Parse([]byte(readTestFile(t, filepath.Join(publish2, filepath.FromSlash(strings.TrimPrefix(pm.Stories[0].Link, "./"))))))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := envelope.Decrypt(passphrase, env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(plain), "https://cdn.example.com/photo.jpg") {
		t.Errorf("remote ref should stay untouched: %s", plain)
	}
	_ = dir2
}

func TestValidateDeepTampering(t *testing.T) {
	paths, _, id, _ := buildEncryptedSource(t)
	const passphrase = "deep passphrase"
	base := t.TempDir()
	publish := filepath.Join(base, "publish")
	if _, err := Encrypt(paths, EncryptOptions{Out: publish, Passphrase: passphrase}); err != nil {
		t.Fatal(err)
	}
	storyRel := filepath.Join("stories", id+".md.encrypted")
	imageRel := filepath.Join("images", "photo.png.encrypted")

	cases := []struct {
		name     string
		tamper   func(dir string)
		wantCode string
	}{
		{
			name: "wrong iterations",
			tamper: func(dir string) {
				tamperEnvelope(t, filepath.Join(dir, storyRel), func(m map[string]any) { m["iterations"] = 1000 })
			},
			wantCode: "invalid-envelope",
		},
		{
			name: "bad format",
			tamper: func(dir string) {
				tamperEnvelope(t, filepath.Join(dir, storyRel), func(m map[string]any) { m["format"] = "other" })
			},
			wantCode: "invalid-envelope",
		},
		{
			name: "short salt",
			tamper: func(dir string) {
				tamperEnvelope(t, filepath.Join(dir, storyRel), func(m map[string]any) {
					m["salt"] = base64.StdEncoding.EncodeToString(make([]byte, 8))
				})
			},
			wantCode: "invalid-envelope",
		},
		{
			name: "short iv",
			tamper: func(dir string) {
				tamperEnvelope(t, filepath.Join(dir, storyRel), func(m map[string]any) {
					m["iv"] = base64.StdEncoding.EncodeToString(make([]byte, 8))
				})
			},
			wantCode: "invalid-envelope",
		},
		{
			name: "corrupted ciphertext",
			tamper: func(dir string) {
				tamperEnvelope(t, filepath.Join(dir, storyRel), func(m map[string]any) {
					m["ciphertext"] = base64.StdEncoding.EncodeToString(make([]byte, 40))
				})
			},
			wantCode: "decryption-failed",
		},
		{
			name: "missing image mediaType",
			tamper: func(dir string) {
				tamperEnvelope(t, filepath.Join(dir, imageRel), func(m map[string]any) { delete(m, "mediaType") })
			},
			wantCode: "missing-media-type",
		},
		{
			name: "non-image mediaType",
			tamper: func(dir string) {
				tamperEnvelope(t, filepath.Join(dir, imageRel), func(m map[string]any) { m["mediaType"] = "text/plain" })
			},
			wantCode: "invalid-media-type",
		},
		{
			name: "plaintext story file",
			tamper: func(dir string) {
				if err := os.WriteFile(filepath.Join(dir, storyRel), []byte("# Not Encrypted"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "not-an-envelope",
		},
		{
			name: "missing encrypted image",
			tamper: func(dir string) {
				if err := os.Remove(filepath.Join(dir, imageRel)); err != nil {
					t.Fatal(err)
				}
			},
			wantCode: "missing-encrypted-image",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(base, strings.ReplaceAll(tc.name, " ", "-"))
			copyTree(t, publish, dir)
			tc.tamper(dir)
			pp, _ := ResolvePaths(dir, "")
			vr, err := Validate(pp, ValidateOptions{Deep: true, Passphrase: passphrase})
			if err != nil {
				t.Fatalf("Validate: %v", err)
			}
			if vr.OK {
				t.Fatalf("expected failure, got OK: %+v", vr)
			}
			found := false
			for _, e := range vr.Errors {
				if e.Code == tc.wantCode {
					found = true
				}
			}
			if !found {
				t.Errorf("expected error code %q, got %+v", tc.wantCode, vr.Errors)
			}
		})
	}
}

func TestValidateDeepUnencryptedImageRef(t *testing.T) {
	dir := t.TempDir()
	paths, _ := ResolvePaths(dir, "")
	const passphrase = "refs passphrase"
	writeTestFile(t, filepath.Join(dir, "stories", "s.md"), "# Story\n\n![Plain](./images/plain.png)\n\nA long enough paragraph for the story body to look realistic.\n")
	writeTestBytes(t, filepath.Join(dir, "images", "plain.png"), testPNGBytes)
	env, err := envelope.Encrypt(passphrase, []byte(readTestFile(t, filepath.Join(dir, "stories", "s.md"))), "")
	if err != nil {
		t.Fatal(err)
	}
	envBytes, _ := env.Marshal()
	writeTestBytes(t, filepath.Join(dir, "stories", "s.md.encrypted"), envBytes)
	m := &manifest.Manifest{
		Source: manifest.Source{Title: "S"},
		Stories: []manifest.Story{{
			ID: "s", Title: "Story", Link: "./stories/s.md.encrypted", Encrypted: true,
		}},
	}
	if err := manifest.SaveAtomic(paths.ManifestPath, m); err != nil {
		t.Fatal(err)
	}
	vr, err := Validate(paths, ValidateOptions{Deep: true, Passphrase: passphrase})
	if err != nil {
		t.Fatal(err)
	}
	if vr.OK {
		t.Fatal("expected unencrypted-image-ref error")
	}
	found := false
	for _, e := range vr.Errors {
		if e.Code == "unencrypted-image-ref" {
			found = true
		}
	}
	if !found {
		t.Errorf("errors = %+v", vr.Errors)
	}
}

func TestDecryptPlaintextSourceCopiesFiles(t *testing.T) {
	paths, _, id, originalStory := buildEncryptedSource(t)
	restored := filepath.Join(t.TempDir(), "restored")
	// Decrypting an unencrypted source copies plaintext through.
	res, err := Decrypt(paths, DecryptOptions{Out: restored})
	if err != nil {
		t.Fatalf("Decrypt plaintext: %v", err)
	}
	if len(res.Files) == 0 {
		t.Fatal("expected copied files")
	}
	if got := readTestFile(t, filepath.Join(restored, "stories", id+".md")); got != originalStory {
		t.Errorf("plaintext copy mismatch")
	}
	if _, err := os.Stat(filepath.Join(restored, "images", "photo.png")); err != nil {
		t.Errorf("referenced plaintext image not copied: %v", err)
	}
}
