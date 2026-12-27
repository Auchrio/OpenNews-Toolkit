// Package media contains small MIME type helpers shared by the toolkit.
package media

import (
	"mime"
	"net/http"
	"path/filepath"
	"strings"
)

var imageMimeByExt = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".webp": "image/webp",
	".avif": "image/avif",
	".gif":  "image/gif",
	".svg":  "image/svg+xml",
	".bmp":  "image/bmp",
	".ico":  "image/x-icon",
	".tif":  "image/tiff",
	".tiff": "image/tiff",
}

var extByImageMime = map[string]string{
	"image/jpeg":    "jpg",
	"image/jpg":     "jpg",
	"image/png":     "png",
	"image/webp":    "webp",
	"image/avif":    "avif",
	"image/gif":     "gif",
	"image/svg+xml": "svg",
	"image/bmp":     "bmp",
	"image/x-icon":  "ico",
	"image/tiff":    "tif",
}

// CleanMediaType strips optional parameters and normalizes case.
func CleanMediaType(value string) string {
	if i := strings.IndexByte(value, ';'); i >= 0 {
		value = value[:i]
	}
	return strings.ToLower(strings.TrimSpace(value))
}

// ExtForMime maps an image MIME type to a file extension without a dot.
func ExtForMime(mediaType string) string {
	mt := CleanMediaType(mediaType)
	if ext, ok := extByImageMime[mt]; ok {
		return ext
	}
	if strings.HasPrefix(mt, "image/") {
		if exts, _ := mime.ExtensionsByType(mt); len(exts) > 0 {
			return strings.TrimPrefix(strings.ToLower(exts[0]), ".")
		}
		return "img"
	}
	return "bin"
}

// MimeTypeForPath returns a MIME type based on a filename extension.
func MimeTypeForPath(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if mt, ok := imageMimeByExt[ext]; ok {
		return mt
	}
	if ext == ".md" || ext == ".markdown" {
		return "text/markdown; charset=utf-8"
	}
	if mt := mime.TypeByExtension(ext); mt != "" {
		return mt
	}
	return ""
}

// MimeTypeForData chooses an image extension mapping first, then
// http.DetectContentType. The returned type has no charset parameter.
func MimeTypeForData(name string, data []byte) string {
	if mt := CleanMediaType(MimeTypeForPath(name)); mt != "" {
		return mt
	}
	mt := http.DetectContentType(data)
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = mt[:i]
	}
	return strings.TrimSpace(mt)
}

// IsImageMime reports whether a MIME type is an image type.
func IsImageMime(mediaType string) bool {
	return strings.HasPrefix(CleanMediaType(mediaType), "image/")
}
