package source

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"

	"github.com/Auchrio/opennews-toolkit/internal/manifest"
)

const (
	lockFileName = ".opennews.lock"
	lockTimeout  = 5 * time.Second
)

// Paths describes the resolved source root and manifest location.
type Paths struct {
	Root         string // absolute directory that relative manifest URLs resolve against
	ManifestPath string // absolute manifest path (default <Root>/manifest.json)
}

// ResolvePaths resolves a source directory and optional --manifest override.
// When --manifest is given, the source root is the manifest's directory
// because relative URLs resolve relative to the manifest URL.
func ResolvePaths(dir, manifestFlag string) (Paths, error) {
	if strings.TrimSpace(manifestFlag) != "" {
		abs, err := filepath.Abs(manifestFlag)
		if err != nil {
			return Paths{}, err
		}
		return Paths{Root: filepath.Dir(abs), ManifestPath: abs}, nil
	}
	base := dir
	if strings.TrimSpace(base) == "" {
		base = "."
	}
	abs, err := filepath.Abs(base)
	if err != nil {
		return Paths{}, err
	}
	return Paths{Root: abs, ManifestPath: filepath.Join(abs, "manifest.json")}, nil
}

// ResolveRef resolves a local relative manifest reference under the source
// root. It rejects references that escape the root.
func (p Paths) ResolveRef(ref string) (abs string, rel string, ok bool) {
	rel, ok = manifest.LocalRefRelPath(ref)
	if !ok {
		return "", "", false
	}
	abs = filepath.Join(p.Root, filepath.FromSlash(rel))
	return abs, rel, true
}

// RelSlash returns a forward-slash relative path from the root with a leading
// "./" for manifest URLs.
func (p Paths) RelSlash(abs string) (string, error) {
	rel, err := filepath.Rel(p.Root, abs)
	if err != nil {
		return "", err
	}
	rel = filepath.ToSlash(rel)
	return manifest.CanonicalizePath(rel), nil
}

// LockHandle is an acquired source lock.
type LockHandle struct {
	fl *flock.Flock
}

// AcquireLock takes the exclusive source lock, waiting briefly for concurrent
// processes and returning a clear error on contention.
func AcquireLock(root string) (*LockHandle, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(root, lockFileName)
	fl := flock.New(lockPath)
	ctx, cancel := context.WithTimeout(context.Background(), lockTimeout)
	defer cancel()
	ok, err := fl.TryLockContext(ctx, 50*time.Millisecond)
	if err != nil {
		_ = fl.Close()
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("source directory is locked by another process (%s)", lockPath)
		}
		return nil, fmt.Errorf("acquire source lock: %w", err)
	}
	if !ok {
		_ = fl.Close()
		return nil, fmt.Errorf("source directory is locked by another process (%s)", lockPath)
	}
	return &LockHandle{fl: fl}, nil
}

// Unlock releases the source lock.
func (l *LockHandle) Unlock() error {
	if l == nil || l.fl == nil {
		return nil
	}
	err := l.fl.Unlock()
	_ = l.fl.Close()
	l.fl = nil
	return err
}

// LoadManifest loads the manifest at p.ManifestPath.
func (p Paths) LoadManifest() (*manifest.Manifest, error) {
	m, err := manifest.Load(p.ManifestPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("manifest not found at %s (run 'onkit init' first)", p.ManifestPath)
		}
		return nil, err
	}
	return m, nil
}

// SaveManifest atomically writes the manifest at p.ManifestPath.
func (p Paths) SaveManifest(m *manifest.Manifest) error {
	return manifest.SaveAtomic(p.ManifestPath, m)
}

func pathWithinRoot(root, abs string) bool {
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
