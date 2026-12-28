package source

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Auchrio/opennews-toolkit/internal/collection"
	"github.com/Auchrio/opennews-toolkit/internal/envelope"
	"github.com/Auchrio/opennews-toolkit/internal/manifest"
	"github.com/Auchrio/opennews-toolkit/internal/media"
)

// EncryptOptions configures `onkit encrypt`.
type EncryptOptions struct {
	Out             string
	EncryptManifest bool
	AllAssets       bool
	KeepPlaintext   bool
	Force           bool
	DryRun          bool
	EncryptRemote   bool
	Passphrase      string
}

// EncryptResult describes planned or written encrypted outputs.
type EncryptResult struct {
	Out               string   `json:"out"`
	Files             []string `json:"files"`
	ManifestEncrypted bool     `json:"manifestEncrypted"`
	StoryCount        int      `json:"storyCount"`
	Archives          int      `json:"archives,omitempty"`
	Sources           int      `json:"sources,omitempty"`
	DryRun            bool     `json:"dryRun,omitempty"`
	Warnings          []string `json:"warnings,omitempty"`
}

// DecryptOptions configures `onkit decrypt`.
type DecryptOptions struct {
	Out        string
	Force      bool
	DryRun     bool
	Passphrase string
}

// DecryptResult describes planned or written decrypted outputs.
type DecryptResult struct {
	Out      string   `json:"out"`
	Files    []string `json:"files"`
	Sources  int      `json:"sources,omitempty"`
	DryRun   bool     `json:"dryRun,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

type writeJob struct {
	outRel    string // forward-slash relative path under out
	encrypt   bool   // encrypt plaintext before writing
	copyOnly  bool   // write bytes as-is
	plaintext []byte // for copyOnly jobs
	srcAbs    string // for encrypt jobs: source file path
	mediaType string // mediaType for encryption; empty for text
}

func dirNonEmpty(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return len(entries) > 0, nil
}

func stripQueryPath(ref string) string {
	ref = strings.TrimSpace(ref)
	if i := strings.IndexAny(ref, "?#"); i >= 0 {
		return ref[:i]
	}
	return ref
}

func encodeEnvelopeFile(passphrase string, plaintext []byte, mediaType string) ([]byte, error) {
	env, err := envelope.Encrypt(passphrase, plaintext, mediaType)
	if err != nil {
		return nil, err
	}
	return env.Marshal()
}

func stagingWrite(staging, outRel string, data []byte) error {
	dst := filepath.Join(staging, filepath.FromSlash(outRel))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}

func sortedUnique(keys map[string]bool) []string {
	out := make([]string, 0, len(keys))
	for k := range keys {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// publishStaging moves a completed staging directory into place.
func publishStaging(staging, outAbs string, force bool) error {
	exists := false
	if _, err := os.Stat(outAbs); err == nil {
		exists = true
	} else if !os.IsNotExist(err) {
		return err
	}
	if exists {
		if !force {
			return fmt.Errorf("output directory %s already exists (use --force to overwrite)", outAbs)
		}
		if err := os.RemoveAll(outAbs); err != nil {
			return err
		}
	}
	return os.Rename(staging, outAbs)
}

// Encrypt produces a publish directory from a plaintext source. Plaintext
// stories and images are not copied unless KeepPlaintext is set.
// Encrypt produces a publish directory from a plaintext source. Plaintext
// stories and images are not copied unless KeepPlaintext is set.
func Encrypt(paths Paths, opts EncryptOptions) (*EncryptResult, error) {
	layout, err := collection.Discover(paths.Root)
	if err == nil && layout.Multi {
		return encryptCollection(layout, opts)
	}
	return encryptSingle(paths, opts)
}

func validateEncryptOut(sourceRoot string, opts EncryptOptions) (string, error) {
	if strings.TrimSpace(opts.Out) == "" {
		return "", fmt.Errorf("output directory is required (--out)")
	}
	outAbs, err := filepath.Abs(opts.Out)
	if err != nil {
		return "", err
	}
	if outAbs == sourceRoot {
		return "", fmt.Errorf("output directory must differ from the source directory")
	}
	nonEmpty, err := dirNonEmpty(outAbs)
	if err != nil {
		return "", err
	}
	if nonEmpty && !opts.Force {
		return "", fmt.Errorf("output directory %s is not empty (use --force to overwrite)", outAbs)
	}
	if !opts.DryRun && opts.Passphrase == "" {
		return "", fmt.Errorf("passphrase is required to encrypt (use --key-env, --key-file, or --key-stdin)")
	}
	return outAbs, nil
}

func prefixSourceFile(name, rel string) string {
	if name == "" {
		return rel
	}
	return name + "/" + rel
}

type encryptPlan struct {
	manifestOut []byte
	jobs        map[string]writeJob
	files       []string
	result      *EncryptResult
}

func encryptSingle(paths Paths, opts EncryptOptions) (*EncryptResult, error) {
	outAbs, err := validateEncryptOut(paths.Root, opts)
	if err != nil {
		return nil, err
	}
	plan, err := buildEncryptPlan(paths, opts, outAbs)
	if err != nil {
		return nil, err
	}
	if opts.DryRun {
		return plan.result, nil
	}
	return publishEncryptPlan(plan, opts, outAbs)
}

func encryptCollection(layout *collection.Layout, opts EncryptOptions) (*EncryptResult, error) {
	outAbs, err := validateEncryptOut(layout.Root, opts)
	if err != nil {
		return nil, err
	}
	type unit struct {
		name string
		root string
	}
	var units []unit
	if layout.Hub {
		units = append(units, unit{name: "", root: layout.Root})
	}
	for _, name := range layout.Names {
		units = append(units, unit{name: name, root: filepath.Join(layout.Root, name)})
	}

	result := &EncryptResult{
		Out:               outAbs,
		ManifestEncrypted: opts.EncryptManifest,
		DryRun:            opts.DryRun,
		Sources:           len(units),
	}
	type namedPlan struct {
		name string
		plan *encryptPlan
	}
	plans := make([]namedPlan, 0, len(units))
	fileSet := make(map[string]bool)
	for _, u := range units {
		srcPaths := Paths{Root: u.root, ManifestPath: filepath.Join(u.root, "manifest.json")}
		plan, err := buildEncryptPlan(srcPaths, opts, outAbs)
		if err != nil {
			if u.name != "" {
				return nil, fmt.Errorf("source %q: %w", u.name, err)
			}
			return nil, err
		}
		result.StoryCount += plan.result.StoryCount
		result.Archives += plan.result.Archives
		for _, warning := range plan.result.Warnings {
			if u.name != "" {
				warning = u.name + ": " + warning
			}
			result.Warnings = append(result.Warnings, warning)
		}
		for _, rel := range plan.files {
			fileSet[prefixSourceFile(u.name, rel)] = true
		}
		plans = append(plans, namedPlan{name: u.name, plan: plan})
	}
	result.Files = sortedUnique(fileSet)
	if opts.DryRun {
		return result, nil
	}

	parent := filepath.Dir(outAbs)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	staging, err := os.MkdirTemp(parent, ".onkit-publish-*")
	if err != nil {
		return nil, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(staging)
		}
	}()
	for _, p := range plans {
		target := staging
		if p.name != "" {
			target = filepath.Join(staging, p.name)
			if err := os.MkdirAll(target, 0o755); err != nil {
				return nil, err
			}
		}
		if err := writeEncryptPlanTo(target, p.plan, opts.Passphrase); err != nil {
			return nil, err
		}
	}
	if err := publishStaging(staging, outAbs, opts.Force); err != nil {
		return nil, err
	}
	cleanup = false
	return result, nil
}

func publishEncryptPlan(plan *encryptPlan, opts EncryptOptions, outAbs string) (*EncryptResult, error) {
	parent := filepath.Dir(outAbs)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	staging, err := os.MkdirTemp(parent, ".onkit-publish-*")
	if err != nil {
		return nil, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(staging)
		}
	}()
	if err := writeEncryptPlanTo(staging, plan, opts.Passphrase); err != nil {
		return nil, err
	}
	if err := publishStaging(staging, outAbs, opts.Force); err != nil {
		return nil, err
	}
	cleanup = false
	return plan.result, nil
}

func writeEncryptPlanTo(staging string, plan *encryptPlan, passphrase string) error {
	for _, outRel := range plan.files {
		if outRel == "manifest.json" {
			continue
		}
		job := plan.jobs[outRel]
		var data []byte
		if job.encrypt {
			plaintext := job.plaintext
			if plaintext == nil {
				var err error
				plaintext, err = os.ReadFile(job.srcAbs)
				if err != nil {
					return err
				}
			}
			var err error
			data, err = encodeEnvelopeFile(passphrase, plaintext, job.mediaType)
			if err != nil {
				return err
			}
		} else {
			data = job.plaintext
		}
		if err := stagingWrite(staging, outRel, data); err != nil {
			return err
		}
	}
	return stagingWrite(staging, "manifest.json", plan.manifestOut)
}

func buildEncryptPlan(paths Paths, opts EncryptOptions, outAbs string) (*encryptPlan, error) {
	rawManifest, err := os.ReadFile(paths.ManifestPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("manifest not found at %s (run 'onkit init' first)", paths.ManifestPath)
		}
		return nil, err
	}
	if envelope.IsEnvelope(rawManifest) {
		return nil, fmt.Errorf("source manifest %s is already encrypted; decrypt it before re-encrypting", paths.ManifestPath)
	}

	validation, err := validateSource(paths, ValidateOptions{Passphrase: opts.Passphrase})
	if err != nil {
		return nil, err
	}
	if !validation.OK {
		msgs := make([]string, 0, len(validation.Errors))
		for _, issue := range validation.Errors {
			if len(msgs) >= 5 {
				msgs = append(msgs, "...")
				break
			}
			msgs = append(msgs, issue.Message)
		}
		return nil, fmt.Errorf("source manifest failed validation: %s", strings.Join(msgs, "; "))
	}
	m, err := manifest.Parse(rawManifest)
	if err != nil {
		return nil, err
	}

	rewriteOpts := manifest.RewriteOptions{EncryptRemote: opts.EncryptRemote}
	result := &EncryptResult{
		Out:               outAbs,
		ManifestEncrypted: opts.EncryptManifest,
		StoryCount:        len(m.Stories),
		DryRun:            opts.DryRun,
	}

	transformed := cloneManifest(m)
	jobs := make(map[string]writeJob) // keyed by outRel
	addJob := func(job writeJob) error {
		if _, exists := jobs[job.outRel]; exists {
			return nil
		}
		jobs[job.outRel] = job
		return nil
	}
	encryptedImages := make(map[string]bool)

	encryptImage := func(baseDir, ref string) (string, bool, error) {
		if !manifest.IsLocalRelativeRef(ref) {
			// Remote/data/absolute references cannot be encrypted locally.
			if opts.EncryptRemote && manifest.IsRemoteRef(ref) {
				return manifest.RewriteURL(ref, manifest.RewriteEncrypt, rewriteOpts), true, nil
			}
			return ref, false, nil
		}
		rel, ok := manifest.LocalRefRelPathFrom(baseDir, ref)
		if !ok {
			return ref, false, nil
		}
		if strings.HasSuffix(rel, ".encrypted") {
			return ref, false, nil
		}
		imgAbs := filepath.Join(paths.Root, filepath.FromSlash(rel))
		imgData, err := os.ReadFile(imgAbs)
		if err != nil {
			return "", false, fmt.Errorf("referenced image %s: %w", ref, err)
		}
		mediaType := media.MimeTypeForData(rel, imgData)
		if mediaType == "" {
			mediaType = "application/octet-stream"
		}
		if err := addJob(writeJob{
			outRel:    rel + ".encrypted",
			encrypt:   true,
			srcAbs:    imgAbs,
			mediaType: mediaType,
		}); err != nil {
			return "", false, err
		}
		if opts.KeepPlaintext {
			if err := addJob(writeJob{outRel: rel, copyOnly: true, plaintext: imgData}); err != nil {
				return "", false, err
			}
		}
		encryptedImages[rel] = true
		return manifest.RewriteURL(ref, manifest.RewriteEncrypt, rewriteOpts), true, nil
	}

	encryptStory := func(story *manifest.Story, baseDir string) error {
		rel, ok := manifest.LocalRefRelPathFrom(baseDir, story.Link)
		if !ok {
			return fmt.Errorf("story %q: link %q is not a local relative path", story.ID, story.Link)
		}
		srcAbs := filepath.Join(paths.Root, filepath.FromSlash(rel))
		data, err := os.ReadFile(srcAbs)
		if err != nil {
			return fmt.Errorf("story %q: %w", story.ID, err)
		}
		if envelope.IsEnvelope(data) {
			// Already encrypted on disk: copy through.
			outRel := rel
			if !strings.HasSuffix(rel, ".encrypted") {
				outRel = rel + ".encrypted"
			}
			if err := addJob(writeJob{outRel: outRel, copyOnly: true, plaintext: data}); err != nil {
				return err
			}
			story.Link = manifest.RewriteURL(story.Link, manifest.RewriteEncrypt, rewriteOpts)
			story.Encrypted = true
			return nil
		}
		kind := story.ContentKind()
		if kind == "" {
			return fmt.Errorf("story %q: unsupported story format %q", story.ID, story.Link)
		}
		refs, err := manifest.CollectMediaRefs(data, kind)
		if err != nil {
			return fmt.Errorf("story %q: %w", story.ID, err)
		}
		rewritten, err := manifest.RewriteContent(data, kind, manifest.RewriteEncrypt, rewriteOpts)
		if err != nil {
			return fmt.Errorf("story %q: %w", story.ID, err)
		}
		if err := addJob(writeJob{
			outRel:  rel + ".encrypted",
			encrypt: true,
			srcAbs:  srcAbs,
		}); err != nil {
			return err
		}
		// The story text is rewritten before encryption, so store the
		// rewritten plaintext for the encrypt job.
		job := jobs[rel+".encrypted"]
		job.plaintext = rewritten
		jobs[rel+".encrypted"] = job
		if opts.KeepPlaintext {
			if err := addJob(writeJob{outRel: rel, copyOnly: true, plaintext: data}); err != nil {
				return err
			}
		}

		for _, ref := range refs {
			if _, _, err := encryptImage("", ref); err != nil {
				return fmt.Errorf("story %q: %w", story.ID, err)
			}
		}
		if story.Thumbnail != "" {
			newThumb, _, err := encryptImage(baseDir, story.Thumbnail)
			if err != nil {
				return fmt.Errorf("story %q thumbnail: %w", story.ID, err)
			}
			story.Thumbnail = newThumb
		}
		story.Link = manifest.RewriteURL(story.Link, manifest.RewriteEncrypt, rewriteOpts)
		story.Encrypted = true
		return nil
	}

	for i := range transformed.Stories {
		if err := encryptStory(&transformed.Stories[i], ""); err != nil {
			return nil, err
		}
	}

	for i := range transformed.Archives {
		entry := &transformed.Archives[i]
		if !manifest.IsLocalRelativeRef(entry.URL) {
			result.Warnings = append(result.Warnings, fmt.Sprintf("archive %q is not a local relative path; skipped", entry.URL))
			continue
		}
		archiveRel, ok := manifest.LocalRefRelPath(entry.URL)
		if !ok {
			return nil, fmt.Errorf("archive %q: not a valid local relative path", entry.URL)
		}
		result.Archives++
		archiveAbs := filepath.Join(paths.Root, filepath.FromSlash(archiveRel))
		data, err := os.ReadFile(archiveAbs)
		if err != nil {
			return nil, fmt.Errorf("archive %q: %w", entry.URL, err)
		}
		if envelope.IsEnvelope(data) {
			// Already encrypted on disk: copy through.
			if err := addJob(writeJob{outRel: archiveRel, copyOnly: true, plaintext: data}); err != nil {
				return nil, err
			}
			continue
		}
		archive, err := manifest.ParseArchive(data)
		if err != nil {
			return nil, fmt.Errorf("archive %q: %w", entry.URL, err)
		}
		baseDir := manifest.ArchiveBaseDir(archiveRel)
		for j := range archive.Stories {
			if err := encryptStory(&archive.Stories[j], baseDir); err != nil {
				return nil, err
			}
		}
		archiveBytes, err := archive.MarshalIndent()
		if err != nil {
			return nil, err
		}
		result.StoryCount += len(archive.Stories)
		if opts.EncryptManifest {
			if err := addJob(writeJob{outRel: archiveRel, encrypt: true, plaintext: archiveBytes}); err != nil {
				return nil, err
			}
		} else if err := addJob(writeJob{outRel: archiveRel, copyOnly: true, plaintext: archiveBytes}); err != nil {
			return nil, err
		}
	}

	if opts.AllAssets {
		imagesDir := filepath.Join(paths.Root, "images")
		if info, err := os.Stat(imagesDir); err == nil && info.IsDir() {
			err := filepath.WalkDir(imagesDir, func(p string, d fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if d.IsDir() {
					if p != imagesDir && strings.HasPrefix(d.Name(), ".") {
						return filepath.SkipDir
					}
					return nil
				}
				if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") {
					return nil
				}
				rel, err := filepath.Rel(paths.Root, p)
				if err != nil {
					return err
				}
				rel = filepath.ToSlash(rel)
				if strings.HasSuffix(rel, ".encrypted") {
					return nil
				}
				if encryptedImages[strings.TrimPrefix(rel, "images/")] || encryptedImages[rel] {
					return nil
				}
				data, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				mediaType := media.MimeTypeForData(rel, data)
				if mediaType == "" {
					mediaType = "application/octet-stream"
				}
				if err := addJob(writeJob{outRel: rel + ".encrypted", encrypt: true, srcAbs: p, mediaType: mediaType}); err != nil {
					return err
				}
				if opts.KeepPlaintext {
					if err := addJob(writeJob{outRel: rel, copyOnly: true, plaintext: data}); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
		}
	}

	encryptSourceAsset := func(field, ref string) (string, error) {
		if ref == "" {
			return ref, nil
		}
		newRef, changed, err := encryptImage("", ref)
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("source.%s: %v", field, err))
			return ref, nil
		}
		if !changed {
			return ref, nil
		}
		return newRef, nil
	}
	if transformed.Source.Logo, err = encryptSourceAsset("logo", transformed.Source.Logo); err != nil {
		return nil, err
	}
	if transformed.Source.Avatar, err = encryptSourceAsset("avatar", transformed.Source.Avatar); err != nil {
		return nil, err
	}

	manifestBytes, err := transformed.MarshalIndent()
	if err != nil {
		return nil, err
	}
	var manifestOut []byte
	if opts.EncryptManifest {
		if opts.DryRun {
			manifestOut = manifestBytes
		} else {
			manifestOut, err = encodeEnvelopeFile(opts.Passphrase, manifestBytes, "")
			if err != nil {
				return nil, err
			}
		}
	} else {
		manifestOut = manifestBytes
	}

	fileSet := make(map[string]bool)
	for outRel := range jobs {
		fileSet[outRel] = true
	}
	fileSet["manifest.json"] = true
	result.Files = sortedUnique(fileSet)
	return &encryptPlan{manifestOut: manifestOut, jobs: jobs, files: result.Files, result: result}, nil
}

// Decrypt reverses Encrypt for editing: it strips .encrypted suffixes and
// restores plaintext references into Out.
func Decrypt(paths Paths, opts DecryptOptions) (*DecryptResult, error) {
	layout, err := collection.Discover(paths.Root)
	if err == nil && layout.Multi {
		return decryptCollection(layout, opts)
	}
	return decryptSingle(paths, opts)
}

func validateDecryptOut(sourceRoot string, opts DecryptOptions) (string, error) {
	if strings.TrimSpace(opts.Out) == "" {
		return "", fmt.Errorf("output directory is required (--out)")
	}
	outAbs, err := filepath.Abs(opts.Out)
	if err != nil {
		return "", err
	}
	if outAbs == sourceRoot {
		return "", fmt.Errorf("output directory must differ from the publish directory")
	}
	nonEmpty, err := dirNonEmpty(outAbs)
	if err != nil {
		return "", err
	}
	if nonEmpty && !opts.Force {
		return "", fmt.Errorf("output directory %s is not empty (use --force to overwrite)", outAbs)
	}
	return outAbs, nil
}

type decryptPlan struct {
	jobs   map[string]writeJob
	files  []string
	result *DecryptResult
}

func decryptSingle(paths Paths, opts DecryptOptions) (*DecryptResult, error) {
	outAbs, err := validateDecryptOut(paths.Root, opts)
	if err != nil {
		return nil, err
	}
	plan, err := buildDecryptPlan(paths, opts, outAbs)
	if err != nil {
		return nil, err
	}
	if opts.DryRun {
		return plan.result, nil
	}
	return publishDecryptPlan(plan, opts, outAbs)
}

func decryptCollection(layout *collection.Layout, opts DecryptOptions) (*DecryptResult, error) {
	outAbs, err := validateDecryptOut(layout.Root, opts)
	if err != nil {
		return nil, err
	}
	type unit struct {
		name string
		root string
	}
	var units []unit
	if layout.Hub {
		units = append(units, unit{name: "", root: layout.Root})
	}
	for _, name := range layout.Names {
		units = append(units, unit{name: name, root: filepath.Join(layout.Root, name)})
	}
	result := &DecryptResult{Out: outAbs, DryRun: opts.DryRun, Sources: len(units)}
	type namedPlan struct {
		name string
		plan *decryptPlan
	}
	plans := make([]namedPlan, 0, len(units))
	fileSet := make(map[string]bool)
	for _, u := range units {
		srcPaths := Paths{Root: u.root, ManifestPath: filepath.Join(u.root, "manifest.json")}
		plan, err := buildDecryptPlan(srcPaths, opts, outAbs)
		if err != nil {
			if u.name != "" {
				return nil, fmt.Errorf("source %q: %w", u.name, err)
			}
			return nil, err
		}
		for _, warning := range plan.result.Warnings {
			if u.name != "" {
				warning = u.name + ": " + warning
			}
			result.Warnings = append(result.Warnings, warning)
		}
		for _, rel := range plan.files {
			fileSet[prefixSourceFile(u.name, rel)] = true
		}
		plans = append(plans, namedPlan{name: u.name, plan: plan})
	}
	result.Files = sortedUnique(fileSet)
	if opts.DryRun {
		return result, nil
	}

	parent := filepath.Dir(outAbs)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	staging, err := os.MkdirTemp(parent, ".onkit-restore-*")
	if err != nil {
		return nil, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(staging)
		}
	}()
	for _, p := range plans {
		target := staging
		if p.name != "" {
			target = filepath.Join(staging, p.name)
			if err := os.MkdirAll(target, 0o755); err != nil {
				return nil, err
			}
		}
		for _, rel := range p.plan.files {
			if err := stagingWrite(target, rel, p.plan.jobs[rel].plaintext); err != nil {
				return nil, err
			}
		}
	}
	if err := publishStaging(staging, outAbs, opts.Force); err != nil {
		return nil, err
	}
	cleanup = false
	return result, nil
}

func publishDecryptPlan(plan *decryptPlan, opts DecryptOptions, outAbs string) (*DecryptResult, error) {
	parent := filepath.Dir(outAbs)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	staging, err := os.MkdirTemp(parent, ".onkit-restore-*")
	if err != nil {
		return nil, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(staging)
		}
	}()
	for _, outRel := range plan.files {
		if err := stagingWrite(staging, outRel, plan.jobs[outRel].plaintext); err != nil {
			return nil, err
		}
	}
	if err := publishStaging(staging, outAbs, opts.Force); err != nil {
		return nil, err
	}
	cleanup = false
	return plan.result, nil
}

func buildDecryptPlan(paths Paths, opts DecryptOptions, outAbs string) (*decryptPlan, error) {
	rawManifest, err := os.ReadFile(paths.ManifestPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("manifest not found at %s", paths.ManifestPath)
		}
		return nil, err
	}
	var m *manifest.Manifest
	if envelope.IsEnvelope(rawManifest) {
		if opts.Passphrase == "" {
			return nil, fmt.Errorf("passphrase is required to decrypt the encrypted manifest (use --key-env, --key-file, or --key-stdin)")
		}
		plain, _, err := envelope.ParseAndDecrypt(opts.Passphrase, rawManifest)
		if err != nil {
			return nil, fmt.Errorf("manifest: %w", err)
		}
		m, err = manifest.Parse(plain)
		if err != nil {
			return nil, err
		}
	} else {
		m, err = manifest.Parse(rawManifest)
		if err != nil {
			return nil, err
		}
	}

	result := &DecryptResult{Out: outAbs, DryRun: opts.DryRun}
	transformed := cloneManifest(m)
	jobs := make(map[string]writeJob)
	addJob := func(job writeJob) {
		if _, exists := jobs[job.outRel]; !exists {
			jobs[job.outRel] = job
		}
	}

	decryptAsset := func(baseDir, ref string) (string, string) {
		rel, ok := manifest.LocalRefRelPathFrom(baseDir, ref)
		if !ok {
			return ref, ""
		}
		base := stripQueryPath(rel)
		if !strings.HasSuffix(base, ".encrypted") {
			// Plaintext asset: copy through if it exists.
			abs := filepath.Join(paths.Root, filepath.FromSlash(rel))
			if data, err := os.ReadFile(abs); err == nil {
				addJob(writeJob{outRel: rel, copyOnly: true, plaintext: data})
			}
			return ref, rel
		}
		abs := filepath.Join(paths.Root, filepath.FromSlash(rel))
		data, err := os.ReadFile(abs)
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("referenced asset %s: %v", ref, err))
			return ref, rel
		}
		if !envelope.IsEnvelope(data) {
			result.Warnings = append(result.Warnings, fmt.Sprintf("referenced asset %s is not an envelope; copying as-is", ref))
			addJob(writeJob{outRel: rel, copyOnly: true, plaintext: data})
			return ref, rel
		}
		if opts.Passphrase == "" {
			result.Warnings = append(result.Warnings, fmt.Sprintf("passphrase missing; cannot decrypt %s", ref))
			return ref, rel
		}
		plain, _, err := envelope.ParseAndDecrypt(opts.Passphrase, data)
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("decrypt %s: %v", ref, err))
			return ref, rel
		}
		outRel := strings.TrimSuffix(rel, ".encrypted")
		addJob(writeJob{outRel: outRel, copyOnly: true, plaintext: plain})
		return manifest.RewriteRefForDecryption(ref), outRel
	}

	decryptStory := func(story *manifest.Story, baseDir string) error {
		rel, ok := manifest.LocalRefRelPathFrom(baseDir, story.Link)
		if !ok {
			result.Warnings = append(result.Warnings, fmt.Sprintf("story %q: link %q is not a local relative path; skipping", story.ID, story.Link))
			return nil
		}
		base := stripQueryPath(rel)
		abs := filepath.Join(paths.Root, filepath.FromSlash(rel))
		data, err := os.ReadFile(abs)
		if err != nil {
			return fmt.Errorf("story %q: %w", story.ID, err)
		}
		kind := story.ContentKind()
		var plaintext []byte
		var refs []string
		if strings.HasSuffix(base, ".encrypted") {
			if !envelope.IsEnvelope(data) {
				return fmt.Errorf("story %q: %s is not a valid encrypted envelope", story.ID, story.Link)
			}
			if opts.Passphrase == "" {
				return fmt.Errorf("passphrase is required to decrypt story %s (use --key-env, --key-file, or --key-stdin)", story.Link)
			}
			plaintext, _, err = envelope.ParseAndDecrypt(opts.Passphrase, data)
			if err != nil {
				return fmt.Errorf("story %q: %w", story.ID, err)
			}
			// Collect refs before stripping .encrypted so encrypted images are
			// found on disk.
			refs, _ = manifest.CollectMediaRefs(plaintext, kind)
			rewritten, err := manifest.RewriteContent(plaintext, kind, manifest.RewriteDecrypt, manifest.RewriteOptions{})
			if err != nil {
				return fmt.Errorf("story %q: %w", story.ID, err)
			}
			plaintext = rewritten
			outRel := strings.TrimSuffix(rel, ".encrypted")
			addJob(writeJob{outRel: outRel, copyOnly: true, plaintext: plaintext})
			story.Link = manifest.RewriteRefForDecryption(story.Link)
			story.Encrypted = false
		} else {
			if envelope.IsEnvelope(data) {
				result.Warnings = append(result.Warnings, fmt.Sprintf("story %q: %s is an envelope but not marked encrypted; decrypting", story.ID, story.Link))
				if opts.Passphrase == "" {
					return fmt.Errorf("passphrase is required to decrypt story %s", story.Link)
				}
				plaintext, _, err = envelope.ParseAndDecrypt(opts.Passphrase, data)
				if err != nil {
					return fmt.Errorf("story %q: %w", story.ID, err)
				}
				refs, _ = manifest.CollectMediaRefs(plaintext, kind)
				rewritten, err := manifest.RewriteContent(plaintext, kind, manifest.RewriteDecrypt, manifest.RewriteOptions{})
				if err != nil {
					return err
				}
				plaintext = rewritten
			} else {
				plaintext = data
				refs, _ = manifest.CollectMediaRefs(plaintext, kind)
			}
			addJob(writeJob{outRel: rel, copyOnly: true, plaintext: plaintext})
		}
		for _, ref := range refs {
			decryptAsset("", ref)
		}
		if story.Thumbnail != "" {
			newThumb, _ := decryptAsset(baseDir, story.Thumbnail)
			story.Thumbnail = newThumb
		}
		return nil
	}

	for i := range transformed.Stories {
		if err := decryptStory(&transformed.Stories[i], ""); err != nil {
			return nil, err
		}
	}

	for i := range transformed.Archives {
		entry := &transformed.Archives[i]
		if !manifest.IsLocalRelativeRef(entry.URL) {
			result.Warnings = append(result.Warnings, fmt.Sprintf("archive %q is not a local relative path; skipping", entry.URL))
			continue
		}
		archiveRel, ok := manifest.LocalRefRelPath(entry.URL)
		if !ok {
			result.Warnings = append(result.Warnings, fmt.Sprintf("archive %q: link is not a local relative path; skipping", entry.URL))
			continue
		}
		archiveAbs := filepath.Join(paths.Root, filepath.FromSlash(archiveRel))
		data, err := os.ReadFile(archiveAbs)
		if err != nil {
			return nil, fmt.Errorf("archive %q: %w", entry.URL, err)
		}
		plainArchive := data
		if envelope.IsEnvelope(data) {
			if opts.Passphrase == "" {
				return nil, fmt.Errorf("passphrase is required to decrypt archive %s (use --key-env, --key-file, or --key-stdin)", archiveRel)
			}
			plainArchive, _, err = envelope.ParseAndDecrypt(opts.Passphrase, data)
			if err != nil {
				return nil, fmt.Errorf("archive %q: %w", entry.URL, err)
			}
		}
		archive, err := manifest.ParseArchive(plainArchive)
		if err != nil {
			return nil, fmt.Errorf("archive %q: %w", entry.URL, err)
		}
		baseDir := manifest.ArchiveBaseDir(archiveRel)
		for j := range archive.Stories {
			if err := decryptStory(&archive.Stories[j], baseDir); err != nil {
				return nil, err
			}
		}
		archiveBytes, err := archive.MarshalIndent()
		if err != nil {
			return nil, err
		}
		outArchiveRel := archiveRel
		if strings.HasSuffix(stripQueryPath(outArchiveRel), ".encrypted") {
			outArchiveRel = strings.TrimSuffix(outArchiveRel, ".encrypted")
			entry.URL = manifest.RewriteRefForDecryption(entry.URL)
		}
		addJob(writeJob{outRel: outArchiveRel, copyOnly: true, plaintext: archiveBytes})
	}

	if transformed.Source.Logo != "" {
		newLogo, _ := decryptAsset("", transformed.Source.Logo)
		transformed.Source.Logo = newLogo
	}
	if transformed.Source.Avatar != "" {
		newAvatar, _ := decryptAsset("", transformed.Source.Avatar)
		transformed.Source.Avatar = newAvatar
	}

	manifestBytes, err := transformed.MarshalIndent()
	if err != nil {
		return nil, err
	}
	addJob(writeJob{outRel: "manifest.json", copyOnly: true, plaintext: manifestBytes})

	fileSet := make(map[string]bool)
	for outRel := range jobs {
		fileSet[outRel] = true
	}
	result.Files = sortedUnique(fileSet)
	return &decryptPlan{jobs: jobs, files: result.Files, result: result}, nil
}

// encryptStoryInPlace encrypts a just-added story and its referenced local
// images inside the source directory, rewriting references to .encrypted.
func encryptStoryInPlace(paths Paths, story *manifest.Story, passphrase string, rewriteOpts manifest.RewriteOptions) error {
	if passphrase == "" {
		return fmt.Errorf("passphrase is required for encryption")
	}
	if strings.HasSuffix(stripQueryPath(story.Link), ".encrypted") {
		return nil
	}
	abs, rel, ok := paths.ResolveRef(story.Link)
	if !ok {
		return fmt.Errorf("link %q is not a local relative path", story.Link)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return err
	}
	kind := manifest.ContentKindForPath(rel)
	if kind == "" {
		return fmt.Errorf("unsupported story format %q", story.Link)
	}
	refs, err := manifest.CollectMediaRefs(data, kind)
	if err != nil {
		return err
	}
	rewritten, err := manifest.RewriteContent(data, kind, manifest.RewriteEncrypt, rewriteOpts)
	if err != nil {
		return err
	}

	// Encrypt images first so a failure leaves the plaintext story and
	// manifest entry intact.
	encryptedImages := make(map[string]bool)
	var plaintextImages []string
	encryptImage := func(ref string) (string, error) {
		rel, ok := manifest.LocalRefRelPath(ref)
		if !ok {
			if rewriteOpts.EncryptRemote && manifest.IsRemoteRef(ref) {
				return manifest.RewriteURL(ref, manifest.RewriteEncrypt, rewriteOpts), nil
			}
			return ref, nil
		}
		if strings.HasSuffix(rel, ".encrypted") {
			return ref, nil
		}
		imgAbs := filepath.Join(paths.Root, filepath.FromSlash(rel))
		if encryptedImages[rel] {
			return manifest.RewriteURL(ref, manifest.RewriteEncrypt, rewriteOpts), nil
		}
		imgData, err := os.ReadFile(imgAbs)
		if err != nil {
			return "", fmt.Errorf("referenced image %s: %w", ref, err)
		}
		mediaType := media.MimeTypeForData(rel, imgData)
		if mediaType == "" {
			mediaType = "application/octet-stream"
		}
		encBytes, err := encodeEnvelopeFile(passphrase, imgData, mediaType)
		if err != nil {
			return "", err
		}
		if err := writeFileAtomic(imgAbs+".encrypted", encBytes, 0o644); err != nil {
			return "", err
		}
		encryptedImages[rel] = true
		plaintextImages = append(plaintextImages, imgAbs)
		return manifest.RewriteURL(ref, manifest.RewriteEncrypt, rewriteOpts), nil
	}

	for _, ref := range refs {
		if _, err := encryptImage(ref); err != nil {
			return err
		}
	}
	if story.Thumbnail != "" {
		newThumb, err := encryptImage(story.Thumbnail)
		if err != nil {
			return err
		}
		story.Thumbnail = newThumb
	}

	encBytes, err := encodeEnvelopeFile(passphrase, rewritten, "")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(abs+".encrypted", encBytes, 0o644); err != nil {
		return err
	}
	story.Link = manifest.RewriteURL(story.Link, manifest.RewriteEncrypt, rewriteOpts)
	story.Encrypted = true

	// Remove plaintext copies only after all encrypted files are durable.
	if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, imgAbs := range plaintextImages {
		if err := os.Remove(imgAbs); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
