// Package server hosts an OpenNews source in plain, pre-encrypted, or
// proxy-encrypted mode.
package server

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Auchrio/opennews-toolkit/internal/envelope"
	"github.com/Auchrio/opennews-toolkit/internal/manifest"
	"github.com/Auchrio/opennews-toolkit/internal/media"
)

// Mode is a hosting mode.
type Mode string

const (
	ModePlain     Mode = "plain"     // serve files as-is
	ModeEncrypted Mode = "encrypted" // serve pre-encrypted store
	ModeProxy     Mode = "proxy"     // encrypt plaintext files on the fly
)

const (
	defaultMaxFileSize  = 32 << 20
	defaultCacheEntries = 128
	defaultCacheBytes   = 64 << 20
)

// Config configures the hosting server.
type Config struct {
	Root string
	Mode Mode

	// Passphrase is required in proxy mode and used for --verify-key or
	// encrypted manifests in encrypted mode.
	Passphrase string
	VerifyKey  bool

	EncryptManifest bool // proxy: encrypt manifest.json responses
	AllowPlaintext  bool // proxy: serve plaintext paths for debugging
	CORSOrigin      string
	NoCache         bool // proxy: disable the envelope cache
	MaxFileSize     int64
	EncryptRemote   bool
	CacheEntries    int
	CacheBytes      int64
	AccessLog       bool
	LogWriter       io.Writer
}

// Server is an http.Handler hosting an OpenNews source.
type Server struct {
	cfg            Config
	fsys           fs.FS
	sem            chan struct{}
	cache          *lruCache
	keyFingerprint string
	logger         *log.Logger
}

// New validates cfg and prepares a server.
func New(cfg Config) (*Server, error) {
	switch cfg.Mode {
	case ModePlain, ModeEncrypted, ModeProxy:
	case "":
		cfg.Mode = ModePlain
	default:
		return nil, fmt.Errorf("unknown mode %q (expected plain, encrypted, or proxy)", cfg.Mode)
	}
	if strings.TrimSpace(cfg.Root) == "" {
		return nil, fmt.Errorf("source root directory is required")
	}
	rootAbs, err := filepath.Abs(cfg.Root)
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
	cfg.Root = rootAbs
	if cfg.MaxFileSize <= 0 {
		cfg.MaxFileSize = defaultMaxFileSize
	}
	if cfg.CacheEntries <= 0 {
		cfg.CacheEntries = defaultCacheEntries
	}
	if cfg.CacheBytes <= 0 {
		cfg.CacheBytes = defaultCacheBytes
	}
	if cfg.LogWriter == nil {
		cfg.LogWriter = os.Stderr
	}

	fsys := os.DirFS(rootAbs)
	manifestData, err := fs.ReadFile(fsys, "manifest.json")
	if err != nil {
		return nil, fmt.Errorf("manifest.json is not readable: %w", err)
	}

	s := &Server{
		cfg:    cfg,
		fsys:   fsys,
		sem:    make(chan struct{}, runtime.GOMAXPROCS(0)),
		cache:  newLRUCache(cfg.CacheEntries, cfg.CacheBytes),
		logger: log.New(cfg.LogWriter, "onkit serve: ", log.LstdFlags),
	}
	if cfg.Passphrase != "" {
		sum := sha256.Sum256([]byte("opennews-onkit-key-fingerprint:" + cfg.Passphrase))
		s.keyFingerprint = hex.EncodeToString(sum[:8])
	}

	switch cfg.Mode {
	case ModeEncrypted:
		verifyManifest := func(data []byte) error {
			m, err := manifest.Parse(data)
			if err != nil {
				return err
			}
			for _, st := range m.Stories {
				if err := checkRefExists(fsys, st.Link, "story"); err != nil {
					return err
				}
				if st.Thumbnail != "" {
					if err := checkRefExists(fsys, st.Thumbnail, "thumbnail"); err != nil {
						return err
					}
				}
			}
			return nil
		}
		if envelope.IsEnvelope(manifestData) {
			if cfg.Passphrase != "" {
				plain, _, err := envelope.ParseAndDecrypt(cfg.Passphrase, manifestData)
				if err != nil {
					return nil, fmt.Errorf("verify encrypted manifest: %w", err)
				}
				if err := verifyManifest(plain); err != nil {
					return nil, fmt.Errorf("manifest validation: %w", err)
				}
			}
		} else {
			if err := verifyManifest(manifestData); err != nil {
				return nil, fmt.Errorf("manifest validation: %w", err)
			}
		}
		if cfg.VerifyKey {
			if cfg.Passphrase == "" {
				return nil, fmt.Errorf("--verify-key requires a passphrase")
			}
			if err := s.verifyEncryptedKey(); err != nil {
				return nil, err
			}
		}
	case ModeProxy:
		if cfg.Passphrase == "" {
			return nil, fmt.Errorf("proxy mode requires a passphrase (use --key-env, --key-file, or --key-stdin)")
		}
		if envelope.IsEnvelope(manifestData) {
			return nil, fmt.Errorf("proxy mode requires a plaintext manifest.json on disk")
		}
		if _, err := manifest.Parse(manifestData); err != nil {
			return nil, fmt.Errorf("manifest validation: %w", err)
		}
	}
	return s, nil
}

func checkRefExists(fsys fs.FS, ref, kind string) error {
	rel, ok := manifest.LocalRefRelPath(ref)
	if !ok {
		return nil
	}
	info, err := fs.Stat(fsys, rel)
	if err != nil {
		return fmt.Errorf("%s %s does not exist", kind, rel)
	}
	if info.IsDir() {
		return fmt.Errorf("%s %s is a directory", kind, rel)
	}
	return nil
}

// verifyEncryptedKey verifies the configured passphrase against an encrypted
// item in the store when possible.
func (s *Server) verifyEncryptedKey() error {
	data, err := fs.ReadFile(s.fsys, "manifest.json")
	if err == nil && envelope.IsEnvelope(data) {
		if _, _, err := envelope.ParseAndDecrypt(s.cfg.Passphrase, data); err != nil {
			return fmt.Errorf("verify key against manifest: %w", err)
		}
		return nil
	}
	m, err := manifest.Parse(data)
	if err != nil {
		return nil
	}
	for _, st := range m.Stories {
		rel, ok := manifest.LocalRefRelPath(st.Link)
		if !ok || !strings.HasSuffix(rel, ".encrypted") {
			continue
		}
		raw, err := fs.ReadFile(s.fsys, rel)
		if err != nil {
			continue
		}
		if _, _, err := envelope.ParseAndDecrypt(s.cfg.Passphrase, raw); err != nil {
			return fmt.Errorf("verify key against %s: %w", rel, err)
		}
		return nil
	}
	return nil
}

// Handler returns the server as an http.Handler.
func (s *Server) Handler() http.Handler { return s }

// ServeHTTP dispatches requests according to the configured mode.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w}
	defer func() {
		if s.cfg.AccessLog {
			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}
			// Log only the path, never query strings or key material.
			s.logger.Printf("%s %s %d %d %s", r.Method, r.URL.Path, status, rec.bytes, time.Since(start).Round(time.Millisecond))
		}
	}()

	s.setCommonHeaders(rec)
	if r.Method == http.MethodOptions {
		rec.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		rec.Header().Set("Allow", "GET, HEAD, OPTIONS")
		http.Error(rec, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	rel, ok := cleanRequestPath(r.URL.Path)
	if !ok {
		http.Error(rec, "not found", http.StatusNotFound)
		return
	}

	switch s.cfg.Mode {
	case ModePlain:
		s.servePlain(rec, r, rel)
	case ModeEncrypted:
		s.serveEncrypted(rec, r, rel)
	case ModeProxy:
		s.serveProxy(rec, r, rel)
	}
}

func (s *Server) setCommonHeaders(w http.ResponseWriter) {
	origin := s.cfg.CORSOrigin
	if origin == "" {
		origin = "*"
	}
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", origin)
	h.Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Range")
	h.Set("Access-Control-Expose-Headers", "Content-Length, Content-Range, Accept-Ranges")
	h.Set("X-Content-Type-Options", "nosniff")
}

// cleanRequestPath normalizes a request path and rejects traversal attempts.
func cleanRequestPath(raw string) (string, bool) {
	if raw == "" || strings.ContainsRune(raw, 0) || strings.Contains(raw, "\\") {
		return "", false
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return "", false
		}
	}
	cleaned := path.Clean("/" + raw)
	rel := strings.TrimPrefix(cleaned, "/")
	if rel == "" || rel == "." {
		return "", false
	}
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}

func contentTypeForPath(rel string) string {
	if mt := media.MimeTypeForPath(rel); mt != "" {
		return mt
	}
	if strings.HasSuffix(rel, ".json") {
		return "application/json; charset=utf-8"
	}
	return ""
}

// servePlain serves files as-is with Range and conditional request support.
func (s *Server) servePlain(w http.ResponseWriter, r *http.Request, rel string) {
	f, err := s.fsys.Open(rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if ct := contentTypeForPath(rel); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Accept-Ranges", "bytes")
	http.ServeContent(w, r, path.Base(rel), info.ModTime(), rs)
}

// serveEncrypted serves a pre-encrypted store. Envelope files are served as
// full application/json responses without range support.
func (s *Server) serveEncrypted(w http.ResponseWriter, r *http.Request, rel string) {
	f, err := s.fsys.Open(rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	isEnvelopePath := rel == "manifest.json" || strings.HasSuffix(strings.ToLower(rel), ".encrypted")
	if isEnvelopePath {
		rs, ok := f.(io.ReadSeeker)
		if !ok {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Accept-Ranges", "none")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Length", fmt.Sprintf("%d", info.Size()))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			return
		}
		_, _ = io.Copy(w, rs)
		return
	}
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if ct := contentTypeForPath(rel); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	http.ServeContent(w, r, path.Base(rel), info.ModTime(), rs)
}

// statusRecorder captures the status code and response size for access logs.
type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += int64(n)
	return n, err
}

// lruCache is a concurrency-safe byte LRU cache for completed envelopes.
type lruCache struct {
	mu         sync.Mutex
	capEntries int
	capBytes   int64
	bytes      int64
	order      *list.List
	items      map[string]*list.Element
}

type cacheItem struct {
	key   string
	value []byte
}

func newLRUCache(capEntries int, capBytes int64) *lruCache {
	return &lruCache{
		capEntries: capEntries,
		capBytes:   capBytes,
		order:      list.New(),
		items:      make(map[string]*list.Element),
	}
}

func (c *lruCache) Get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.order.MoveToFront(el)
		return el.Value.(*cacheItem).value, true
	}
	return nil, false
}

func (c *lruCache) Put(key string, value []byte) {
	if int64(len(value)) > c.capBytes || c.capEntries <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.order.MoveToFront(el)
		item := el.Value.(*cacheItem)
		c.bytes += int64(len(value)) - int64(len(item.value))
		item.value = value
	} else {
		el := c.order.PushFront(&cacheItem{key: key, value: value})
		c.items[key] = el
		c.bytes += int64(len(value))
	}
	for c.order.Len() > c.capEntries || c.bytes > c.capBytes {
		back := c.order.Back()
		if back == nil {
			break
		}
		item := back.Value.(*cacheItem)
		c.order.Remove(back)
		delete(c.items, item.key)
		c.bytes -= int64(len(item.value))
	}
}
