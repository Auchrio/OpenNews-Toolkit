package source

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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
// Deep decrypts and validates every envelope.
func Validate(paths Paths, opts ValidateOptions) (*ValidateResult, error) {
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

	for i := range m.Stories {
		s := &m.Stories[i]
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
			if abs, rel, ok := paths.ResolveRef(s.Link); ok {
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
			if abs, rel, ok := paths.ResolveRef(s.Thumbnail); ok {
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
			continue
		}
		data, err := os.ReadFile(storyAbs)
		if err != nil {
			continue // existence already reported
		}
		kind := manifest.ContentKindForPath(s.Link)

		if s.IsEncrypted() {
			if !envelope.IsEnvelope(data) {
				addErr("not-an-envelope", sid, storyRel, "encrypted story file is not an opennews-aes-gcm-v1 envelope")
				continue
			}
			plain, env, code, msg := checkEnvelopeBytes(opts.Passphrase, data)
			if code != "" {
				addErr(code, sid, storyRel, msg)
				continue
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
			continue
		}

		// Not marked encrypted.
		if envelope.IsEnvelope(data) {
			addWarn("file-is-envelope", sid, storyRel, "story file contains an encrypted envelope but is not marked encrypted")
			if opts.Passphrase == "" {
				continue
			}
			plain, env, code, msg := checkEnvelopeBytes(opts.Passphrase, data)
			if code != "" {
				addErr(code, sid, storyRel, msg)
				continue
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
