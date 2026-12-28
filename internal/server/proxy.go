package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"

	"github.com/Auchrio/opennews-toolkit/internal/envelope"
	"github.com/Auchrio/opennews-toolkit/internal/manifest"
	"github.com/Auchrio/opennews-toolkit/internal/media"
)

func (s *Server) serveProxy(host *sourceHost, w http.ResponseWriter, r *http.Request, rel string) {
	if rel == "manifest.json" {
		s.serveProxyManifest(host, w, r)
		return
	}
	if host.archivePaths[rel] {
		s.serveProxyArchive(host, w, r, rel)
		return
	}
	if strings.HasSuffix(rel, ".encrypted") {
		s.serveProxyEncrypted(host, w, r, rel)
		return
	}
	if s.cfg.AllowPlaintext {
		s.servePlain(host, w, r, rel)
		return
	}
	http.NotFound(w, r)
}

func etagFor(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

func etagMatches(header, etag string) bool {
	for _, part := range strings.Split(header, ",") {
		p := strings.TrimSpace(part)
		if p == "*" {
			return true
		}
		if p == etag {
			return true
		}
		if strings.TrimPrefix(p, "W/") == strings.TrimPrefix(etag, "W/") && p != "" {
			return true
		}
	}
	return false
}

func writeJSONResponse(w http.ResponseWriter, r *http.Request, data []byte) {
	etag := etagFor(data)
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Accept-Ranges", "none")
	h.Set("ETag", etag)
	if inm := r.Header.Get("If-None-Match"); inm != "" && etagMatches(inm, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

// proxyManifestBytes produces the manifest response body with rewritten
// .encrypted references.
func (s *Server) proxyManifestBytes(host *sourceHost) ([]byte, error) {
	data, err := fs.ReadFile(host.fsys, "manifest.json")
	if err != nil {
		return nil, err
	}
	if envelope.IsEnvelope(data) {
		return nil, fmt.Errorf("manifest.json is not plaintext")
	}
	m, err := manifest.Parse(data)
	if err != nil {
		return nil, err
	}
	rewriteOpts := manifest.RewriteOptions{EncryptRemote: s.cfg.EncryptRemote}
	rewriteManifestRef := func(ref string) string {
		if manifest.IsLocalRelativeRef(ref) || (s.cfg.EncryptRemote && manifest.IsRemoteRef(ref)) {
			return manifest.RewriteURL(ref, manifest.RewriteEncrypt, rewriteOpts)
		}
		return ref
	}
	for i := range m.Stories {
		st := &m.Stories[i]
		if manifest.IsLocalRelativeRef(st.Link) {
			st.Link = rewriteManifestRef(st.Link)
			st.Encrypted = true
		} else if strings.HasSuffix(stripQuery(st.Link), ".encrypted") {
			st.Encrypted = true
		}
		if st.Thumbnail != "" {
			st.Thumbnail = rewriteManifestRef(st.Thumbnail)
		}
	}
	m.Source.Logo = rewriteManifestRef(m.Source.Logo)
	m.Source.Avatar = rewriteManifestRef(m.Source.Avatar)
	return m.MarshalIndent()
}

func stripQuery(ref string) string {
	if i := strings.IndexAny(ref, "?#"); i >= 0 {
		return ref[:i]
	}
	return ref
}

func (s *Server) serveProxyManifest(host *sourceHost, w http.ResponseWriter, r *http.Request) {
	plain, err := s.proxyManifestBytes(host)
	if err != nil {
		http.Error(w, "manifest unavailable", http.StatusInternalServerError)
		return
	}
	var body []byte
	if s.cfg.EncryptManifest {
		key := "manifest|" + host.name + "|" + hashHex(plain) + "|" + host.keyFingerprint + "|enc"
		if !s.cfg.NoCache {
			if cached, ok := s.cache.Get(key); ok {
				writeJSONResponse(w, r, cached)
				return
			}
		}
		s.sem <- struct{}{}
		env, encErr := envelope.Encrypt(host.passphrase, plain, "")
		<-s.sem
		if encErr != nil {
			http.Error(w, "encryption failed", http.StatusInternalServerError)
			return
		}
		body, err = env.Marshal()
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		if !s.cfg.NoCache {
			s.cache.Put(key, body)
		}
	} else {
		body = plain
	}
	writeJSONResponse(w, r, body)
}

func hashHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// proxyArchiveBytes produces an archive file response body with rewritten
// .encrypted story, thumbnail, and image references. Archive story links and
// thumbnails resolve relative to the archive file URL, so relative references
// are rewritten in place.
func (s *Server) proxyArchiveBytes(host *sourceHost, rel string) ([]byte, error) {
	data, err := fs.ReadFile(host.fsys, rel)
	if err != nil {
		return nil, err
	}
	if envelope.IsEnvelope(data) {
		return nil, fmt.Errorf("archive %s is not plaintext", rel)
	}
	archive, err := manifest.ParseArchive(data)
	if err != nil {
		return nil, err
	}
	rewriteOpts := manifest.RewriteOptions{EncryptRemote: s.cfg.EncryptRemote}
	rewriteArchiveRef := func(ref string) string {
		if manifest.IsLocalRelativeRef(ref) || (s.cfg.EncryptRemote && manifest.IsRemoteRef(ref)) {
			return manifest.RewriteURL(ref, manifest.RewriteEncrypt, rewriteOpts)
		}
		return ref
	}
	for i := range archive.Stories {
		st := &archive.Stories[i]
		if manifest.IsLocalRelativeRef(st.Link) {
			st.Link = rewriteArchiveRef(st.Link)
			st.Encrypted = true
		} else if strings.HasSuffix(stripQuery(st.Link), ".encrypted") {
			st.Encrypted = true
		}
		if st.Thumbnail != "" {
			st.Thumbnail = rewriteArchiveRef(st.Thumbnail)
		}
	}
	return archive.MarshalIndent()
}

func (s *Server) serveProxyArchive(host *sourceHost, w http.ResponseWriter, r *http.Request, rel string) {
	plain, err := s.proxyArchiveBytes(host, rel)
	if err != nil {
		http.Error(w, "archive unavailable", http.StatusInternalServerError)
		return
	}
	var body []byte
	if s.cfg.EncryptManifest {
		key := "archive|" + host.name + "|" + rel + "|" + hashHex(plain) + "|" + host.keyFingerprint + "|enc"
		if !s.cfg.NoCache {
			if cached, ok := s.cache.Get(key); ok {
				writeJSONResponse(w, r, cached)
				return
			}
		}
		s.sem <- struct{}{}
		env, encErr := envelope.Encrypt(host.passphrase, plain, "")
		<-s.sem
		if encErr != nil {
			http.Error(w, "encryption failed", http.StatusInternalServerError)
			return
		}
		body, err = env.Marshal()
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		if !s.cfg.NoCache {
			s.cache.Put(key, body)
		}
	} else {
		body = plain
	}
	writeJSONResponse(w, r, body)
}

func (s *Server) serveProxyEncrypted(host *sourceHost, w http.ResponseWriter, r *http.Request, rel string) {
	stripped := strings.TrimSuffix(rel, ".encrypted")
	if stripped == "" {
		http.NotFound(w, r)
		return
	}
	f, err := host.fsys.Open(stripped)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		_ = f.Close()
		http.NotFound(w, r)
		return
	}
	if info.Size() > s.cfg.MaxFileSize {
		_ = f.Close()
		http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, s.cfg.MaxFileSize+1))
	_ = f.Close()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if int64(len(data)) > s.cfg.MaxFileSize {
		http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
		return
	}

	kind := manifest.ContentKindForPath(stripped)
	mediaType := ""
	plaintext := data
	if kind != "" {
		rewriteOpts := manifest.RewriteOptions{EncryptRemote: s.cfg.EncryptRemote}
		rewritten, err := manifest.RewriteContent(data, kind, manifest.RewriteEncrypt, rewriteOpts)
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		plaintext = rewritten
	} else {
		mediaType = media.MimeTypeForData(stripped, data)
		if mediaType == "" {
			mediaType = "application/octet-stream"
		}
	}

	key := fmt.Sprintf("file|%s|%s|%s|%s|%t", host.name, stripped, hashHex(data), host.keyFingerprint, s.cfg.EncryptRemote)
	if !s.cfg.NoCache {
		if cached, ok := s.cache.Get(key); ok {
			writeJSONResponse(w, r, cached)
			return
		}
	}

	s.sem <- struct{}{}
	env, err := envelope.Encrypt(host.passphrase, plaintext, mediaType)
	<-s.sem
	if err != nil {
		http.Error(w, "encryption failed", http.StatusInternalServerError)
		return
	}
	body, err := env.Marshal()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !s.cfg.NoCache {
		s.cache.Put(key, body)
	}
	writeJSONResponse(w, r, body)
}
