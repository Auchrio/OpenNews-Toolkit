package manifest

import (
	"os"
	"path/filepath"
)

// HubSubSources returns the immediate subdirectory names referenced by the
// manifest's source.recommendedSources that contain a manifest.json under root,
// in the order the manifest lists them.
func HubSubSources(root string, m *Manifest) []string {
	if m == nil {
		return nil
	}
	var names []string
	seen := make(map[string]bool)
	for _, ref := range m.Source.RecommendedSources {
		name := LocalSubSourceName(ref)
		if name == "" || seen[name] {
			continue
		}
		dir := filepath.Join(root, name)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		manifestPath := filepath.Join(dir, "manifest.json")
		if info, err := os.Stat(manifestPath); err != nil || info.IsDir() {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	return names
}
