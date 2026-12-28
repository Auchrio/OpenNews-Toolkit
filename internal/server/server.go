// Package server hosts an OpenNews source in plain, pre-encrypted, or
// proxy-encrypted mode.
package server

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Auchrio/opennews-toolkit/internal/collection"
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
	// Passphrases optionally overrides Passphrase per sub-source when hosting
	// a multi-source root, keyed by sub-directory name.
	Passphrases map[string]string
	VerifyKey   bool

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

// sourceHost is one hosted OpenNews source directory.
type sourceHost struct {
	name           string // empty for a single-source root or the hub manifest
	root           string
	fsys           fs.FS
	passphrase     string
	keyFingerprint string
	archivePaths   map[string]bool // proxy mode: archive files relative to root
}

func keyFingerprint(passphrase string) string {
	if passphrase == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("opennews-onkit-key-fingerprint:" + passphrase))
	return hex.EncodeToString(sum[:8])
}

// Server is an http.Handler hosting one OpenNews source or a multi-source root.
type Server struct {
	cfg     Config
	single  *sourceHost
	hub     *sourceHost // root manifest.json of a hub multi-source root
	sources map[string]*sourceHost
	order   []string
	multi   bool
	sem     chan struct{}
	cache   *lruCache
	logger  *log.Logger
}

// DiscoverSources reports whether root is a single-source directory (it
// contains manifest.json) or a multi-source root whose immediate
// subdirectories each contain a manifest.json. A root manifest.json whose
// source.recommendedSources point at local sub-source manifests marks a hub
// multi-source root. For multi-source roots it returns the sub-directory names.
func DiscoverSources(root string) (names []string, multi bool, err error) {
	layout, err := collection.Discover(root)
	if err != nil {
		return nil, false, err
	}
	return layout.Names, layout.Multi, nil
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

	names, multi, err := DiscoverSources(rootAbs)
	if err != nil {
		return nil, err
	}
	cfg.Root = rootAbs

	s := &Server{
		cfg:     cfg,
		sources: make(map[string]*sourceHost),
		sem:     make(chan struct{}, runtime.GOMAXPROCS(0)),
		cache:   newLRUCache(cfg.CacheEntries, cfg.CacheBytes),
		logger:  log.New(cfg.LogWriter, "onkit serve: ", log.LstdFlags),
	}
	makeHost := func(name string) *sourceHost {
		dir := rootAbs
		if name != "" {
			dir = filepath.Join(rootAbs, name)
		}
		pass := cfg.Passphrase
		if override, ok := cfg.Passphrases[name]; ok && override != "" {
			pass = override
		}
		return &sourceHost{
			name:           name,
			root:           dir,
			fsys:           os.DirFS(dir),
			passphrase:     pass,
			keyFingerprint: keyFingerprint(pass),
		}
	}

	var hosts []*sourceHost
	if multi {
		s.multi = true
		s.order = names
		if info, err := os.Stat(filepath.Join(rootAbs, "manifest.json")); err == nil && !info.IsDir() {
			s.hub = makeHost("")
			hosts = append(hosts, s.hub)
		}
		for _, name := range names {
			host := makeHost(name)
			s.sources[name] = host
			hosts = append(hosts, host)
		}
	} else {
		s.single = makeHost("")
		hosts = append(hosts, s.single)
	}

	for _, host := range hosts {
		if err := s.validateHost(host); err != nil {
			if host.name != "" {
				return nil, fmt.Errorf("source %q: %w", host.name, err)
			}
			if host == s.hub {
				return nil, fmt.Errorf("hub manifest: %w", err)
			}
			return nil, err
		}
	}
	return s, nil
}

func (s *Server) validateHost(host *sourceHost) error {
	manifestData, err := fs.ReadFile(host.fsys, "manifest.json")
	if err != nil {
		return fmt.Errorf("manifest.json is not readable: %w", err)
	}
	switch s.cfg.Mode {
	case ModeEncrypted:
		if envelope.IsEnvelope(manifestData) {
			if host.passphrase != "" {
				plain, _, err := envelope.ParseAndDecrypt(host.passphrase, manifestData)
				if err != nil {
					return fmt.Errorf("verify encrypted manifest: %w", err)
				}
				if err := verifyManifestRefs(host.fsys, plain, host.passphrase); err != nil {
					return fmt.Errorf("manifest validation: %w", err)
				}
			}
		} else if err := verifyManifestRefs(host.fsys, manifestData, host.passphrase); err != nil {
			return fmt.Errorf("manifest validation: %w", err)
		}
		if s.cfg.VerifyKey {
			if host.passphrase == "" {
				return fmt.Errorf("--verify-key requires a passphrase")
			}
			if err := verifyEncryptedKey(host); err != nil {
				return err
			}
		}
	case ModeProxy:
		if host.passphrase == "" {
			return fmt.Errorf("proxy mode requires a passphrase (use --key-env, --key-file, or --key-stdin)")
		}
		if envelope.IsEnvelope(manifestData) {
			return fmt.Errorf("proxy mode requires a plaintext manifest.json on disk")
		}
		m, err := manifest.Parse(manifestData)
		if err != nil {
			return fmt.Errorf("manifest validation: %w", err)
		}
		host.archivePaths = make(map[string]bool)
		for _, entry := range m.Archives {
			if !manifest.IsLocalRelativeRef(entry.URL) {
				continue
			}
			rel, ok := manifest.LocalRefRelPath(entry.URL)
			if !ok {
				return fmt.Errorf("manifest validation: archive %q is not a local relative path under the source root", entry.URL)
			}
			host.archivePaths[rel] = true
		}
	}
	return nil
}

func verifyManifestRefs(fsys fs.FS, data []byte, passphrase string) error {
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
	for _, entry := range m.Archives {
		if !manifest.IsLocalRelativeRef(entry.URL) {
			continue
		}
		rel, ok := manifest.LocalRefRelPath(entry.URL)
		if !ok {
			return fmt.Errorf("archive %s is not a local relative path under the source root", entry.URL)
		}
		if err := checkRefExists(fsys, entry.URL, "archive"); err != nil {
			return err
		}
		raw, err := fs.ReadFile(fsys, rel)
		if err != nil {
			return fmt.Errorf("archive %s is not readable: %w", rel, err)
		}
		archivePlain := raw
		if envelope.IsEnvelope(raw) {
			if passphrase == "" {
				continue
			}
			plain, _, err := envelope.ParseAndDecrypt(passphrase, raw)
			if err != nil {
				return fmt.Errorf("archive %s: %w", rel, err)
			}
			archivePlain = plain
		}
		archive, err := manifest.ParseArchive(archivePlain)
		if err != nil {
			return fmt.Errorf("archive %s: %w", rel, err)
		}
		baseDir := manifest.ArchiveBaseDir(rel)
		for _, st := range archive.Stories {
			if err := checkRefExistsFrom(fsys, baseDir, st.Link, "story"); err != nil {
				return fmt.Errorf("archive %s: %w", rel, err)
			}
			if st.Thumbnail != "" {
				if err := checkRefExistsFrom(fsys, baseDir, st.Thumbnail, "thumbnail"); err != nil {
					return fmt.Errorf("archive %s: %w", rel, err)
				}
			}
		}
	}
	return nil
}

func checkRefExists(fsys fs.FS, ref, kind string) error {
	return checkRefExistsFrom(fsys, "", ref, kind)
}

func checkRefExistsFrom(fsys fs.FS, baseDir, ref, kind string) error {
	rel, ok := manifest.LocalRefRelPathFrom(baseDir, ref)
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
func verifyEncryptedKey(host *sourceHost) error {
	data, err := fs.ReadFile(host.fsys, "manifest.json")
	if err == nil && envelope.IsEnvelope(data) {
		if _, _, err := envelope.ParseAndDecrypt(host.passphrase, data); err != nil {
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
		raw, err := fs.ReadFile(host.fsys, rel)
		if err != nil {
			continue
		}
		if _, _, err := envelope.ParseAndDecrypt(host.passphrase, raw); err != nil {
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
	if rel == "" && s.multi {
		s.serveIndex(rec, r)
		return
	}
	host, subRel, ok := s.route(rel)
	if !ok {
		http.Error(rec, "not found", http.StatusNotFound)
		return
	}

	switch s.cfg.Mode {
	case ModePlain:
		s.servePlain(host, rec, r, subRel)
	case ModeEncrypted:
		s.serveEncrypted(host, rec, r, subRel)
	case ModeProxy:
		s.serveProxy(host, rec, r, subRel)
	}
}

// route maps a cleaned request path to a hosted source and the path relative
// to that source's root.
func (s *Server) route(rel string) (*sourceHost, string, bool) {
	if !s.multi {
		if rel == "" {
			return nil, "", false
		}
		return s.single, rel, true
	}
	if rel == "" {
		return nil, "", false
	}
	name, sub, hasSlash := strings.Cut(rel, "/")
	if host, ok := s.sources[name]; ok {
		if !hasSlash || sub == "" {
			return nil, "", false
		}
		return host, sub, true
	}
	if s.hub != nil {
		return s.hub, rel, true
	}
	return nil, "", false
}

type sourceIndexEntry struct {
	Name              string `json:"name"`
	Manifest          string `json:"manifest"`
	ManifestEncrypted bool   `json:"manifestEncrypted"`
}

type sourceIndex struct {
	Manifest          string             `json:"manifest,omitempty"`
	ManifestEncrypted bool               `json:"manifestEncrypted,omitempty"`
	Sources           []sourceIndexEntry `json:"sources"`
}

// serveIndex lists the hosted sub-sources of a multi-source root at "/".
func (s *Server) serveIndex(w http.ResponseWriter, r *http.Request) {
	index := sourceIndex{Sources: make([]sourceIndexEntry, 0, len(s.order))}
	if s.hub != nil {
		index.Manifest = "/manifest.json"
		switch s.cfg.Mode {
		case ModeProxy:
			index.ManifestEncrypted = s.cfg.EncryptManifest
		case ModeEncrypted:
			if data, err := fs.ReadFile(s.hub.fsys, "manifest.json"); err == nil {
				index.ManifestEncrypted = envelope.IsEnvelope(data)
			}
		}
	}
	for _, name := range s.order {
		host := s.sources[name]
		entry := sourceIndexEntry{
			Name:     name,
			Manifest: (&url.URL{Path: "/" + name + "/manifest.json"}).EscapedPath(),
		}
		switch s.cfg.Mode {
		case ModeProxy:
			entry.ManifestEncrypted = s.cfg.EncryptManifest
		case ModeEncrypted:
			if data, err := fs.ReadFile(host.fsys, "manifest.json"); err == nil {
				entry.ManifestEncrypted = envelope.IsEnvelope(data)
			}
		}
		index.Sources = append(index.Sources, entry)
	}
	body, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	body = append(body, '\n')
	writeJSONResponse(w, r, body)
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
// The root path "/" is returned as an empty relative path.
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
		return "", true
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
func (s *Server) servePlain(host *sourceHost, w http.ResponseWriter, r *http.Request, rel string) {
	f, err := host.fsys.Open(rel)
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
func (s *Server) serveEncrypted(host *sourceHost, w http.ResponseWriter, r *http.Request, rel string) {
	f, err := host.fsys.Open(rel)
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
	isEnvelopePath := rel == "manifest.json" || strings.HasSuffix(strings.ToLower(rel), ".encrypted") || strings.HasSuffix(strings.ToLower(rel), ".json")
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
