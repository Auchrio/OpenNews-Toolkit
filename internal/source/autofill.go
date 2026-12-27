package source

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Auchrio/opennews-toolkit/internal/envelope"
	"github.com/Auchrio/opennews-toolkit/internal/manifest"
	"github.com/Auchrio/opennews-toolkit/internal/metadata"
)

// AutofillOptions configures `onkit autofill`.
type AutofillOptions struct {
	Recursive             bool
	Overwrite             bool
	DryRun                bool
	MaxPreview            int
	FetchRemoteThumbnails bool
}

// AutofillItem reports metadata filling for one manifest story.
type AutofillItem struct {
	ID      string              `json:"id,omitempty"`
	Link    string              `json:"link"`
	Report  metadata.FillReport `json:"report"`
	Changed bool                `json:"changed"`
	Note    string              `json:"note,omitempty"`
	Error   string              `json:"error,omitempty"`
}

// DiscoveredFile is a loose story file not listed in the manifest.
type DiscoveredFile struct {
	File   string          `json:"file"`
	Result metadata.Result `json:"result"`
}

// AutofillResult summarizes an autofill run.
type AutofillResult struct {
	Items      []AutofillItem   `json:"items"`
	Discovered []DiscoveredFile `json:"discovered,omitempty"`
	Changed    bool             `json:"changed"`
	DryRun     bool             `json:"dryRun,omitempty"`
}

func storyMetadataEqual(a, b manifest.Story) bool {
	return a.Title == b.Title &&
		a.Author == b.Author &&
		a.Preview == b.Preview &&
		a.PublishedAt == b.PublishedAt &&
		a.Thumbnail == b.Thumbnail &&
		a.SourceURL == b.SourceURL &&
		a.Link == b.Link &&
		a.Encrypted == b.Encrypted
}

func discoverLooseFiles(paths Paths, m *manifest.Manifest, recursive bool, opts AutofillOptions) []DiscoveredFile {
	manifestRels := make(map[string]bool)
	for _, s := range m.Stories {
		if rel, ok := manifest.LocalRefRelPath(s.Link); ok {
			manifestRels[baseAssetRel(rel)] = true
		}
	}
	var out []DiscoveredFile
	err := filepath.WalkDir(paths.Root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p == paths.Root {
				return nil
			}
			name := d.Name()
			if strings.HasPrefix(name, ".") || name == "images" || (!recursive && p != paths.Root) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || isIgnoredStoryFileName(d.Name()) {
			return nil
		}
		rel, relErr := filepath.Rel(paths.Root, p)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if manifestRels[rel] || manifestRels[strings.TrimSuffix(rel, ".encrypted")] {
			return nil
		}
		extracted, extErr := metadata.ExtractFile(p, metadata.Options{
			MaxPreview:            opts.MaxPreview,
			FetchRemoteThumbnails: opts.FetchRemoteThumbnails,
		})
		if extErr != nil {
			return nil
		}
		out = append(out, DiscoveredFile{File: rel, Result: extracted})
		return nil
	})
	if err != nil {
		return out
	}
	return out
}

// Autofill fills missing metadata for stories listed in the manifest and
// reports loose story files found in the folder.
func Autofill(paths Paths, opts AutofillOptions) (*AutofillResult, error) {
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
	result := &AutofillResult{DryRun: opts.DryRun, Items: make([]AutofillItem, 0, len(m.Stories))}

	for i := range m.Stories {
		story := m.Stories[i]
		item := AutofillItem{ID: story.ID, Link: story.Link}
		if story.Link == "" {
			item.Error = "story has no link"
			result.Items = append(result.Items, item)
			continue
		}
		kind := manifest.ContentKindForPath(story.Link)
		if kind == "" {
			item.Error = fmt.Sprintf("unsupported story format %q", story.Link)
			result.Items = append(result.Items, item)
			continue
		}
		abs, rel, ok := paths.ResolveRef(story.Link)
		if !ok {
			item.Error = "link is not a local relative path"
			result.Items = append(result.Items, item)
			continue
		}
		data, readErr := os.ReadFile(abs)
		if readErr != nil {
			item.Error = readErr.Error()
			result.Items = append(result.Items, item)
			continue
		}
		if story.IsEncrypted() || envelope.IsEnvelope(data) {
			item.Note = "skipped: encrypted story"
			result.Items = append(result.Items, item)
			continue
		}

		extracted, extErr := metadata.ExtractFile(abs, metadata.Options{
			MaxPreview:            opts.MaxPreview,
			FetchRemoteThumbnails: opts.FetchRemoteThumbnails,
		})
		if extErr != nil {
			item.Error = extErr.Error()
			result.Items = append(result.Items, item)
			continue
		}
		sidecar, scErr := metadata.LoadSidecar(abs)
		if scErr != nil {
			item.Error = scErr.Error()
			result.Items = append(result.Items, item)
			continue
		}

		idForImage := story.ID
		if idForImage == "" {
			idForImage = IDForPath(rel)
		}
		if extracted.ThumbnailURI != "" && metadata.IsDataURI(extracted.ThumbnailURI) {
			if opts.DryRun {
				if planned, ok := metadata.PlannedDataURIPath(idForImage, extracted.ThumbnailURI); ok {
					extracted.ThumbnailURI = planned
				} else {
					extracted.ThumbnailURI = ""
				}
			} else {
				savedPath, _, saved, saveErr := metadata.SaveDataURIImage(paths.Root, idForImage, extracted.ThumbnailURI)
				if saveErr == nil && saved {
					extracted.ThumbnailURI = savedPath
				} else {
					extracted.ThumbnailURI = ""
				}
			}
		}

		merged, report, mergeErr := metadata.MergeStory(story, extracted, sidecar, metadata.Overrides{}, metadata.MergeOptions{
			Overwrite: opts.Overwrite,
		})
		if mergeErr != nil {
			item.Error = mergeErr.Error()
			result.Items = append(result.Items, item)
			continue
		}
		if merged.PublishedAt == "" && merged.SourceURL != "" {
			if d := metadata.DateFromURL(merged.SourceURL); d != "" {
				merged.PublishedAt = d
			}
		}
		merged.ID = story.ID
		merged.Link = story.Link
		merged.Encrypted = story.Encrypted
		item.Report = report
		if !storyMetadataEqual(story, merged) {
			item.Changed = true
			result.Changed = true
			m.Stories[i] = merged
		}
		result.Items = append(result.Items, item)
	}

	result.Discovered = discoverLooseFiles(paths, m, opts.Recursive, opts)
	if result.Changed && !opts.DryRun {
		if err := paths.SaveManifest(m); err != nil {
			return nil, err
		}
	}
	return result, nil
}
