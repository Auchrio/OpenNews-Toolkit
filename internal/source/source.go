package source

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Auchrio/opennews-toolkit/internal/collection"
	"github.com/Auchrio/opennews-toolkit/internal/envelope"
	"github.com/Auchrio/opennews-toolkit/internal/manifest"
	"github.com/Auchrio/opennews-toolkit/internal/metadata"
)

// InitOptions configures source initialization.
type InitOptions struct {
	Title        string
	Description  string
	Author       string
	ManifestPath string
	Force        bool
}

// Init creates a source directory with an empty manifest, stories/, and
// images/. It returns the manifest path.
func Init(dir string, opts InitOptions) (string, error) {
	root := dir
	if strings.TrimSpace(root) == "" {
		root = "."
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	manifestPath := filepath.Join(absRoot, "manifest.json")
	if strings.TrimSpace(opts.ManifestPath) != "" {
		if filepath.IsAbs(opts.ManifestPath) {
			manifestPath = opts.ManifestPath
		} else {
			manifestPath = filepath.Join(absRoot, opts.ManifestPath)
		}
	}
	if _, err := os.Stat(manifestPath); err == nil && !opts.Force {
		return "", fmt.Errorf("manifest already exists at %s (use --force to recreate)", manifestPath)
	}
	if err := os.MkdirAll(filepath.Join(absRoot, "stories"), 0o755); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(absRoot, "images"), 0o755); err != nil {
		return "", err
	}
	m := &manifest.Manifest{
		Source: manifest.Source{
			Title:       strings.TrimSpace(opts.Title),
			Description: strings.TrimSpace(opts.Description),
			Author:      strings.TrimSpace(opts.Author),
		},
		Stories: []manifest.Story{},
	}
	if err := manifest.SaveAtomic(manifestPath, m); err != nil {
		return "", err
	}
	return manifestPath, nil
}

// ListResult is a compact list view of a source.
type ListResult struct {
	Stories []ListRow `json:"stories"`
}

// ListRow is one row of `onkit list`.
type ListRow struct {
	Source    string `json:"source,omitempty"`
	ID        string `json:"id"`
	Format    string `json:"format"`
	Encrypted bool   `json:"encrypted"`
	Published string `json:"published,omitempty"`
	Title     string `json:"title"`
}

// List returns the stories in the manifest (and plaintext archives) as compact
// rows. For a hub or multi-source collection, every source is listed.
func List(paths Paths) (*ListResult, error) {
	layout, err := collection.Discover(paths.Root)
	if err == nil && layout.Multi {
		res := &ListResult{Stories: make([]ListRow, 0)}
		if layout.Hub {
			rows, err := listSource(Paths{Root: layout.Root, ManifestPath: filepath.Join(layout.Root, "manifest.json")})
			if err != nil {
				return nil, err
			}
			res.Stories = append(res.Stories, rows...)
		}
		for _, name := range layout.Names {
			dir := filepath.Join(layout.Root, name)
			rows, err := listSource(Paths{Root: dir, ManifestPath: filepath.Join(dir, "manifest.json")})
			if err != nil {
				return nil, fmt.Errorf("source %q: %w", name, err)
			}
			for i := range rows {
				rows[i].Source = name
			}
			res.Stories = append(res.Stories, rows...)
		}
		return res, nil
	}
	rows, err := listSource(paths)
	if err != nil {
		return nil, err
	}
	return &ListResult{Stories: rows}, nil
}

func listSource(paths Paths) ([]ListRow, error) {
	m, err := paths.LoadManifest()
	if err != nil {
		return nil, err
	}
	rows := make([]ListRow, 0, len(m.Stories))
	appendRows := func(stories []manifest.Story) {
		for _, s := range stories {
			rows = append(rows, ListRow{
				ID:        s.ID,
				Format:    s.LinkFormat(),
				Encrypted: s.IsEncrypted(),
				Published: s.PublishedAt,
				Title:     s.Title,
			})
		}
	}
	appendRows(m.Stories)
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
		appendRows(archive.Stories)
	}
	return rows, nil
}

// writeFileAtomic writes data to dst via a temp file in the same directory.
func writeFileAtomic(dst string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".onkit-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func normalizeExt(path string) (string, manifest.ContentKind, error) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".html", ".htm":
		return strings.TrimPrefix(ext, "."), manifest.KindHTML, nil
	case ".md", ".markdown":
		return strings.TrimPrefix(ext, "."), manifest.KindMarkdown, nil
	default:
		return "", "", fmt.Errorf("unsupported story format %q (expected .html, .htm, .md, or .markdown)", filepath.Ext(path))
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func normalizeOnDuplicate(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "":
		return "skip", nil
	case "skip":
		return "skip", nil
	case "replace":
		return "replace", nil
	case "error":
		return "error", nil
	default:
		return "", fmt.Errorf("invalid --on-duplicate %q (expected skip, replace, or error)", value)
	}
}

type analyzeResult struct {
	sidecar   *metadata.Sidecar
	extracted metadata.Result
}

func analyzeStoryFile(path string, maxPreview int, fetchRemote bool, autofill bool) (*analyzeResult, error) {
	sidecar, err := metadata.LoadSidecar(path)
	if err != nil {
		return nil, err
	}
	res := &analyzeResult{sidecar: sidecar}
	if autofill {
		extracted, err := metadata.ExtractFile(path, metadata.Options{
			MaxPreview:            maxPreview,
			FetchRemoteThumbnails: fetchRemote,
		})
		if err != nil {
			return nil, err
		}
		res.extracted = extracted
	}
	return res, nil
}

type prepareParams struct {
	paths     Paths
	id        string
	link      string
	existing  manifest.Story
	overwrite bool
	dryRun    bool
	extracted metadata.Result
	sidecar   *metadata.Sidecar
	overrides metadata.Overrides
}

func sidecarValue(sc *metadata.Sidecar, field string) string {
	if sc == nil {
		return ""
	}
	switch field {
	case "title":
		return sc.Title
	case "author":
		return sc.Author
	case "preview":
		return sc.Preview
	case "publishedAt":
		return sc.PublishedAt
	case "thumbnail":
		return sc.Thumbnail
	case "sourceUrl":
		return sc.SourceURL
	}
	return ""
}

// prepareStory resolves thumbnail data URIs and merges metadata into a story.
func prepareStory(p prepareParams) (manifest.Story, metadata.FillReport, error) {
	story := p.existing
	story.ID = p.id
	story.Link = p.link

	extracted := p.extracted
	overrides := p.overrides

	resolveThumbnail := func(raw string, explicit bool) (string, error) {
		if !metadata.IsDataURI(raw) {
			return raw, nil
		}
		if p.dryRun {
			if planned, ok := metadata.PlannedDataURIPath(p.id, raw); ok {
				return planned, nil
			}
			if explicit {
				return "", fmt.Errorf("invalid image data URI for thumbnail")
			}
			return "", nil
		}
		rel, _, saved, err := metadata.SaveDataURIImage(p.paths.Root, p.id, raw)
		if err != nil {
			if explicit {
				return "", err
			}
			return "", nil
		}
		if !saved {
			return raw, nil
		}
		return rel, nil
	}

	var err error
	if overrides.Thumbnail, err = resolveThumbnail(overrides.Thumbnail, true); err != nil {
		return story, metadata.FillReport{}, err
	}
	if p.sidecar != nil {
		if p.sidecar.Thumbnail, err = resolveThumbnail(p.sidecar.Thumbnail, true); err != nil {
			return story, metadata.FillReport{}, err
		}
	}
	if extracted.ThumbnailURI != "" {
		if extracted.ThumbnailURI, err = resolveThumbnail(extracted.ThumbnailURI, false); err != nil {
			return story, metadata.FillReport{}, err
		}
	}

	story, report, err := metadata.MergeStory(story, extracted, p.sidecar, overrides, metadata.MergeOptions{
		Overwrite: p.overwrite,
	})
	if err != nil {
		return story, report, err
	}
	if story.PublishedAt == "" && story.SourceURL != "" {
		if d := metadata.DateFromURL(story.SourceURL); d != "" {
			story.PublishedAt = d
		}
	}
	story.ID = p.id
	story.Link = p.link
	return story, report, nil
}

// AddOptions configures `onkit add`.
type AddOptions struct {
	SourceURL             string
	ID                    string
	Title                 string
	Author                string
	Preview               string
	PublishedAt           string
	Thumbnail             string
	OnDuplicate           string
	NoAutofill            bool
	MaxPreview            int
	FetchRemoteThumbnails bool
	Overwrite             bool
	DryRun                bool
}

// AddResult describes the outcome of adding one story.
type AddResult struct {
	Action    string              `json:"action"`
	ID        string              `json:"id,omitempty"`
	Duplicate string              `json:"duplicate,omitempty"`
	Story     *manifest.Story     `json:"story,omitempty"`
	Fill      metadata.FillReport `json:"fill,omitempty"`
	Path      string              `json:"path,omitempty"`
	DryRun    bool                `json:"dryRun,omitempty"`
	Message   string              `json:"message,omitempty"`
}

func relativeForID(root, abs string) string {
	if rel, err := filepath.Rel(root, abs); err == nil {
		rel = filepath.ToSlash(rel)
		if rel != ".." && !strings.HasPrefix(rel, "../") {
			return rel
		}
	}
	return filepath.Base(abs)
}

// Add adds one story file to the source and updates the manifest.
func Add(paths Paths, file string, opts AddOptions) (*AddResult, error) {
	onDup, err := normalizeOnDuplicate(opts.OnDuplicate)
	if err != nil {
		return nil, err
	}
	if opts.ID != "" {
		if err := ValidateID(opts.ID); err != nil {
			return nil, err
		}
	}
	absFile, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(absFile)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory (use add-dir)", file)
	}
	extName, _, err := normalizeExt(absFile)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(absFile)
	if err != nil {
		return nil, err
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

	analysis, err := analyzeStoryFile(absFile, opts.MaxPreview, opts.FetchRemoteThumbnails, !opts.NoAutofill)
	if err != nil {
		return nil, err
	}
	sc := analysis.sidecar
	extracted := analysis.extracted

	relForID := relativeForID(paths.Root, absFile)

	overrides := metadata.Overrides{
		ID:          opts.ID,
		Title:       opts.Title,
		Author:      opts.Author,
		Preview:     opts.Preview,
		PublishedAt: opts.PublishedAt,
		SourceURL:   opts.SourceURL,
		Thumbnail:   opts.Thumbnail,
	}
	effectiveURL := firstNonEmpty(overrides.SourceURL, sidecarValue(sc, "sourceUrl"), extracted.SourceURL)
	effectiveTitle := firstNonEmpty(overrides.Title, sidecarValue(sc, "title"), extracted.Title)
	effectivePublished := firstNonEmpty(overrides.PublishedAt, sidecarValue(sc, "publishedAt"), extracted.PublishedAt)

	explicitID := opts.ID != ""
	idBase := opts.ID
	if idBase == "" {
		if fromURL := IDForSourceURL(effectiveURL); fromURL != "" {
			idBase = fromURL
		}
	}
	if idBase == "" {
		if fromTitle := IDForTitleDate(effectiveTitle, effectivePublished); fromTitle != "" {
			idBase = fromTitle
		}
	}
	if idBase == "" {
		idBase = IDForPath(relForID)
	}

	idx := m.BuildIndex()
	dupIdx := -1
	dupReason := ""
	if canonical := manifest.CanonicalStoryURL(effectiveURL); canonical != "" {
		if existingID, ok := idx.URLs[canonical]; ok {
			dupIdx = idx.IDs[existingID]
			dupReason = "sourceUrl"
		}
	}
	if dupIdx < 0 && effectiveTitle != "" && effectivePublished != "" {
		key := manifest.NormalizedTitle(effectiveTitle) + "|" + manifest.NormalizedDateKey(effectivePublished)
		if existingID, ok := idx.TitleDate[key]; ok {
			dupIdx = idx.IDs[existingID]
			dupReason = "titleDate"
		}
	}
	if dupIdx < 0 {
		if existingIdx, exists := idx.IDs[idBase]; exists {
			dupIdx = existingIdx
			dupReason = "id"
		}
	}

	result := &AddResult{DryRun: opts.DryRun}

	if dupIdx >= 0 && dupIdx < len(m.Stories) {
		existing := m.Stories[dupIdx]
		result.Duplicate = dupReason
		result.ID = existing.ID
		existingCopy := existing
		result.Story = &existingCopy

		switch onDup {
		case "error":
			result.Action = "conflict"
			result.Message = fmt.Sprintf("duplicate story (%s): matches existing id %s", dupReason, existing.ID)
			if opts.DryRun {
				return result, nil
			}
			return result, fmt.Errorf("duplicate story (%s): %s matches existing id %s", dupReason, file, existing.ID)
		case "skip":
			result.Action = "skipped"
			result.Message = fmt.Sprintf("skipped: duplicate story (%s) already exists as id %s", dupReason, existing.ID)
			return result, nil
		case "replace":
			id := existing.ID
			link := "./stories/" + id + "." + extName
			story, report, err := prepareStory(prepareParams{
				paths:     paths,
				id:        id,
				link:      link,
				existing:  existing,
				overwrite: true,
				dryRun:    opts.DryRun,
				extracted: extracted,
				sidecar:   sc,
				overrides: overrides,
			})
			if err != nil {
				return nil, err
			}
			result.Action = "replaced"
			result.ID = id
			result.Fill = report
			result.Path = link
			storyCopy := story
			result.Story = &storyCopy
			if opts.DryRun {
				return result, nil
			}
			storyAbs, _, ok := paths.ResolveRef(link)
			if !ok {
				return nil, fmt.Errorf("invalid story link %q", link)
			}
			if err := writeFileAtomic(storyAbs, data, 0o644); err != nil {
				return nil, err
			}
			m.Stories[dupIdx] = story
			if err := paths.SaveManifest(m); err != nil {
				return nil, err
			}
			return result, nil
		}
	}

	// New story.
	id := idBase
	if !explicitID {
		seed := relForID + "|" + effectiveURL
		id = resolveGeneratedID(idBase, idx, seed)
	}
	link := "./stories/" + id + "." + extName
	story, report, err := prepareStory(prepareParams{
		paths:     paths,
		id:        id,
		link:      link,
		existing:  manifest.Story{},
		overwrite: opts.Overwrite,
		dryRun:    opts.DryRun,
		extracted: extracted,
		sidecar:   sc,
		overrides: overrides,
	})
	if err != nil {
		return nil, err
	}
	result.Action = "added"
	result.ID = id
	result.Fill = report
	result.Path = link
	storyCopy := story
	result.Story = &storyCopy
	if opts.DryRun {
		return result, nil
	}
	storyAbs, _, ok := paths.ResolveRef(link)
	if !ok {
		return nil, fmt.Errorf("invalid story link %q", link)
	}
	if err := writeFileAtomic(storyAbs, data, 0o644); err != nil {
		return nil, err
	}
	m.Stories = append(m.Stories, story)
	if err := paths.SaveManifest(m); err != nil {
		return nil, err
	}
	return result, nil
}

// sortedKeys returns map keys sorted for deterministic output.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
