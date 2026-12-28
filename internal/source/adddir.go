package source

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Auchrio/opennews-toolkit/internal/manifest"
	"github.com/Auchrio/opennews-toolkit/internal/metadata"
)

// AddDirOptions configures `onkit add-dir`.
type AddDirOptions struct {
	Recursive             bool
	OnDuplicate           string
	Encrypt               bool
	NoAutofill            bool
	SourceURLFile         string
	MaxPreview            int
	DryRun                bool
	Overwrite             bool
	FetchRemoteThumbnails bool
	Passphrase            string
}

// AddDirItem is the outcome for one candidate file.
type AddDirItem struct {
	File      string              `json:"file"`
	ID        string              `json:"id,omitempty"`
	Action    string              `json:"action"` // added | replaced | skipped | conflict | error
	Reason    string              `json:"reason,omitempty"`
	Fill      metadata.FillReport `json:"fill,omitempty"`
	Path      string              `json:"path,omitempty"`
	Encrypted bool                `json:"encrypted,omitempty"`
}

// AddDirResult summarizes a batch import.
type AddDirResult struct {
	Items     []AddDirItem `json:"items"`
	Added     int          `json:"added"`
	Replaced  int          `json:"replaced"`
	Skipped   int          `json:"skipped"`
	Conflicts int          `json:"conflicts"`
	DryRun    bool         `json:"dryRun,omitempty"`
}

// DuplicateConflict identifies one duplicate found in error mode.
type DuplicateConflict struct {
	File       string `json:"file"`
	ExistingID string `json:"existingId"`
	Reason     string `json:"reason"`
}

// DuplicateError is returned by add-dir in error mode when duplicates exist.
type DuplicateError struct {
	Conflicts []DuplicateConflict
}

func (e *DuplicateError) Error() string {
	parts := make([]string, 0, len(e.Conflicts))
	for _, c := range e.Conflicts {
		parts = append(parts, fmt.Sprintf("%s matches existing story %s (%s)", c.File, c.ExistingID, c.Reason))
	}
	return "duplicate stories found: " + strings.Join(parts, "; ")
}

var tempFileExts = map[string]bool{
	".tmp": true, ".temp": true, ".part": true, ".partial": true,
	".crdownload": true, ".download": true, ".swp": true, ".swo": true,
	".bak": true, ".orig": true, ".lock": true,
}

func isIgnoredStoryFileName(name string) bool {
	lower := strings.ToLower(name)
	if strings.HasPrefix(name, ".") {
		return true
	}
	if lower == "manifest.json" || lower == lockFileName {
		return true
	}
	if strings.HasSuffix(lower, ".meta.json") || strings.HasSuffix(lower, "~") {
		return true
	}
	if tempFileExts[strings.ToLower(filepath.Ext(lower))] {
		return true
	}
	switch strings.ToLower(filepath.Ext(lower)) {
	case ".html", ".htm", ".md", ".markdown":
		return false
	}
	return true
}

// collectDirStoryFiles walks dir and returns sorted absolute paths of candidate
// story files, ignoring dotfiles, manifest.json, images/, stories/, sidecars,
// and temp files.
func collectDirStoryFiles(dir string, recursive bool) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p == dir {
				return nil
			}
			if !recursive {
				return filepath.SkipDir
			}
			name := d.Name()
			if strings.HasPrefix(name, ".") || name == "images" || name == "stories" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if isIgnoredStoryFileName(d.Name()) {
			return nil
		}
		files = append(files, p)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

// LoadURLMap loads a file-name -> source URL mapping from a tab-separated /
// whitespace text file or a JSON object.
func LoadURLMap(mapPath string) (map[string]string, error) {
	data, err := os.ReadFile(mapPath)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string)
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return out, nil
	}
	if trimmed[0] == '{' {
		var raw map[string]string
		if err := json.Unmarshal(trimmed, &raw); err != nil {
			return nil, fmt.Errorf("%s: invalid JSON URL map: %w", mapPath, err)
		}
		for k, v := range raw {
			if key := normalizeMapKey(k); key != "" && strings.TrimSpace(v) != "" {
				out[key] = strings.TrimSpace(v)
			}
		}
		return out, nil
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var name, urlValue string
		switch {
		case strings.Contains(line, "\t"):
			parts := strings.SplitN(line, "\t", 2)
			name, urlValue = parts[0], parts[1]
		case strings.Contains(line, " => "):
			parts := strings.SplitN(line, " => ", 2)
			name, urlValue = parts[0], parts[1]
		default:
			if idx := strings.IndexAny(line, " \t"); idx > 0 {
				name, urlValue = line[:idx], line[idx+1:]
			} else if idx := strings.Index(line, "="); idx > 0 && (strings.HasPrefix(strings.ToLower(line[idx+1:]), "http://") || strings.HasPrefix(strings.ToLower(line[idx+1:]), "https://")) {
				name, urlValue = line[:idx], line[idx+1:]
			} else {
				continue
			}
		}
		key := normalizeMapKey(name)
		urlValue = strings.TrimSpace(urlValue)
		if key == "" || urlValue == "" {
			continue
		}
		out[key] = urlValue
	}
	return out, nil
}

func normalizeMapKey(key string) string {
	k := strings.TrimSpace(strings.ReplaceAll(key, "\\", "/"))
	k = strings.TrimPrefix(k, "./")
	return strings.ToLower(k)
}

func lookupURLMap(m map[string]string, rel string) string {
	if len(m) == 0 {
		return ""
	}
	key := normalizeMapKey(rel)
	if v, ok := m[key]; ok {
		return v
	}
	base := path.Base(key)
	if v, ok := m[base]; ok {
		return v
	}
	return ""
}

type dirCandidate struct {
	abs          string
	rel          string
	ext          string
	kind         manifest.ContentKind
	data         []byte
	sidecar      *metadata.Sidecar
	extracted    metadata.Result
	urlOverride  string
	sourceURL    string
	idBase       string
	canonicalURL string
	titleDateKey string
}

func buildDirCandidate(dir, abs, rel string, urlMap map[string]string, opts AddDirOptions) (*dirCandidate, error) {
	ext, kind, err := normalizeExt(abs)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	analysis, err := analyzeStoryFile(abs, opts.MaxPreview, opts.FetchRemoteThumbnails, !opts.NoAutofill)
	if err != nil {
		return nil, err
	}
	c := &dirCandidate{
		abs:       abs,
		rel:       rel,
		ext:       ext,
		kind:      kind,
		data:      data,
		sidecar:   analysis.sidecar,
		extracted: analysis.extracted,
	}
	c.urlOverride = lookupURLMap(urlMap, rel)
	c.sourceURL = firstNonEmpty(c.urlOverride, sidecarValue(c.sidecar, "sourceUrl"), c.extracted.SourceURL)
	title := firstNonEmpty(sidecarValue(c.sidecar, "title"), c.extracted.Title)
	published := firstNonEmpty(sidecarValue(c.sidecar, "publishedAt"), c.extracted.PublishedAt)
	c.canonicalURL = manifest.CanonicalStoryURL(c.sourceURL)
	c.titleDateKey = titleDateKey(title, published)
	c.idBase = IDForSourceURL(c.sourceURL)
	if c.idBase == "" {
		c.idBase = IDForPath(rel)
	}
	return c, nil
}

func titleDateKey(title, published string) string {
	t := manifest.NormalizedTitle(title)
	d := manifest.NormalizedDateKey(published)
	if t == "" || d == "" {
		return ""
	}
	return t + "|" + d
}

func cloneManifest(m *manifest.Manifest) *manifest.Manifest {
	cp := *m
	cp.Stories = append([]manifest.Story(nil), m.Stories...)
	cp.Archives = append([]manifest.ArchiveEntry(nil), m.Archives...)
	return &cp
}

func findDuplicate(idx *manifest.Index, c *dirCandidate) (int, string) {
	if c.canonicalURL != "" {
		if existingID, ok := idx.URLs[c.canonicalURL]; ok {
			if i, exists := idx.IDs[existingID]; exists {
				return i, "sourceUrl"
			}
		}
	}
	if c.titleDateKey != "" {
		if existingID, ok := idx.TitleDate[c.titleDateKey]; ok {
			if i, exists := idx.IDs[existingID]; exists {
				return i, "titleDate"
			}
		}
	}
	if i, ok := idx.IDs[c.idBase]; ok {
		return i, "id"
	}
	return -1, ""
}

// processDirCandidates runs the add-dir state machine. When write is false it
// mutates only the in-memory manifest and reports planned actions.
func processDirCandidates(paths Paths, m *manifest.Manifest, cands []*dirCandidate, opts AddDirOptions, mode string, write bool) (*AddDirResult, []DuplicateConflict, error) {
	idx := m.BuildIndex()
	res := &AddDirResult{DryRun: opts.DryRun}
	var conflicts []DuplicateConflict
	rewriteOpts := manifest.RewriteOptions{}

	for _, cand := range cands {
		overrides := metadata.Overrides{SourceURL: cand.urlOverride}
		dupIdx, dupReason := findDuplicate(idx, cand)

		if dupIdx >= 0 && dupIdx < len(m.Stories) {
			existing := m.Stories[dupIdx]
			switch mode {
			case "error":
				res.Items = append(res.Items, AddDirItem{
					File: cand.rel, ID: existing.ID, Action: "conflict", Reason: dupReason,
				})
				res.Conflicts++
				conflicts = append(conflicts, DuplicateConflict{File: cand.rel, ExistingID: existing.ID, Reason: dupReason})
				continue
			case "skip":
				res.Items = append(res.Items, AddDirItem{
					File: cand.rel, ID: existing.ID, Action: "skipped", Reason: "duplicate by " + dupReason,
				})
				res.Skipped++
				continue
			}
			// replace
			id := existing.ID
			link := "./stories/" + id + "." + cand.ext
			story, report, err := prepareStory(prepareParams{
				paths:     paths,
				id:        id,
				link:      link,
				existing:  existing,
				overwrite: true,
				dryRun:    !write,
				extracted: cand.extracted,
				sidecar:   cand.sidecar,
				overrides: overrides,
			})
			if err != nil {
				res.Items = append(res.Items, AddDirItem{File: cand.rel, ID: id, Action: "error", Reason: err.Error()})
				continue
			}
			item := AddDirItem{File: cand.rel, ID: id, Action: "replaced", Reason: "duplicate by " + dupReason, Fill: report, Path: link}
			if write {
				abs, _, ok := paths.ResolveRef(link)
				if !ok {
					return nil, nil, fmt.Errorf("invalid story link %q", link)
				}
				if err := writeFileAtomic(abs, cand.data, 0o644); err != nil {
					return nil, nil, err
				}
				m.Stories[dupIdx] = story
				if err := paths.SaveManifest(m); err != nil {
					return nil, nil, err
				}
				idx.FromStory(story, dupIdx)
				if opts.Encrypt {
					if err := encryptStoryInPlace(paths, &m.Stories[dupIdx], opts.Passphrase, rewriteOpts); err != nil {
						return nil, nil, fmt.Errorf("encrypt %s: %w", cand.rel, err)
					}
					if err := paths.SaveManifest(m); err != nil {
						return nil, nil, err
					}
					item.Encrypted = true
					item.Path = m.Stories[dupIdx].Link
				}
			} else {
				idx.FromStory(story, dupIdx)
			}
			res.Items = append(res.Items, item)
			res.Replaced++
			continue
		}

		// New story.
		seed := cand.rel + "|" + cand.canonicalURL
		id := resolveGeneratedID(cand.idBase, idx, seed)
		link := "./stories/" + id + "." + cand.ext
		story, report, err := prepareStory(prepareParams{
			paths:     paths,
			id:        id,
			link:      link,
			existing:  manifest.Story{},
			overwrite: opts.Overwrite,
			dryRun:    !write,
			extracted: cand.extracted,
			sidecar:   cand.sidecar,
			overrides: overrides,
		})
		if err != nil {
			res.Items = append(res.Items, AddDirItem{File: cand.rel, Action: "error", Reason: err.Error()})
			continue
		}
		item := AddDirItem{File: cand.rel, ID: id, Action: "added", Fill: report, Path: link}
		if write {
			abs, _, ok := paths.ResolveRef(link)
			if !ok {
				return nil, nil, fmt.Errorf("invalid story link %q", link)
			}
			if err := writeFileAtomic(abs, cand.data, 0o644); err != nil {
				return nil, nil, err
			}
			m.Stories = append(m.Stories, story)
			newIdx := len(m.Stories) - 1
			if err := paths.SaveManifest(m); err != nil {
				return nil, nil, err
			}
			idx.FromStory(story, newIdx)
			if opts.Encrypt {
				if err := encryptStoryInPlace(paths, &m.Stories[newIdx], opts.Passphrase, rewriteOpts); err != nil {
					return nil, nil, fmt.Errorf("encrypt %s: %w", cand.rel, err)
				}
				if err := paths.SaveManifest(m); err != nil {
					return nil, nil, err
				}
				item.Encrypted = true
				item.Path = m.Stories[newIdx].Link
			}
		} else {
			m.Stories = append(m.Stories, story)
			idx.FromStory(story, len(m.Stories)-1)
		}
		res.Items = append(res.Items, item)
		res.Added++
	}
	return res, conflicts, nil
}

// AddDir batch-imports Markdown and HTML story files from dir.
func AddDir(paths Paths, dir string, opts AddDirOptions) (*AddDirResult, error) {
	mode, err := normalizeOnDuplicate(opts.OnDuplicate)
	if err != nil {
		return nil, err
	}
	if opts.Encrypt && opts.Passphrase == "" && !opts.DryRun {
		return nil, fmt.Errorf("add-dir --encrypt requires a passphrase (use --key-env, --key-file, or --key-stdin)")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(absDir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}

	var urlMap map[string]string
	if strings.TrimSpace(opts.SourceURLFile) != "" {
		urlMap, err = LoadURLMap(opts.SourceURLFile)
		if err != nil {
			return nil, err
		}
	}

	files, err := collectDirStoryFiles(absDir, opts.Recursive)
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

	var errorItems []AddDirItem
	var cands []*dirCandidate
	for _, f := range files {
		rel, relErr := filepath.Rel(absDir, f)
		if relErr != nil {
			rel = filepath.Base(f)
		}
		rel = filepath.ToSlash(rel)
		cand, candErr := buildDirCandidate(absDir, f, rel, urlMap, opts)
		if candErr != nil {
			errorItems = append(errorItems, AddDirItem{File: rel, Action: "error", Reason: candErr.Error()})
			continue
		}
		cands = append(cands, cand)
	}

	if mode == "error" {
		sim := cloneManifest(m)
		simRes, conflicts, err := processDirCandidates(paths, sim, cands, opts, mode, false)
		if err != nil {
			return nil, err
		}
		if len(conflicts) > 0 {
			simRes.Items = append(errorItems, simRes.Items...)
			if !opts.DryRun {
				return simRes, &DuplicateError{Conflicts: conflicts}
			}
			return simRes, nil
		}
	}

	res, _, err := processDirCandidates(paths, m, cands, opts, mode, !opts.DryRun)
	if err != nil {
		return nil, err
	}
	res.Items = append(errorItems, res.Items...)
	return res, nil
}
