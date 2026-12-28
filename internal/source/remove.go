package source

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Auchrio/opennews-toolkit/internal/envelope"
	"github.com/Auchrio/opennews-toolkit/internal/manifest"
)

// RemoveOptions configures `onkit remove`.
type RemoveOptions struct {
	DeleteAssets bool
	Force        bool
	DryRun       bool
}

// RemoveResult describes a removal.
type RemoveResult struct {
	ID           string   `json:"id"`
	Title        string   `json:"title,omitempty"`
	RemovedFiles []string `json:"removedFiles,omitempty"`
	SkippedFiles []string `json:"skippedFiles,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
	DryRun       bool     `json:"dryRun,omitempty"`
}

func baseAssetRel(rel string) string {
	return strings.TrimSuffix(rel, ".encrypted")
}

// collectOtherReferences returns local asset paths referenced by stories other
// than skipIdx, including images referenced inside plaintext story content.
func collectOtherReferences(paths Paths, m *manifest.Manifest, skipIdx int) map[string]bool {
	refs := make(map[string]bool)
	for i := range m.Stories {
		if i == skipIdx {
			continue
		}
		s := m.Stories[i]
		if rel, ok := manifest.LocalRefRelPath(s.Link); ok {
			refs[baseAssetRel(rel)] = true
		}
		if s.Thumbnail != "" {
			if rel, ok := manifest.LocalRefRelPath(s.Thumbnail); ok {
				refs[baseAssetRel(rel)] = true
			}
		}
		if s.IsEncrypted() {
			continue
		}
		abs, _, ok := paths.ResolveRef(s.Link)
		if !ok {
			continue
		}
		data, err := os.ReadFile(abs)
		if err != nil {
			continue
		}
		kind := s.ContentKind()
		if kind == "" {
			continue
		}
		mediaRefs, err := manifest.CollectMediaRefs(data, kind)
		if err != nil {
			continue
		}
		for _, ref := range mediaRefs {
			if rel, ok := manifest.LocalRefRelPath(ref); ok {
				refs[baseAssetRel(rel)] = true
			}
		}
	}
	for _, entry := range m.Archives {
		if !manifest.IsLocalRelativeRef(entry.URL) {
			continue
		}
		archiveRel, ok := manifest.LocalRefRelPath(entry.URL)
		if !ok {
			continue
		}
		data, err := os.ReadFile(filepath.Join(paths.Root, filepath.FromSlash(archiveRel)))
		if err != nil || envelope.IsEnvelope(data) {
			continue
		}
		archive, err := manifest.ParseArchive(data)
		if err != nil {
			continue
		}
		baseDir := manifest.ArchiveBaseDir(archiveRel)
		for i := range archive.Stories {
			s := archive.Stories[i]
			rel, ok := manifest.LocalRefRelPathFrom(baseDir, s.Link)
			if !ok {
				continue
			}
			refs[baseAssetRel(rel)] = true
			if s.Thumbnail != "" {
				if thumbRel, ok := manifest.LocalRefRelPathFrom(baseDir, s.Thumbnail); ok {
					refs[baseAssetRel(thumbRel)] = true
				}
			}
			if s.IsEncrypted() {
				continue
			}
			abs := filepath.Join(paths.Root, filepath.FromSlash(rel))
			storyData, err := os.ReadFile(abs)
			if err != nil {
				continue
			}
			kind := s.ContentKind()
			if kind == "" {
				continue
			}
			mediaRefs, err := manifest.CollectMediaRefs(storyData, kind)
			if err != nil {
				continue
			}
			for _, ref := range mediaRefs {
				if mediaRel, ok := manifest.LocalRefRelPath(ref); ok {
					refs[baseAssetRel(mediaRel)] = true
				}
			}
		}
	}
	return refs
}

// Remove removes a story by ID, exact sourceUrl, or canonical sourceUrl.
func Remove(paths Paths, query string, opts RemoveOptions) (*RemoveResult, error) {
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("story id or URL is required")
	}
	if !opts.DryRun {
		lock, err := AcquireLock(paths.Root)
		if err != nil {
			return nil, err
		}
		defer lock.Unlock()
	}

	m, err := paths.LoadManifest()
	if err != nil {
		return nil, err
	}
	idx := m.FindByIDOrURL(query)
	if idx < 0 {
		return nil, fmt.Errorf("story not found: %q", query)
	}
	story := m.Stories[idx]
	result := &RemoveResult{ID: story.ID, Title: story.Title, DryRun: opts.DryRun}

	remaining := make([]manifest.Story, 0, len(m.Stories)-1)
	remaining = append(remaining, m.Stories[:idx]...)
	remaining = append(remaining, m.Stories[idx+1:]...)

	if opts.DeleteAssets {
		otherRefs := collectOtherReferences(paths, m, idx)
		type assetCandidate struct {
			ref string
			rel string
		}
		var assets []assetCandidate
		seen := make(map[string]bool)
		addAsset := func(ref string) {
			if strings.TrimSpace(ref) == "" {
				return
			}
			rel, ok := manifest.LocalRefRelPath(ref)
			if !ok {
				return
			}
			if seen[rel] {
				return
			}
			seen[rel] = true
			assets = append(assets, assetCandidate{ref: ref, rel: rel})
		}
		addAsset(story.Link)
		addAsset(story.Thumbnail)

		for _, asset := range assets {
			abs := filepath.Join(paths.Root, filepath.FromSlash(asset.rel))
			if !pathWithinRoot(paths.Root, abs) {
				result.Warnings = append(result.Warnings, fmt.Sprintf("refused to delete %s: outside source root", asset.ref))
				result.SkippedFiles = append(result.SkippedFiles, asset.rel)
				continue
			}
			if _, err := os.Stat(abs); err != nil {
				if os.IsNotExist(err) {
					continue
				}
				return nil, err
			}
			if otherRefs[baseAssetRel(asset.rel)] && !opts.Force {
				msg := fmt.Sprintf("skipped shared asset %s (still referenced by another story; use --force to delete)", asset.rel)
				result.Warnings = append(result.Warnings, msg)
				result.SkippedFiles = append(result.SkippedFiles, asset.rel)
				continue
			}
			result.RemovedFiles = append(result.RemovedFiles, asset.rel)
		}
	}

	if opts.DryRun {
		return result, nil
	}

	m.Stories = remaining
	if err := paths.SaveManifest(m); err != nil {
		return nil, err
	}
	for _, rel := range result.RemovedFiles {
		abs := filepath.Join(paths.Root, filepath.FromSlash(rel))
		if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("remove %s: %w", rel, err)
		}
	}
	return result, nil
}
