// Package source implements source-directory operations: init, add, add-dir,
// remove, autofill, list, validate, encrypt, and decrypt.
package source

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/Auchrio/opennews-toolkit/internal/manifest"
)

const (
	idHexLen     = 32
	suffixHexLen = 8
)

var reValidID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ValidateID checks that an ID is safe to use as a file name.
func ValidateID(id string) error {
	if id == "" {
		return fmt.Errorf("id must not be empty")
	}
	if strings.Contains(id, "..") || !reValidID.MatchString(id) {
		return fmt.Errorf("id %q contains unsupported characters", id)
	}
	return nil
}

func hashID(label string) string {
	sum := sha256.Sum256([]byte(label))
	return hex.EncodeToString(sum[:])[:idHexLen]
}

// IDForCanonicalURL returns the deterministic story ID for an already
// canonical source URL.
func IDForCanonicalURL(canonical string) string {
	if canonical == "" {
		return ""
	}
	return hashID("url:" + canonical)
}

// IDForSourceURL returns the deterministic story ID for a source URL. It
// returns an empty string when raw has no usable value.
func IDForSourceURL(raw string) string {
	canonical := manifest.CanonicalStoryURL(raw)
	if canonical == "" {
		return ""
	}
	return IDForCanonicalURL(canonical)
}

// IDForPath returns the deterministic story ID for a relative path.
func IDForPath(rel string) string {
	p := strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	p = strings.TrimPrefix(p, "./")
	p = path.Clean(p)
	p = strings.ToLower(p)
	return hashID("path:" + p)
}

// IDForTitleDate returns the deterministic story ID for a title and published
// date pair.
func IDForTitleDate(title, publishedAt string) string {
	t := manifest.NormalizedTitle(title)
	d := manifest.NormalizedDateKey(publishedAt)
	if t == "" || d == "" {
		return ""
	}
	return hashID("title:" + t + "|" + d)
}

// shortSuffix returns a deterministic 8-character hex suffix for a seed.
func shortSuffix(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:])[:suffixHexLen]
}

// resolveGeneratedID appends a deterministic suffix when a generated ID
// collides with an existing ID.
func resolveGeneratedID(base string, idx *manifest.Index, seed string) string {
	if _, exists := idx.IDs[base]; !exists {
		return base
	}
	candidate := base + "-" + shortSuffix(seed)
	for n := 2; ; n++ {
		if _, exists := idx.IDs[candidate]; !exists {
			return candidate
		}
		candidate = fmt.Sprintf("%s-%s-%d", base, shortSuffix(seed), n)
	}
}
