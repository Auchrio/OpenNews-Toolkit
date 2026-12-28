package manifest

import (
	"bytes"
	"io"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// ContentKind identifies the story format.
type ContentKind string

const (
	KindHTML     ContentKind = "html"
	KindMarkdown ContentKind = "md"
)

// RewriteMode selects whether relative references gain or lose .encrypted.
type RewriteMode int

const (
	RewriteEncrypt RewriteMode = iota + 1
	RewriteDecrypt
)

// RewriteOptions controls URL rewriting.
type RewriteOptions struct {
	EncryptRemote bool
}

// ContentKindForPath returns the story kind from an extension, ignoring a
// trailing .encrypted.
func ContentKindForPath(p string) ContentKind {
	p = stripQueryAndFragment(p)
	p = strings.TrimSuffix(p, ".encrypted")
	switch strings.ToLower(path.Ext(p)) {
	case ".html", ".htm":
		return KindHTML
	case ".md", ".markdown":
		return KindMarkdown
	default:
		return ""
	}
}

// IsDataRef reports whether a reference is a data URI.
func IsDataRef(ref string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(ref)), "data:")
}

// IsRemoteRef reports whether a reference has an http(s) or protocol-relative
// URL.
func IsRemoteRef(ref string) bool {
	ref = strings.TrimSpace(ref)
	lower := strings.ToLower(ref)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(ref, "//")
}

// IsLocalRelativeRef reports whether a reference is a path relative to the
// manifest root.
func IsLocalRelativeRef(ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "#") || IsDataRef(ref) || IsRemoteRef(ref) {
		return false
	}
	if strings.HasPrefix(ref, "/") {
		return false
	}
	return true
}

func splitRefSuffix(ref string) (base, suffix string) {
	if i := strings.IndexAny(ref, "?#"); i >= 0 {
		return ref[:i], ref[i:]
	}
	return ref, ""
}

func stripQueryAndFragment(ref string) string {
	base, _ := splitRefSuffix(ref)
	return base
}

// RewriteURL appends or removes the .encrypted suffix on an image or manifest
// reference according to mode.
func RewriteURL(ref string, mode RewriteMode, opts RewriteOptions) string {
	if ref == "" {
		return ref
	}
	leading := ref[:len(ref)-len(strings.TrimLeft(ref, " \t\r\n"))]
	trailing := ref[len(strings.TrimRight(ref, " \t\r\n")):]
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return ref
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(lower, "data:") {
		return ref
	}
	remote := IsRemoteRef(trimmed)
	absolutePath := !remote && strings.HasPrefix(trimmed, "/")

	base, suffix := splitRefSuffix(trimmed)
	changed := false
	switch mode {
	case RewriteEncrypt:
		if remote && !opts.EncryptRemote {
			return ref
		}
		if absolutePath {
			return ref
		}
		if base != "" && !strings.HasSuffix(base, "/") && !strings.HasSuffix(base, ".encrypted") {
			base += ".encrypted"
			changed = true
		}
	case RewriteDecrypt:
		if strings.HasSuffix(base, ".encrypted") {
			base = strings.TrimSuffix(base, ".encrypted")
			changed = true
		}
	default:
		return ref
	}
	if !changed {
		return ref
	}
	return leading + base + suffix + trailing
}

// RewriteRefForEncryption is a convenience wrapper for manifest references.
func RewriteRefForEncryption(ref string, opts RewriteOptions) string {
	return RewriteURL(ref, RewriteEncrypt, opts)
}

// RewriteRefForDecryption strips .encrypted from a manifest reference.
func RewriteRefForDecryption(ref string) string {
	return RewriteURL(ref, RewriteDecrypt, RewriteOptions{})
}

// LocalRefRelPath returns the clean slash-separated path inside a source for a
// local relative reference, rejecting references that escape the root.
func LocalRefRelPath(ref string) (string, bool) {
	return LocalRefRelPathFrom("", ref)
}

// LocalRefRelPathFrom resolves a local relative reference relative to a
// slash-separated base directory inside the source root ("" or "." for the
// root), rejecting references that escape the source root.
func LocalRefRelPathFrom(baseDir, ref string) (string, bool) {
	if !IsLocalRelativeRef(ref) {
		return "", false
	}
	base, _ := splitRefSuffix(strings.TrimSpace(ref))
	if base == "" {
		return "", false
	}
	if unescaped, err := url.PathUnescape(base); err == nil {
		base = unescaped
	}
	base = strings.ReplaceAll(base, "\\", "/")
	joined := path.Clean(base)
	if baseDir != "" && baseDir != "." {
		joined = path.Clean(path.Join(baseDir, base))
	}
	if joined == "." || joined == ".." || strings.HasPrefix(joined, "../") || strings.HasPrefix(joined, "/") {
		return "", false
	}
	return joined, true
}

// LocalRefPath resolves a local relative reference under root.
func LocalRefPath(root, ref string) (string, bool) {
	rel, ok := LocalRefRelPath(ref)
	if !ok {
		return "", false
	}
	return filepath.Join(root, filepath.FromSlash(rel)), true
}

var (
	reMDInlineImage = regexp.MustCompile(`!\[[^\]]*\]\(\s*(<[^>]*>|[^)\s]+)(?:\s+[^)]*)?\)`)
	reMDWikiImage   = regexp.MustCompile(`!\[\[([^\]|#]+)((?:\|[^\]]*)?)\]\]`)
)

func rewriteInlineMarkdownImages(s string, fn func(string) string, refs *[]string) string {
	return reMDInlineImage.ReplaceAllStringFunc(s, func(match string) string {
		idx := reMDInlineImage.FindStringSubmatchIndex(match)
		if len(idx) < 4 {
			return match
		}
		urlStart, urlEnd := idx[2], idx[3]
		rawURL := match[urlStart:urlEnd]
		urlValue := rawURL
		angled := strings.HasPrefix(rawURL, "<") && strings.HasSuffix(rawURL, ">")
		if angled {
			urlValue = rawURL[1 : len(rawURL)-1]
		}
		if refs != nil {
			*refs = append(*refs, urlValue)
		}
		if fn == nil {
			return match
		}
		newURL := fn(urlValue)
		if newURL == urlValue {
			return match
		}
		if angled {
			newURL = "<" + newURL + ">"
		}
		return match[:urlStart] + newURL + match[urlEnd:]
	})
}

func rewriteWikiMarkdownImages(s string, fn func(string) string, refs *[]string) string {
	return reMDWikiImage.ReplaceAllStringFunc(s, func(match string) string {
		idx := reMDWikiImage.FindStringSubmatchIndex(match)
		if len(idx) < 4 {
			return match
		}
		urlStart, urlEnd := idx[2], idx[3]
		rawURL := match[urlStart:urlEnd]
		if refs != nil {
			*refs = append(*refs, rawURL)
		}
		if fn == nil {
			return match
		}
		newURL := fn(rawURL)
		if newURL == rawURL {
			return match
		}
		return match[:urlStart] + newURL + match[urlEnd:]
	})
}

func rewriteMarkdown(content []byte, fn func(string) string, refs *[]string) []byte {
	s := rewriteInlineMarkdownImages(string(content), fn, refs)
	s = rewriteWikiMarkdownImages(s, fn, refs)
	return []byte(s)
}

func rewriteSrcsetValue(value string, fn func(string) string, refs *[]string) string {
	var out strings.Builder
	i := 0
	changed := false
	for i < len(value) {
		sepStart := i
		for i < len(value) && isSrcsetSpaceOrComma(value[i]) {
			i++
		}
		out.WriteString(value[sepStart:i])
		if i >= len(value) {
			break
		}
		urlStart := i
		lowerRest := strings.ToLower(value[i:])
		if strings.HasPrefix(lowerRest, "data:") {
			for i < len(value) && !isSrcsetSpace(value[i]) {
				i++
			}
		} else {
			for i < len(value) && !isSrcsetSpace(value[i]) && value[i] != ',' {
				i++
			}
		}
		urlValue := value[urlStart:i]
		if refs != nil {
			*refs = append(*refs, urlValue)
		}
		newURL := urlValue
		if fn != nil {
			newURL = fn(urlValue)
		}
		if newURL != urlValue {
			changed = true
		}
		out.WriteString(newURL)
		descStart := i
		for i < len(value) && value[i] != ',' {
			i++
		}
		out.WriteString(value[descStart:i])
	}
	if fn == nil || !changed {
		return value
	}
	return out.String()
}

func isSrcsetSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\f'
}

func isSrcsetSpaceOrComma(b byte) bool {
	return isSrcsetSpace(b) || b == ','
}

// rewriteHTML processes HTML image references. A nil fn only collects refs.
func rewriteHTML(content []byte, fn func(string) string, refs *[]string) ([]byte, error) {
	z := html.NewTokenizer(bytes.NewReader(content))
	var out bytes.Buffer
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			if err := z.Err(); err != nil && err != io.EOF {
				return nil, err
			}
			break
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			out.Write(z.Raw())
			continue
		}
		tok := z.Token()
		tag := strings.ToLower(tok.Data)
		modified := false
		for i := range tok.Attr {
			name := strings.ToLower(tok.Attr[i].Key)
			isSrcset := (tag == "img" || tag == "source") && name == "srcset"
			isSingle := (tag == "img" && name == "src") || (tag == "video" && name == "poster")
			if !isSrcset && !isSingle {
				continue
			}
			if isSrcset {
				newValue := rewriteSrcsetValue(tok.Attr[i].Val, fn, refs)
				if newValue != tok.Attr[i].Val {
					tok.Attr[i].Val = newValue
					modified = true
				}
			} else {
				if refs != nil {
					*refs = append(*refs, tok.Attr[i].Val)
				}
				if fn != nil {
					newValue := fn(tok.Attr[i].Val)
					if newValue != tok.Attr[i].Val {
						tok.Attr[i].Val = newValue
						modified = true
					}
				}
			}
		}
		if modified {
			out.WriteString(tok.String())
		} else {
			out.Write(z.Raw())
		}
	}
	return out.Bytes(), nil
}

// RewriteContent rewrites image references in Markdown or HTML story content.
func RewriteContent(content []byte, kind ContentKind, mode RewriteMode, opts RewriteOptions) ([]byte, error) {
	if kind == "" {
		return content, nil
	}
	fn := func(ref string) string { return RewriteURL(ref, mode, opts) }
	switch kind {
	case KindMarkdown:
		return rewriteMarkdown(content, fn, nil), nil
	case KindHTML:
		return rewriteHTML(content, fn, nil)
	default:
		return content, nil
	}
}

// CollectMediaRefs returns every image URL referenced in Markdown or HTML,
// in first-seen order, without duplicates.
func CollectMediaRefs(content []byte, kind ContentKind) ([]string, error) {
	var raw []string
	switch kind {
	case KindMarkdown:
		rewriteMarkdown(content, nil, &raw)
	case KindHTML:
		if _, err := rewriteHTML(content, nil, &raw); err != nil {
			return nil, err
		}
	default:
		return nil, nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, ref := range raw {
		ref = strings.TrimSpace(ref)
		if ref == "" || seen[ref] {
			continue
		}
		seen[ref] = true
		out = append(out, ref)
	}
	return out, nil
}
