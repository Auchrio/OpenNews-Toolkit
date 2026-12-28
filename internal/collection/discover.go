// Package collection discovers OpenNews source directories, including a hub
// manifest.json whose recommendedSources point at sub-source directories.
package collection

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Auchrio/opennews-toolkit/internal/envelope"
	"github.com/Auchrio/opennews-toolkit/internal/manifest"
)

// Layout describes a source directory or a multi-source collection root.
type Layout struct {
	Root  string   // absolute directory
	Hub   bool     // root has its own manifest.json being used as a hub
	Names []string // sub-source directory names (relative to Root)
	Multi bool
}

// ScanSubDirs returns sorted immediate subdirectories of rootAbs that contain a
// manifest.json, ignoring hidden directories.
func ScanSubDirs(rootAbs string) []string {
	entries, err := os.ReadDir(rootAbs)
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		manifestPath := filepath.Join(rootAbs, entry.Name(), "manifest.json")
		if info, err := os.Stat(manifestPath); err == nil && !info.IsDir() {
			names = append(names, entry.Name())
		}
	}
	return names
}

// Discover inspects root and reports whether it is a single source or a
// multi-source collection. A root manifest.json that lists local sub-source
// manifests in source.recommendedSources is treated as a hub manifest.
func Discover(root string) (*Layout, error) {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(rootAbs)
	if err != nil {
		return nil, fmt.Errorf("source root: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("source root %s is not a directory", rootAbs)
	}

	subDirs := ScanSubDirs(rootAbs)
	manifestPath := filepath.Join(rootAbs, "manifest.json")
	if mInfo, err := os.Stat(manifestPath); err == nil && !mInfo.IsDir() {
		data, readErr := os.ReadFile(manifestPath)
		if readErr == nil {
			if envelope.IsEnvelope(data) {
				// An encrypted hub manifest cannot be inspected, but sub-source
				// manifests indicate a collection publish directory.
				if len(subDirs) > 0 {
					return &Layout{Root: rootAbs, Hub: true, Names: subDirs, Multi: true}, nil
				}
				return &Layout{Root: rootAbs}, nil
			}
			if m, parseErr := manifest.Parse(data); parseErr == nil {
				hubNames := manifest.HubSubSources(rootAbs, m)
				if len(hubNames) > 0 {
					names := append([]string(nil), hubNames...)
					for _, name := range subDirs {
						if !containsString(names, name) {
							names = append(names, name)
						}
					}
					return &Layout{Root: rootAbs, Hub: true, Names: names, Multi: true}, nil
				}
			}
		}
		return &Layout{Root: rootAbs}, nil
	}
	if len(subDirs) == 0 {
		return nil, fmt.Errorf("no manifest.json found in %s or its immediate subdirectories", rootAbs)
	}
	return &Layout{Root: rootAbs, Names: subDirs, Multi: true}, nil
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
