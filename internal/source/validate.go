package source

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Auchrio/opennews-toolkit/internal/collection"
	"github.com/Auchrio/opennews-toolkit/internal/envelope"
	"github.com/Auchrio/opennews-toolkit/internal/manifest"
	"github.com/Auchrio/opennews-toolkit/internal/media"
	"github.com/Auchrio/opennews-toolkit/internal/metadata"
)

// ValidateOptions configures `onkit validate`.
type ValidateOptions struct {
	Deep       bool
	Passphrase string
}

// ValidationIssue is one validation error or warning.
type ValidationIssue struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	StoryID  string `json:"storyId,omitempty"`
	Path     string `json:"path,omitempty"`
	Message  string `json:"message"`
}

// ValidateResult is the outcome of validation. OK is false when Errors is
// non-empty.
type ValidateResult struct {
	OK                bool              `json:"ok"`
	Errors            []ValidationIssue `json:"errors,omitempty"`
	Warnings          []ValidationIssue `json:"warnings,omitempty"`
	ManifestEncrypted bool              `json:"manifestEncrypted,omitempty"`
	Stories           int               `json:"stories"`
	Archives          int               `json:"archives,omitempty"`
	Sources           int               `json:"sources,omitempty"`
}

func checkEnvelopeBytes(passphrase string, data []byte) ([]byte, *envelope.Envelope, string, string) {
	env, err := envelope.Parse(data)
	if err != nil {
		return nil, nil, "not-an-envelope", "not a valid opennews-aes-gcm-v1 envelope: " + err.Error()
	}
	if err := env.Validate(); err != nil {
		return nil, env, "invalid-envelope", err.Error()
	}
	if passphrase == "" {
		return nil, env, "missing-passphrase", "passphrase is required to decrypt this envelope"
	}
	plain, err := envelope.Decrypt(passphrase, env)
	if err != nil {
		if errors.Is(err, envelope.ErrInvalidEnvelope) {
			return nil, env, "invalid-envelope", err.Error()
		}
		return nil, env, "decryption-failed", "GCM authentication failed (wrong passphrase or corrupted ciphertext)"
	}
	return plain, env, "", ""
}

// Validate checks manifest structure, references, encrypted flags, and with
// Deep decrypts and validates every envelope. When paths.Root is a hub or
// multi-source collection, every sub-source and the hub manifest are validated.
func Validate(paths Paths, opts ValidateOptions) (*ValidateResult, error) {
	layout, err := collection.Discover(paths.Root)
	if err == nil && layout.Multi {
		return validateCollection(layout, opts)
	}
	return validateSource(paths, opts)
}

func validateCollection(layout *collection.Layout, opts ValidateOptions) (*ValidateResult, error) {
	type sourceUnit struct {
		name  string
		paths Paths
	}
	var units []sourceUnit
	if layout.Hub {
		units = append(units, sourceUnit{
			name:  "",
			paths: Paths{Root: layout.Root, ManifestPath: filepath.Join(layout.Root, "manifest.json")},
		})
	}
	for _, name := range layout.Names {
		dir := filepath.Join(layout.Root, name)
		units = append(units, sourceUnit{
			name:  name,
			paths: Paths{Root: dir, ManifestPath: filepath.Join(dir, "manifest.json")},
		})
	}
	res := &ValidateResult{OK: true, Sources: len(units)}
	prefixIssues := func(name string, issues []ValidationIssue) []ValidationIssue {
		if name == "" {
			return issues
		}
		for i := range issues {
			if issues[i].Path != "" {
				issues[i].Path = name + "/" + issues[i].Path
			} else {
				issues[i].Path = name + "/manifest.json"
			}
		}
		return issues
	}
	for _, unit := range units {
		sub, err := validateSource(unit.paths, opts)
		if err != nil {
			return nil, fmt.Errorf("source %q: %w", unit.name, err)
		}
		res.OK = res.OK && sub.OK
		res.Errors = append(res.Errors, prefixIssues(unit.name, sub.Errors)...)
		res.Warnings = append(res.Warnings, prefixIssues(unit.name, sub.Warnings)...)
		res.ManifestEncrypted = res.ManifestEncrypted || sub.ManifestEncrypted
		res.Stories += sub.Stories
		res.Archives += sub.Archives
	}
	return res, nil
}

func validateSource(paths Paths, opts ValidateOptions) (*ValidateResult, error) {
	res := &ValidateResult{OK: true}
	addErr := func(code, storyID, p, msg string) {
		res.Errors = append(res.Errors, ValidationIssue{Severity: "error", Code: code, StoryID: storyID, Path: p, Message: msg})
		res.OK = false
	}
	addWarn := func(code, storyID, p, msg string) {
		res.Warnings = append(res.Warnings, ValidationIssue{Severity: "warning", Code: code, StoryID: storyID, Path: p, Message: msg})
	}

	raw, err := os.ReadFile(paths.ManifestPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("manifest not found at %s", paths.ManifestPath)
		}
		return nil, err
	}

	var m *manifest.Manifest
	if envelope.IsEnvelope(raw) {
		res.ManifestEncrypted = true
		env, perr := envelope.Parse(raw)
		if perr != nil {
			addErr("invalid-manifest-envelope", "", "manifest.json", perr.Error())
		} else {
			if verr := env.Validate(); verr != nil {
				addErr("invalid-manifest-envelope", "", "manifest.json", verr.Error())
			}
			if env.MediaType != "" {
				addWarn("unexpected-media-type", "", "manifest.json", "encrypted manifest envelope should omit mediaType")
			}
			if opts.Passphrase == "" {
				addErr("missing-passphrase", "", "manifest.json", "manifest.json is encrypted; provide a passphrase to validate it")
			} else if env.Validate() == nil {
				plain, derr := envelope.Decrypt(opts.Passphrase, env)
				if derr != nil {
					addErr("manifest-decryption-failed", "", "manifest.json", derr.Error())
				} else if parsed, merr := manifest.Parse(plain); merr != nil {
					addErr("invalid-manifest", "", "manifest.json", merr.Error())
				} else {
					m = parsed
				}
			}
		}
	} else {
		parsed, merr := manifest.Parse(raw)
		if merr != nil {
			addErr("invalid-manifest", "", "manifest.json", merr.Error())
		} else {
			m = parsed
		}
	}
	if m == nil {
		return res, nil
	}
	res.Stories = len(m.Stories)

	seenIDs := make(map[string]bool)
	seenURLs := make(map[string]string)
	seenTitleDate := make(map[string]string)
	checkedAssets := make(map[string]bool)

	validateAsset := func(rel, storyID string, requireImage bool) {
		if checkedAssets[rel] {
			return
		}
		checkedAssets[rel] = true
		abs := filepath.Join(paths.Root, filepath.FromSlash(rel))
		data, err := os.ReadFile(abs)
		if err != nil {
			if os.IsNotExist(err) {
				addErr("missing-encrypted-image", storyID, rel, fmt.Sprintf("encrypted image %s does not exist", rel))
			} else {
				addErr("read-encrypted-image", storyID, rel, err.Error())
			}
			return
		}
		if !envelope.IsEnvelope(data) {
			addErr("not-an-envelope", storyID, rel, fmt.Sprintf("%s is not an opennews-aes-gcm-v1 envelope", rel))
			return
		}
		plain, env, code, msg := checkEnvelopeBytes(opts.Passphrase, data)
		if code != "" {
			addErr(code, storyID, rel, msg)
			return
		}
		_ = plain
		if requireImage {
			if env.MediaType == "" {
				addErr("missing-media-type", storyID, rel, fmt.Sprintf("encrypted image %s is missing mediaType", rel))
				return
			}
			if !media.IsImageMime(env.MediaType) {
				addErr("invalid-media-type", storyID, rel, fmt.Sprintf("encrypted image %s has non-image mediaType %q", rel, env.MediaType))
			}
		}
	}

	validateStory := func(s *manifest.Story, baseDir string) {
		resolveRef := func(ref string) (string, string, bool) {
			rel, ok := manifest.LocalRefRelPathFrom(baseDir, ref)
			if !ok {
				return "", "", false
			}
			return filepath.Join(paths.Root, filepath.FromSlash(rel)), rel, true
		}
		sid := s.ID
		if sid == "" {
			addErr("missing-id", "", s.Link, "story is missing id")
		} else if seenIDs[sid] {
			addErr("duplicate-id", sid, s.Link, fmt.Sprintf("duplicate story id %q", sid))
		} else {
			seenIDs[sid] = true
		}
		if s.Title == "" {
			addErr("missing-title", sid, s.Link, "story is missing title")
		}
		if s.Link == "" {
			addErr("missing-link", sid, "", "story is missing link")
		}
		if canonical := manifest.CanonicalStoryURL(s.SourceURL); canonical != "" {
			if prev, ok := seenURLs[canonical]; ok {
				addWarn("duplicate-source-url", sid, s.Link, fmt.Sprintf("duplicate sourceUrl (matches story %s)", prev))
			} else {
				seenURLs[canonical] = sid
			}
		}
		if key := s.TitleDateKey(); key != "" {
			if prev, ok := seenTitleDate[key]; ok {
				addWarn("duplicate-title-date", sid, s.Link, fmt.Sprintf("duplicate title+date (matches story %s)", prev))
			} else {
				seenTitleDate[key] = sid
			}
		}

		linkBase := stripQueryPath(s.Link)
		linkEncrypted := strings.HasSuffix(linkBase, ".encrypted")
		if s.Encrypted && !linkEncrypted && s.Link != "" {
			addErr("encrypted-flag-mismatch", sid, s.Link, "encrypted is true but link does not end in .encrypted")
		}
		if !s.Encrypted && linkEncrypted {
			addWarn("encrypted-flag-missing", sid, s.Link, "link ends in .encrypted but encrypted is not set to true")
		}

		var storyAbs, storyRel string
		if s.Link != "" {
			if abs, rel, ok := resolveRef(s.Link); ok {
				storyAbs, storyRel = abs, rel
				if _, err := os.Stat(abs); err != nil {
					if os.IsNotExist(err) {
						addErr("missing-story-file", sid, rel, fmt.Sprintf("story file %s does not exist", rel))
					} else {
						addErr("read-story-file", sid, rel, err.Error())
					}
				}
			} else if manifest.IsRemoteRef(s.Link) {
				addWarn("non-local-link", sid, s.Link, "story link is not a local relative path; existence not checked")
			} else {
				addErr("invalid-link", sid, s.Link, "story link must be a local relative path under the source root")
			}
		}

		var thumbRel string
		if s.Thumbnail != "" {
			if abs, rel, ok := resolveRef(s.Thumbnail); ok {
				thumbRel = rel
				if _, err := os.Stat(abs); err != nil {
					if os.IsNotExist(err) {
						addErr("missing-thumbnail-file", sid, rel, fmt.Sprintf("thumbnail %s does not exist", rel))
					} else {
						addErr("read-thumbnail-file", sid, rel, err.Error())
					}
				}
				if s.IsEncrypted() && !strings.HasSuffix(stripQueryPath(rel), ".encrypted") {
					addWarn("thumbnail-not-encrypted", sid, rel, "story is encrypted but thumbnail is not an .encrypted asset")
				}
			} else if !manifest.IsRemoteRef(s.Thumbnail) && !metadata.IsDataURI(s.Thumbnail) && !strings.HasPrefix(s.Thumbnail, "/") {
				addWarn("invalid-thumbnail", sid, s.Thumbnail, "thumbnail is not a local relative path")
			}
		}

		if !opts.Deep || storyAbs == "" {
			return
		}
		data, err := os.ReadFile(storyAbs)
		if err != nil {
			return // existence already reported
		}
		kind := s.ContentKind()

		if s.IsEncrypted() {
			if !envelope.IsEnvelope(data) {
				addErr("not-an-envelope", sid, storyRel, "encrypted story file is not an opennews-aes-gcm-v1 envelope")
				return
			}
			plain, env, code, msg := checkEnvelopeBytes(opts.Passphrase, data)
			if code != "" {
				addErr(code, sid, storyRel, msg)
				return
			}
			if env.MediaType != "" {
				addWarn("unexpected-media-type", sid, storyRel, "text story envelope should omit mediaType")
			}
			refs, err := manifest.CollectMediaRefs(plain, kind)
			if err != nil {
				addErr("parse-story", sid, storyRel, err.Error())
			}
			for _, ref := range refs {
				rel, ok := manifest.LocalRefRelPath(ref)
				if !ok {
					continue
				}
				if !strings.HasSuffix(stripQueryPath(rel), ".encrypted") {
					addErr("unencrypted-image-ref", sid, rel, fmt.Sprintf("encrypted story references plaintext image %s", ref))
					continue
				}
				validateAsset(rel, sid, true)
			}
			if thumbRel != "" && strings.HasSuffix(stripQueryPath(thumbRel), ".encrypted") {
				validateAsset(thumbRel, sid, true)
			}
			return
		}

		// Not marked encrypted.
		if envelope.IsEnvelope(data) {
			addWarn("file-is-envelope", sid, storyRel, "story file contains an encrypted envelope but is not marked encrypted")
			if opts.Passphrase == "" {
				return
			}
			plain, env, code, msg := checkEnvelopeBytes(opts.Passphrase, data)
			if code != "" {
				addErr(code, sid, storyRel, msg)
				return
			}
			if env.MediaType != "" {
				addWarn("unexpected-media-type", sid, storyRel, "text story envelope should omit mediaType")
			}
			refs, err := manifest.CollectMediaRefs(plain, kind)
			if err == nil {
				for _, ref := range refs {
					if rel, ok := manifest.LocalRefRelPath(ref); ok && strings.HasSuffix(stripQueryPath(rel), ".encrypted") {
						validateAsset(rel, sid, true)
					}
				}
			}
		} else {
			refs, err := manifest.CollectMediaRefs(data, kind)
			if err != nil {
				addErr("parse-story", sid, storyRel, err.Error())
			}
			for _, ref := range refs {
				if rel, ok := manifest.LocalRefRelPath(ref); ok && strings.HasSuffix(stripQueryPath(rel), ".encrypted") {
					validateAsset(rel, sid, true)
				}
			}
		}
		if thumbRel != "" && strings.HasSuffix(stripQueryPath(thumbRel), ".encrypted") {
			validateAsset(thumbRel, sid, true)
		}
	}

	for i := range m.Stories {
		validateStory(&m.Stories[i], "")
	}

	for i := range m.Archives {
		entry := m.Archives[i]
		if !manifest.IsLocalRelativeRef(entry.URL) {
			if manifest.IsRemoteRef(entry.URL) {
				addWarn("non-local-archive", "", entry.URL, "archive is not a local relative path; existence not checked")
			} else {
				addErr("invalid-archive", "", entry.URL, "archive must be a local relative path under the source root")
			}
			continue
		}
		archiveRel, ok := manifest.LocalRefRelPath(entry.URL)
		if !ok {
			addErr("invalid-archive", "", entry.URL, "archive must be a local relative path under the source root")
			continue
		}
		archiveAbs := filepath.Join(paths.Root, filepath.FromSlash(archiveRel))
		data, err := os.ReadFile(archiveAbs)
		if err != nil {
			if os.IsNotExist(err) {
				addErr("missing-archive-file", "", archiveRel, fmt.Sprintf("archive file %s does not exist", archiveRel))
			} else {
				addErr("read-archive-file", "", archiveRel, err.Error())
			}
			continue
		}
		plainArchive := data
		if envelope.IsEnvelope(data) {
			env, perr := envelope.Parse(data)
			if perr != nil {
				addErr("invalid-archive-envelope", "", archiveRel, perr.Error())
				continue
			}
			if verr := env.Validate(); verr != nil {
				addErr("invalid-archive-envelope", "", archiveRel, verr.Error())
				continue
			}
			if env.MediaType != "" {
				addWarn("unexpected-media-type", "", archiveRel, "encrypted archive envelope should omit mediaType")
			}
			if opts.Passphrase == "" {
				if opts.Deep {
					addErr("missing-passphrase", "", archiveRel, "archive is encrypted; provide a passphrase to validate it")
				} else {
					addWarn("missing-passphrase", "", archiveRel, "archive is encrypted; provide a passphrase to validate its stories")
				}
				continue
			}
			decrypted, derr := envelope.Decrypt(opts.Passphrase, env)
			if derr != nil {
				addErr("archive-decryption-failed", "", archiveRel, derr.Error())
				continue
			}
			plainArchive = decrypted
		}
		archive, aerr := manifest.ParseArchive(plainArchive)
		if aerr != nil {
			addErr("invalid-archive", "", archiveRel, aerr.Error())
			continue
		}
		res.Archives++
		baseDir := manifest.ArchiveBaseDir(archiveRel)
		for j := range archive.Stories {
			validateStory(&archive.Stories[j], baseDir)
			res.Stories++
		}
	}

	// Source logo/avatar existence (warning only).
	for field, ref := range map[string]string{"logo": m.Source.Logo, "avatar": m.Source.Avatar} {
		if ref == "" || !manifest.IsLocalRelativeRef(ref) {
			continue
		}
		if _, rel, ok := paths.ResolveRef(ref); ok {
			if _, err := os.Stat(filepath.Join(paths.Root, filepath.FromSlash(rel))); os.IsNotExist(err) {
				addWarn("missing-source-asset", "", rel, fmt.Sprintf("source.%s %s does not exist", field, rel))
			}
		}
	}
	// Deep-validate encrypted source assets even when there are no stories.
	if opts.Deep {
		for _, ref := range []string{m.Source.Logo, m.Source.Avatar} {
			if rel, ok := manifest.LocalRefRelPath(ref); ok && strings.HasSuffix(stripQueryPath(rel), ".encrypted") {
				validateAsset(rel, "", true)
			}
		}
	}

	return res, nil
}
