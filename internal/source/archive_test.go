package source

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Auchrio/opennews-toolkit/internal/envelope"
	"github.com/Auchrio/opennews-toolkit/internal/manifest"
)

func writeArchiveSourceFixture(t *testing.T) (Paths, string) {
	t.Helper()
	paths, dir := newSource(t, "Archive Source")
	writeTestBytes(t, filepath.Join(dir, "images", "current.png"), testPNGBytes)
	writeTestBytes(t, filepath.Join(dir, "images", "old.png"), testPNGBytes)
	writeTestFile(t, filepath.Join(dir, "stories", "current.md"),
		"# Current Story\n\n![Photo](./images/current.png)\n\nA long enough current paragraph for previews.\n")
	writeTestFile(t, filepath.Join(dir, "stories", "old.md"),
		"# Old Story\n\n![Photo](./images/old.png)\n\nA long enough old paragraph for previews.\n")
	writeTestFile(t, filepath.Join(dir, "archive", "2025.json"), `[
  {"id": "old1", "title": "Old Story", "link": "../stories/old.md", "thumbnail": "../images/old.png", "preview": "Old preview", "publishedAt": "2025-01-01T00:00:00Z", "custom": "keep"}
]`)
	raw := `{
  "source": {"title": "Archive Source"},
  "stories": [
    {"id": "cur1", "title": "Current Story", "link": "./stories/current.md", "thumbnail": "./images/current.png"}
  ],
  "archives": [{"url": "./archive/2025.json", "label": "2025"}]
}`
	writeTestFile(t, paths.ManifestPath, raw)
	return paths, dir
}

func TestValidateArchives(t *testing.T) {
	paths, dir := writeArchiveSourceFixture(t)
	res, err := Validate(paths, ValidateOptions{})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !res.OK || res.Stories != 2 || res.Archives != 1 {
		t.Fatalf("Validate result: %+v", res)
	}

	archivePath := filepath.Join(dir, "archive", "2025.json")
	originalArchive := readTestFile(t, archivePath)

	writeTestFile(t, archivePath, `{"bad": `)
	res, err = Validate(paths, ValidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !hasIssueCode(res.Errors, "invalid-archive") {
		t.Errorf("invalid archive result: %+v", res.Errors)
	}

	writeTestFile(t, archivePath, `[{"id":"x","title":"X","link":"../stories/missing.md"}]`)
	res, err = Validate(paths, ValidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !hasIssueCode(res.Errors, "missing-story-file") {
		t.Errorf("missing archived story result: %+v", res.Errors)
	}

	if err := os.Remove(archivePath); err != nil {
		t.Fatal(err)
	}
	res, err = Validate(paths, ValidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !hasIssueCode(res.Errors, "missing-archive-file") {
		t.Errorf("missing archive result: %+v", res.Errors)
	}
	writeTestFile(t, archivePath, originalArchive)

	// Encrypted archive validation requires the passphrase to inspect stories.
	const passphrase = "archive passphrase"
	env, err := envelope.Encrypt(passphrase, []byte(originalArchive), "")
	if err != nil {
		t.Fatal(err)
	}
	envBytes, _ := env.Marshal()
	writeTestBytes(t, archivePath, envBytes)

	res, err = Validate(paths, ValidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || !hasIssueCode(res.Warnings, "missing-passphrase") {
		t.Errorf("basic encrypted archive validation: ok=%v warnings=%+v errors=%+v", res.OK, res.Warnings, res.Errors)
	}
	res, err = Validate(paths, ValidateOptions{Deep: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !hasIssueCode(res.Errors, "missing-passphrase") {
		t.Errorf("deep encrypted archive validation without passphrase: %+v", res.Errors)
	}
	res, err = Validate(paths, ValidateOptions{Deep: true, Passphrase: passphrase})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("deep validation with passphrase failed: %+v", res.Errors)
	}
	res, err = Validate(paths, ValidateOptions{Deep: true, Passphrase: "wrong"})
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !hasIssueCode(res.Errors, "archive-decryption-failed") {
		t.Errorf("wrong archive passphrase: %+v", res.Errors)
	}
}

func hasIssueCode(issues []ValidationIssue, code string) bool {
	for _, issue := range issues {
		if issue.Code == code {
			return true
		}
	}
	return false
}

func TestEncryptDecryptArchives(t *testing.T) {
	const passphrase = "archive encrypt passphrase"
	for _, encryptManifest := range []bool{false, true} {
		name := "plain-manifest"
		if encryptManifest {
			name = "encrypted-manifest"
		}
		t.Run(name, func(t *testing.T) {
			paths, dir := writeArchiveSourceFixture(t)
			base := t.TempDir()
			publish := filepath.Join(base, "publish")
			restored := filepath.Join(base, "restored")

			res, err := Encrypt(paths, EncryptOptions{Out: publish, Passphrase: passphrase, EncryptManifest: encryptManifest})
			if err != nil {
				t.Fatalf("Encrypt: %v", err)
			}
			if res.StoryCount != 2 || res.Archives != 1 {
				t.Errorf("result counts: stories=%d archives=%d", res.StoryCount, res.Archives)
			}
			files := map[string]bool{}
			for _, f := range res.Files {
				files[f] = true
			}
			for _, want := range []string{
				"archive/2025.json",
				"images/current.png.encrypted",
				"images/old.png.encrypted",
				"manifest.json",
				"stories/current.md.encrypted",
				"stories/old.md.encrypted",
			} {
				if !files[want] {
					t.Errorf("missing output %s in %v", want, res.Files)
				}
			}

			publishPaths, _ := ResolvePaths(publish, "")
			var pm *manifest.Manifest
			if encryptManifest {
				raw := readTestFile(t, filepath.Join(publish, "manifest.json"))
				if !envelope.IsEnvelope([]byte(raw)) {
					t.Fatal("publish manifest is not an envelope")
				}
				env, err := envelope.Parse([]byte(raw))
				if err != nil {
					t.Fatal(err)
				}
				plain, err := envelope.Decrypt(passphrase, env)
				if err != nil {
					t.Fatal(err)
				}
				pm, err = manifest.Parse(plain)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				pm = loadTestManifest(t, publishPaths)
			}
			if len(pm.Stories) != 1 || pm.Stories[0].Link != "./stories/current.md.encrypted" {
				t.Errorf("publish story = %+v", pm.Stories)
			}
			if len(pm.Archives) != 1 || pm.Archives[0].URL != "./archive/2025.json" || string(pm.Archives[0].Extra["label"]) != `"2025"` {
				t.Errorf("publish archives = %+v", pm.Archives)
			}

			archiveRaw, err := os.ReadFile(filepath.Join(publish, "archive", "2025.json"))
			if err != nil {
				t.Fatal(err)
			}
			archivePlain := archiveRaw
			if encryptManifest {
				if !envelope.IsEnvelope(archiveRaw) {
					t.Fatalf("publish archive is not an envelope: %s", archiveRaw)
				}
				plain, _, err := envelope.ParseAndDecrypt(passphrase, archiveRaw)
				if err != nil {
					t.Fatal(err)
				}
				archivePlain = plain
			}
			archive, err := manifest.ParseArchive(archivePlain)
			if err != nil {
				t.Fatal(err)
			}
			if len(archive.Stories) != 1 {
				t.Fatalf("archive stories = %d", len(archive.Stories))
			}
			st := archive.Stories[0]
			if st.Link != "../stories/old.md.encrypted" || st.Thumbnail != "../images/old.png.encrypted" || !st.Encrypted {
				t.Errorf("archived story = %+v", st)
			}
			if string(st.Extra["custom"]) != `"keep"` {
				t.Errorf("archived story custom field lost: %s", st.Extra["custom"])
			}
			storyEnvRaw := readTestFile(t, filepath.Join(publish, "stories", "old.md.encrypted"))
			env, err := envelope.Parse([]byte(storyEnvRaw))
			if err != nil {
				t.Fatal(err)
			}
			storyPlain, err := envelope.Decrypt(passphrase, env)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(storyPlain), "./images/old.png.encrypted") {
				t.Errorf("archived story image ref not rewritten: %s", storyPlain)
			}

			vr, err := Validate(publishPaths, ValidateOptions{Deep: true, Passphrase: passphrase})
			if err != nil {
				t.Fatalf("Validate publish: %v", err)
			}
			if !vr.OK || vr.Stories != 2 || vr.Archives != 1 {
				t.Fatalf("publish validation: %+v", vr)
			}
			if !encryptManifest {
				basic, err := Validate(publishPaths, ValidateOptions{})
				if err != nil {
					t.Fatal(err)
				}
				if !basic.OK {
					t.Errorf("basic validation of plaintext archive publish failed: %+v", basic.Errors)
				}
			}

			dres, err := Decrypt(publishPaths, DecryptOptions{Out: restored, Passphrase: passphrase})
			if err != nil {
				t.Fatalf("Decrypt: %v", err)
			}
			if len(dres.Files) == 0 {
				t.Fatal("decrypt wrote no files")
			}
			restoredPaths, _ := ResolvePaths(restored, "")
			rm := loadTestManifest(t, restoredPaths)
			if len(rm.Archives) != 1 || rm.Archives[0].URL != "./archive/2025.json" || string(rm.Archives[0].Extra["label"]) != `"2025"` {
				t.Errorf("restored archives = %+v", rm.Archives)
			}
			restoredArchive, err := manifest.ParseArchive([]byte(readTestFile(t, filepath.Join(restored, "archive", "2025.json"))))
			if err != nil {
				t.Fatal(err)
			}
			if len(restoredArchive.Stories) != 1 {
				t.Fatalf("restored archive stories = %d", len(restoredArchive.Stories))
			}
			if rs := restoredArchive.Stories[0]; rs.Link != "../stories/old.md" || rs.Thumbnail != "../images/old.png" || rs.Encrypted {
				t.Errorf("restored archived story = %+v", rs)
			}
			if got := readTestFile(t, filepath.Join(restored, "stories", "old.md")); got != readTestFile(t, filepath.Join(dir, "stories", "old.md")) {
				t.Errorf("restored archived story content differs")
			}
			for _, img := range []string{"current.png", "old.png"} {
				got, err := os.ReadFile(filepath.Join(restored, "images", img))
				if err != nil || !bytes.Equal(got, testPNGBytes) {
					t.Errorf("restored image %s mismatch: err=%v", img, err)
				}
			}
		})
	}
}

func writeCollectionFixture(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "output")
	writeTestFile(t, filepath.Join(root, "manifest.json"), `{
  "source": {
    "title": "Output Hub",
    "recommendedSources": ["./alpha/manifest.json", "./beta/manifest.json"]
  },
  "stories": []
}`)
	writeTestBytes(t, filepath.Join(root, "alpha", "images", "a.png"), testPNGBytes)
	writeTestFile(t, filepath.Join(root, "alpha", "stories", "a1.md"),
		"# Alpha Current\n\n![Photo](./images/a.png)\n\nAlpha current paragraph.\n")
	writeTestFile(t, filepath.Join(root, "alpha", "stories", "old.md"),
		"# Alpha Old\n\nAlpha old paragraph.\n")
	writeTestFile(t, filepath.Join(root, "alpha", "archive", "2025.json"), `[
  {"id": "old1", "title": "Alpha Old", "link": "../stories/old.md", "publishedAt": "2025-01-01T00:00:00Z"}
]`)
	writeTestFile(t, filepath.Join(root, "alpha", "manifest.json"), `{
  "source": {"title": "Alpha"},
  "stories": [
    {"id": "a1", "title": "Alpha Current", "link": "./stories/a1.md", "thumbnail": "./images/a.png"}
  ],
  "archives": ["./archive/2025.json"]
}`)
	writeTestFile(t, filepath.Join(root, "beta", "stories", "b1.md"), "# Beta Story\n\nBeta paragraph.\n")
	writeTestFile(t, filepath.Join(root, "beta", "manifest.json"), `{
  "source": {"title": "Beta"},
  "stories": [
    {"id": "b1", "title": "Beta Story", "link": "./stories/b1.md"}
  ]
}`)
	return root
}

func TestCollectionAutofill(t *testing.T) {
	root := filepath.Join(t.TempDir(), "output")
	writeTestFile(t, filepath.Join(root, "manifest.json"), `{
  "source": {"title": "Hub", "recommendedSources": ["./alpha/manifest.json"]},
  "stories": []
}`)
	writeTestFile(t, filepath.Join(root, "alpha", "stories", "new.md"),
		"# Auto Title\n\nBy Auto Author\n\nPublished: Dec. 25, 2026\n\nA sufficiently long paragraph for preview extraction.\n")
	writeTestFile(t, filepath.Join(root, "alpha", "stories", "old.md"),
		"# Old\n\nAn old paragraph that is long enough to be a preview.\n")
	writeTestFile(t, filepath.Join(root, "alpha", "archive", "2025.json"), `[
  {"id": "old1", "title": "Old", "link": "../stories/old.md"}
]`)
	writeTestFile(t, filepath.Join(root, "alpha", "manifest.json"), `{
  "source": {"title": "Alpha"},
  "stories": [{"id": "new1", "link": "./stories/new.md"}],
  "archives": ["./archive/2025.json"]
}`)
	paths, err := ResolvePaths(root, "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := Autofill(paths, AutofillOptions{Recursive: true})
	if err != nil {
		t.Fatalf("Autofill collection: %v", err)
	}
	if !res.Changed || len(res.Items) != 1 {
		t.Fatalf("autofill result = %+v", res)
	}
	item := res.Items[0]
	if item.Source != "alpha" || item.ID != "new1" || !item.Changed {
		t.Errorf("autofill item = %+v", item)
	}
	alphaPaths := Paths{Root: filepath.Join(root, "alpha"), ManifestPath: filepath.Join(root, "alpha", "manifest.json")}
	m := loadTestManifest(t, alphaPaths)
	if m.Stories[0].Title != "Auto Title" || m.Stories[0].Author != "Auto Author" {
		t.Errorf("autofilled story = %+v", m.Stories[0])
	}
	for _, d := range res.Discovered {
		if d.File == "new.md" || d.File == "old.md" {
			t.Errorf("known/archived story reported as loose: %+v", d)
		}
	}
}

func TestCollectionValidateListEncryptDecrypt(t *testing.T) {
	const passphrase = "collection passphrase"
	srcRoot := writeCollectionFixture(t)
	paths, err := ResolvePaths(srcRoot, "")
	if err != nil {
		t.Fatal(err)
	}

	vr, err := Validate(paths, ValidateOptions{})
	if err != nil {
		t.Fatalf("Validate collection: %v", err)
	}
	if !vr.OK || vr.Sources != 3 || vr.Stories != 3 || vr.Archives != 1 {
		t.Fatalf("collection validation = %+v", vr)
	}

	lr, err := List(paths)
	if err != nil {
		t.Fatalf("List collection: %v", err)
	}
	if len(lr.Stories) != 3 {
		t.Fatalf("list rows = %d: %+v", len(lr.Stories), lr.Stories)
	}
	sources := map[string]int{}
	foundArchiveStory := false
	for _, row := range lr.Stories {
		sources[row.Source]++
		if row.ID == "old1" && row.Source == "alpha" && row.Format == "md" {
			foundArchiveStory = true
		}
	}
	if sources["alpha"] != 2 || sources["beta"] != 1 || !foundArchiveStory {
		t.Errorf("list rows = %+v", lr.Stories)
	}

	base := t.TempDir()
	publish := filepath.Join(base, "publish")
	restored := filepath.Join(base, "restored")
	eres, err := Encrypt(paths, EncryptOptions{Out: publish, Passphrase: passphrase, EncryptManifest: true})
	if err != nil {
		t.Fatalf("Encrypt collection: %v", err)
	}
	if eres.Sources != 3 || eres.StoryCount != 3 || eres.Archives != 1 {
		t.Errorf("collection encrypt result = %+v", eres)
	}
	files := map[string]bool{}
	for _, f := range eres.Files {
		files[f] = true
	}
	for _, want := range []string{
		"manifest.json",
		"alpha/archive/2025.json",
		"alpha/manifest.json",
		"alpha/stories/a1.md.encrypted",
		"alpha/stories/old.md.encrypted",
		"beta/manifest.json",
		"beta/stories/b1.md.encrypted",
	} {
		if !files[want] {
			t.Errorf("missing collection output %s in %v", want, eres.Files)
		}
	}

	hubRaw := readTestFile(t, filepath.Join(publish, "manifest.json"))
	if !envelope.IsEnvelope([]byte(hubRaw)) {
		t.Fatal("collection publish hub manifest is not an envelope")
	}
	hubPlain, _, err := envelope.ParseAndDecrypt(passphrase, []byte(hubRaw))
	if err != nil {
		t.Fatal(err)
	}
	hubManifest, err := manifest.Parse(hubPlain)
	if err != nil {
		t.Fatal(err)
	}
	if hubManifest.Source.Title != "Output Hub" || len(hubManifest.Source.RecommendedSources) != 2 {
		t.Errorf("publish hub manifest = %+v", hubManifest.Source)
	}

	archiveRaw := readTestFile(t, filepath.Join(publish, "alpha", "archive", "2025.json"))
	if !envelope.IsEnvelope([]byte(archiveRaw)) {
		t.Fatal("publish archive is not an envelope")
	}
	archivePlain, _, err := envelope.ParseAndDecrypt(passphrase, []byte(archiveRaw))
	if err != nil {
		t.Fatal(err)
	}
	archive, err := manifest.ParseArchive(archivePlain)
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.Stories) != 1 || archive.Stories[0].Link != "../stories/old.md.encrypted" || !archive.Stories[0].Encrypted {
		t.Errorf("publish archived story = %+v", archive.Stories)
	}

	publishPaths, _ := ResolvePaths(publish, "")
	pvr, err := Validate(publishPaths, ValidateOptions{Deep: true, Passphrase: passphrase})
	if err != nil {
		t.Fatalf("Validate publish collection: %v", err)
	}
	if !pvr.OK || pvr.Sources != 3 || pvr.Stories != 3 || pvr.Archives != 1 {
		t.Fatalf("publish collection validation = %+v", pvr)
	}

	dres, err := Decrypt(publishPaths, DecryptOptions{Out: restored, Passphrase: passphrase})
	if err != nil {
		t.Fatalf("Decrypt collection: %v", err)
	}
	if dres.Sources != 3 {
		t.Errorf("decrypt sources = %d", dres.Sources)
	}
	restoredHub := readTestFile(t, filepath.Join(restored, "manifest.json"))
	if !strings.Contains(restoredHub, "Output Hub") || !strings.Contains(restoredHub, "./alpha/manifest.json") {
		t.Errorf("restored hub manifest = %s", restoredHub)
	}
	restoredArchive, err := manifest.ParseArchive([]byte(readTestFile(t, filepath.Join(restored, "alpha", "archive", "2025.json"))))
	if err != nil {
		t.Fatal(err)
	}
	if len(restoredArchive.Stories) != 1 || restoredArchive.Stories[0].Link != "../stories/old.md" || restoredArchive.Stories[0].Encrypted {
		t.Errorf("restored archived story = %+v", restoredArchive.Stories)
	}
	if got := readTestFile(t, filepath.Join(restored, "alpha", "stories", "old.md")); got != readTestFile(t, filepath.Join(srcRoot, "alpha", "stories", "old.md")) {
		t.Errorf("restored alpha archived story differs")
	}
}
