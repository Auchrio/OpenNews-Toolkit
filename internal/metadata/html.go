package metadata

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"

	"github.com/Auchrio/opennews-toolkit/internal/media"
)

// Result contains metadata extracted from a story file. Fields may be empty.
type Result struct {
	Title        string
	Author       string
	Preview      string
	PublishedAt  string
	ThumbnailURI string // data: URI if extracted from HTML, otherwise a URL
	SourceURL    string
}

// Extractor extracts story metadata from a file.
type Extractor interface {
	Extract(path string) (Result, error)
}

// Options configure metadata extraction.
type Options struct {
	MaxPreview            int
	FetchRemoteThumbnails bool
	HTTPClient            *http.Client
}

const (
	defaultMaxPreview  = 280
	maxRemoteThumbnail = 12 << 20
	defaultHTTPTimeout = 15 * time.Second
)

var (
	reByPrefix    = regexp.MustCompile(`(?i)^\s*by[\s:]+`)
	reDataAPrefix = regexp.MustCompile(`(?i)^data:`)
)

// ForPath returns an extractor for the file's extension.
func ForPath(path string, opts Options) (Extractor, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".html", ".htm":
		return &HTMLExtractor{Options: opts}, nil
	case ".md", ".markdown":
		return &MarkdownExtractor{Options: opts}, nil
	default:
		return nil, fmt.Errorf("unsupported story format %q", filepath.Ext(path))
	}
}

// ExtractFile extracts metadata using the extractor for the file extension.
func ExtractFile(path string, opts Options) (Result, error) {
	ex, err := ForPath(path, opts)
	if err != nil {
		return Result{}, err
	}
	return ex.Extract(path)
}

// HTMLExtractor extracts metadata from single-file or full-page HTML.
type HTMLExtractor struct {
	Options Options
}

func (h *HTMLExtractor) maxPreview() int {
	if h.Options.MaxPreview > 0 {
		return h.Options.MaxPreview
	}
	return defaultMaxPreview
}

// Extract parses HTML with golang.org/x/net/html. Scripts are never executed.
func (h *HTMLExtractor) Extract(path string) (Result, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Result{}, err
	}
	return h.ExtractBytes(data, path)
}

// ExtractBytes extracts metadata from HTML content. The path is only used for
// filename fallbacks.
func (h *HTMLExtractor) ExtractBytes(data []byte, path string) (Result, error) {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return Result{}, fmt.Errorf("parse html: %w", err)
	}
	res := Result{}
	metas := collectMeta(doc)

	res.SourceURL = extractCanonicalURL(doc, metas)
	res.Title = extractHTMLTitle(doc, path)
	res.Author = extractHTMLAuthor(doc, metas)
	res.PublishedAt = extractHTMLPublishedAt(doc, metas, res.SourceURL)
	res.Preview = extractHTMLPreview(doc, h.maxPreview())
	res.ThumbnailURI = h.extractThumbnail(doc, metas, res.SourceURL)
	return res, nil
}

func walkHTML(n *html.Node, ancestors []*html.Node, visit func(n *html.Node, ancestors []*html.Node)) {
	visit(n, ancestors)
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walkHTML(c, append(ancestors[:len(ancestors):len(ancestors)], n), visit)
	}
}

func attrValue(n *html.Node, key string) string {
	if n == nil || n.Type != html.ElementNode {
		return ""
	}
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, key string) bool {
	if n == nil || n.Type != html.ElementNode {
		return false
	}
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return true
		}
	}
	return false
}

func attrTokens(n *html.Node) []string {
	if n == nil || n.Type != html.ElementNode {
		return nil
	}
	var tokens []string
	for _, a := range n.Attr {
		key := strings.ToLower(a.Key)
		switch key {
		case "class", "id", "data-testid", "data-component", "data-module", "itemprop", "role", "name":
			for _, tok := range strings.Fields(strings.ToLower(a.Val)) {
				tokens = append(tokens, tok)
			}
		}
	}
	return tokens
}

func attrContainsAny(n *html.Node, substrings ...string) bool {
	if n == nil || n.Type != html.ElementNode {
		return false
	}
	for _, a := range n.Attr {
		key := strings.ToLower(a.Key)
		if key != "class" && key != "id" && key != "data-testid" && key != "data-component" && key != "itemprop" && key != "name" {
			continue
		}
		val := strings.ToLower(a.Val)
		for _, sub := range substrings {
			if strings.Contains(val, sub) {
				return true
			}
		}
	}
	return false
}

func isHidden(n *html.Node) bool {
	if hasAttr(n, "hidden") {
		return true
	}
	if strings.EqualFold(attrValue(n, "aria-hidden"), "true") {
		return true
	}
	style := strings.ToLower(attrValue(n, "style"))
	if strings.Contains(style, "display:none") || strings.Contains(style, "display: none") {
		return true
	}
	return false
}

func normalizeSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// textOf concatenates descendant text, skipping script/style and elements for
// which skip returns true.
func textOf(n *html.Node, skip func(*html.Node) bool) string {
	var b strings.Builder
	var rec func(*html.Node)
	rec = func(node *html.Node) {
		switch node.Type {
		case html.TextNode:
			b.WriteString(node.Data)
			return
		case html.ElementNode:
			switch strings.ToLower(node.Data) {
			case "script", "style", "noscript", "template", "svg":
				return
			}
			if isHidden(node) {
				return
			}
			if skip != nil && skip(node) {
				return
			}
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			rec(c)
		}
	}
	if n.Type == html.ElementNode && n.Data != "#document" {
		// Include the node itself unless it is the document root.
		skipSelf := false
		if skip != nil {
			skipSelf = skip(n)
		}
		if skipSelf {
			return ""
		}
		if n.Data == "script" || n.Data == "style" {
			return ""
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		rec(c)
	}
	return b.String()
}

func collectMeta(doc *html.Node) map[string]string {
	metas := make(map[string]string)
	walkHTML(doc, nil, func(n *html.Node, _ []*html.Node) {
		if n.Type != html.ElementNode || n.Data != "meta" {
			return
		}
		content := strings.TrimSpace(attrValue(n, "content"))
		if content == "" {
			return
		}
		for _, key := range []string{"property", "name", "itemprop", "http-equiv"} {
			value := strings.ToLower(strings.TrimSpace(attrValue(n, key)))
			if value == "" {
				continue
			}
			if _, exists := metas[value]; !exists {
				metas[value] = content
			}
		}
	})
	return metas
}

func extractCanonicalURL(doc *html.Node, metas map[string]string) string {
	var canonical string
	walkHTML(doc, nil, func(n *html.Node, _ []*html.Node) {
		if canonical != "" || n.Type != html.ElementNode || n.Data != "link" {
			return
		}
		rel := strings.ToLower(attrValue(n, "rel"))
		for _, part := range strings.Fields(rel) {
			if part == "canonical" {
				canonical = strings.TrimSpace(attrValue(n, "href"))
				return
			}
		}
	})
	if canonical != "" {
		return canonical
	}
	for _, key := range []string{"og:url", "twitter:url", "sourceurl", "source-url", "canonical"} {
		if value := strings.TrimSpace(metas[key]); value != "" {
			return value
		}
	}
	return ""
}

func filenameTitle(path string) string {
	base := filepath.Base(path)
	ext := filepath.Ext(base)
	base = strings.TrimSuffix(base, ext)
	return strings.TrimSpace(base)
}

func isHeadingOrChrome(n *html.Node) bool {
	switch strings.ToLower(n.Data) {
	case "script", "style", "noscript", "template", "svg":
		return true
	}
	if isHidden(n) {
		return true
	}
	return attrContainsAny(n, "location", "enhanced-byline")
}

func extractHTMLTitle(doc *html.Node, path string) string {
	var title string
	walkHTML(doc, nil, func(n *html.Node, _ []*html.Node) {
		if title != "" || n.Type != html.ElementNode {
			return
		}
		switch n.Data {
		case "h1":
			t := normalizeSpace(textOf(n, nil))
			t = strings.TrimSpace(t)
			if t != "" {
				title = t
			}
		}
	})
	if title != "" {
		return title
	}
	walkHTML(doc, nil, func(n *html.Node, ancestors []*html.Node) {
		if title != "" || n.Type != html.ElementNode || n.Data != "title" {
			return
		}
		t := normalizeSpace(textOf(n, nil))
		if t != "" {
			title = t
		}
	})
	if title != "" {
		return title
	}
	return filenameTitle(path)
}

func isBylineElement(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	if isHidden(n) {
		return false
	}
	if strings.EqualFold(attrValue(n, "id"), "enhanced-byline") {
		return false
	}
	if attrContainsAny(n, "byline-location", "byline_location") {
		return false
	}
	return attrContainsAny(n, "byline")
}

func cleanAuthor(raw string) string {
	s := normalizeSpace(raw)
	s = strings.Trim(s, "|,; ")
	if s == "" {
		return ""
	}
	s = reByPrefix.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	if strings.HasPrefix(strings.ToLower(s), "http://") || strings.HasPrefix(strings.ToLower(s), "https://") {
		return ""
	}
	return s
}

func extractHTMLAuthor(doc *html.Node, metas map[string]string) string {
	var author string
	walkHTML(doc, nil, func(n *html.Node, ancestors []*html.Node) {
		if author != "" {
			return
		}
		if !isBylineElement(n) {
			return
		}
		// Skip bylines nested inside an excluded location block.
		for _, a := range ancestors {
			if strings.EqualFold(attrValue(a, "id"), "enhanced-byline") || attrContainsAny(a, "byline-location") {
				return
			}
		}
		text := textOf(n, func(child *html.Node) bool {
			return isHeadingOrChrome(child)
		})
		cleaned := cleanAuthor(text)
		if cleaned != "" {
			author = cleaned
		}
	})
	if author != "" {
		return author
	}
	for _, key := range []string{"author", "article:author", "book:author", "byl"} {
		if value := cleanAuthor(metas[key]); value != "" {
			return value
		}
	}
	return ""
}

func extractHTMLPublishedAt(doc *html.Node, metas map[string]string, sourceURL string) string {
	// 1. <time datetime="..."> elements, preferring those inside a header or
	// article or otherwise marked as dates.
	type timeCandidate struct {
		value     string
		preferred bool
		order     int
	}
	var candidates []timeCandidate
	order := 0
	walkHTML(doc, nil, func(n *html.Node, ancestors []*html.Node) {
		if n.Type != html.ElementNode || n.Data != "time" {
			return
		}
		order++
		preferred := false
		for _, a := range ancestors {
			switch strings.ToLower(a.Data) {
			case "header", "article":
				preferred = true
			}
			if a.Type == html.ElementNode && (attrContainsAny(a, "date", "published", "timestamp", "dateline", "pubdate")) {
				preferred = true
			}
		}
		if attrContainsAny(n, "date", "published", "timestamp", "time") {
			preferred = true
		}
		values := []string{strings.TrimSpace(attrValue(n, "datetime")), normalizeSpace(textOf(n, nil))}
		for _, v := range values {
			if v == "" {
				continue
			}
			if t, ok := ParseDate(v); ok {
				candidates = append(candidates, timeCandidate{value: t.Format(time.RFC3339), preferred: preferred, order: order})
				return
			}
		}
	})
	best := ""
	for _, c := range candidates {
		if c.preferred {
			best = c.value
			break
		}
	}
	if best == "" && len(candidates) > 0 {
		best = candidates[0].value
	}
	if best != "" {
		return best
	}

	// 2. Known meta tags.
	metaKeys := []string{
		"article:published_time", "og:article:published_time", "datepublished", "date_published",
		"publish-date", "publish_date", "pubdate", "publishdate", "parsely-pub-date",
		"sailthru.date", "dc.date.issued", "dcterms.created", "date", "article:published",
	}
	for _, key := range metaKeys {
		value := strings.TrimSpace(metas[key])
		if value == "" {
			continue
		}
		if t, ok := ParseDate(value); ok {
			return t.Format(time.RFC3339)
		}
		if d := DateFromText(value); d != "" {
			return d
		}
	}

	// 3. Date pattern in visible header text.
	var headerTexts []string
	walkHTML(doc, nil, func(n *html.Node, ancestors []*html.Node) {
		if n.Type != html.ElementNode {
			return
		}
		switch n.Data {
		case "header":
			headerTexts = append(headerTexts, textOf(n, nil))
		}
		if attrContainsAny(n, "date", "timestamp", "published", "dateline", "pubdate") {
			if len(ancestors) < 40 {
				headerTexts = append(headerTexts, textOf(n, nil))
			}
		}
	})
	for _, text := range headerTexts {
		if d := DateFromText(text); d != "" {
			return d
		}
	}

	// 4. Date in the source URL path.
	if sourceURL != "" {
		if d := DateFromURL(sourceURL); d != "" {
			return d
		}
	}
	return ""
}

var (
	excludedAncestorTags = map[string]bool{
		"header": true, "footer": true, "figure": true, "figcaption": true,
		"aside": true, "nav": true, "form": true, "button": true, "select": true,
		"option": true, "menu": true, "dialog": true,
	}
	excludedTokenSubstrings = []string{
		"related", "sidebar", "newsletter", "promo", "advert", "sponsor", "share",
		"social", "comment", "footer", "caption", "credit", "bio", "tag", "breadcrumb",
		"menu", "nav", "subscribe", "signup", "paywall", "toolbar", "widget",
		"recommend", "recirc", "disclaimer", "cookie", "modal", "popup", "banner",
		"byline", "dateline", "timestamps", "timestamp", "date", "meta",
	}
)

func isChromeElement(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	tag := strings.ToLower(n.Data)
	if excludedAncestorTags[tag] {
		return true
	}
	if isHidden(n) {
		return true
	}
	role := strings.ToLower(attrValue(n, "role"))
	switch role {
	case "navigation", "banner", "contentinfo", "complementary", "search", "form", "dialog", "menu", "menubar":
		return true
	}
	for _, tok := range attrTokens(n) {
		for _, sub := range excludedTokenSubstrings {
			// Match whole tokens or hyphen/underscore-separated parts to avoid
			// excluding words like "canvas" or "metadata" incorrectly.
			if tokenMatches(tok, sub) {
				return true
			}
		}
	}
	return false
}

func tokenMatches(token, sub string) bool {
	if token == sub {
		return true
	}
	parts := strings.FieldsFunc(token, func(r rune) bool {
		return r == '-' || r == '_' || r == ':'
	})
	for _, part := range parts {
		if part == sub {
			return true
		}
	}
	return false
}

func isExcludedParagraph(n *html.Node, ancestors []*html.Node) bool {
	if isChromeElement(n) {
		return true
	}
	for _, a := range ancestors {
		if a.Type == html.ElementNode && isChromeElement(a) {
			return true
		}
	}
	return false
}

// stripNoiseForText excludes location/byline sub-blocks inside paragraphs.
func previewText(n *html.Node) string {
	return normalizeSpace(textOf(n, nil))
}

func findPreviewParagraph(root *html.Node, maxPreview int) string {
	var found string
	walkHTML(root, nil, func(n *html.Node, ancestors []*html.Node) {
		if found != "" || n.Type != html.ElementNode || n.Data != "p" {
			return
		}
		if isExcludedParagraph(n, ancestors) {
			return
		}
		text := previewText(n)
		if len([]rune(text)) < 40 || len(strings.Fields(text)) < 6 {
			return
		}
		found = truncatePreview(text, maxPreview)
	})
	return found
}

func findArticleBodyContainers(doc *html.Node) []*html.Node {
	var containers []*html.Node
	walkHTML(doc, nil, func(n *html.Node, _ []*html.Node) {
		if n.Type != html.ElementNode {
			return
		}
		tag := strings.ToLower(n.Data)
		if tag == "article" {
			containers = append(containers, n)
		}
		if strings.EqualFold(attrValue(n, "data-unwall-nyt"), "1") {
			containers = append(containers, n)
		}
		for _, a := range n.Attr {
			key := strings.ToLower(a.Key)
			val := strings.ToLower(strings.TrimSpace(a.Val))
			if (key == "name" || key == "itemprop" || key == "id" || key == "class" || key == "data-testid" || key == "data-component") &&
				strings.Contains(val, "articlebody") {
				containers = append(containers, n)
			}
		}
		if strings.EqualFold(attrValue(n, "role"), "main") {
			containers = append(containers, n)
		}
	})
	return containers
}

func extractHTMLPreview(doc *html.Node, maxPreview int) string {
	for _, container := range findArticleBodyContainers(doc) {
		if p := findPreviewParagraph(container, maxPreview); p != "" {
			return p
		}
	}
	// Fall back to the document body, still excluding header/figure/aside/footer.
	body := doc
	walkHTML(doc, nil, func(n *html.Node, _ []*html.Node) {
		if body == doc && n.Type == html.ElementNode && n.Data == "body" {
			body = n
		}
	})
	return findPreviewParagraph(body, maxPreview)
}

func truncatePreview(text string, max int) string {
	if max <= 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	if max <= 3 {
		return string(runes[:max])
	}
	cut := strings.TrimSpace(string(runes[:max-3]))
	return cut + "..."
}

func srcsetURLs(value string) []string {
	var urls []string
	i := 0
	for i < len(value) {
		for i < len(value) && isSrcsetSeparator(value[i]) {
			i++
		}
		if i >= len(value) {
			break
		}
		start := i
		rest := strings.ToLower(value[i:])
		if strings.HasPrefix(rest, "data:") {
			for i < len(value) && !isSrcsetSpace(value[i]) {
				i++
			}
		} else {
			for i < len(value) && !isSrcsetSpace(value[i]) && value[i] != ',' {
				i++
			}
		}
		urls = append(urls, value[start:i])
		for i < len(value) && value[i] != ',' {
			i++
		}
	}
	return urls
}

func isSrcsetSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\f'
}

func isSrcsetSeparator(b byte) bool {
	return isSrcsetSpace(b) || b == ','
}

// DecodeDataURI decodes a data: URI into its media type and bytes.
func DecodeDataURI(raw string) (mediaType string, data []byte, ok bool) {
	raw = strings.TrimSpace(raw)
	if !reDataAPrefix.MatchString(raw) {
		return "", nil, false
	}
	rest := raw[5:]
	comma := strings.IndexByte(rest, ',')
	if comma < 0 {
		return "", nil, false
	}
	meta := rest[:comma]
	payload := rest[comma+1:]
	parts := strings.Split(meta, ";")
	mediaType = media.CleanMediaType(parts[0])
	isBase64 := false
	for _, p := range parts[1:] {
		if strings.EqualFold(strings.TrimSpace(p), "base64") {
			isBase64 = true
		}
	}
	if isBase64 {
		compact := strings.Map(func(r rune) rune {
			if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
				return -1
			}
			return r
		}, payload)
		if decoded, err := base64.StdEncoding.DecodeString(compact); err == nil {
			data = decoded
		} else if decoded, err := base64.RawStdEncoding.DecodeString(compact); err == nil {
			data = decoded
		} else if unescaped, err := url.PathUnescape(payload); err == nil {
			if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(unescaped)); err == nil {
				data = decoded
			}
		}
		if data == nil {
			return "", nil, false
		}
	} else {
		decoded, err := url.PathUnescape(payload)
		if err != nil {
			return "", nil, false
		}
		data = []byte(decoded)
	}
	if mediaType == "" {
		return "", nil, false
	}
	return mediaType, data, true
}

func buildDataURI(mediaType string, data []byte) string {
	return "data:" + media.CleanMediaType(mediaType) + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// extractThumbnail returns the first embedded image data URI. When remote
// thumbnail fetching is enabled and no embedded image exists, the first
// remote image is downloaded and returned as a data URI.
func (h *HTMLExtractor) extractThumbnail(doc *html.Node, metas map[string]string, sourceURL string) string {
	var embedded string
	var firstRemote string
	walkHTML(doc, nil, func(n *html.Node, _ []*html.Node) {
		if embedded != "" || n.Type != html.ElementNode {
			return
		}
		tag := strings.ToLower(n.Data)
		if tag != "img" && tag != "source" {
			return
		}
		if tag == "source" && !hasAttr(n, "srcset") {
			return
		}
		var urls []string
		if src := strings.TrimSpace(attrValue(n, "src")); src != "" {
			urls = append(urls, src)
		}
		if srcset := attrValue(n, "srcset"); srcset != "" {
			urls = append(urls, srcsetURLs(srcset)...)
		}
		for _, u := range urls {
			u = strings.TrimSpace(u)
			if u == "" {
				continue
			}
			if reDataAPrefix.MatchString(u) {
				mediaType, _, ok := DecodeDataURI(u)
				if ok && media.IsImageMime(mediaType) {
					embedded = u
					return
				}
				continue
			}
			lower := strings.ToLower(u)
			if strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(u, "#") {
				continue
			}
			if firstRemote == "" {
				firstRemote = u
			}
		}
	})
	if embedded != "" {
		return embedded
	}
	if !h.Options.FetchRemoteThumbnails {
		return ""
	}
	remote := firstRemote
	if remote == "" {
		for _, key := range []string{"og:image", "og:image:secure_url", "twitter:image", "twitter:image:src", "image"} {
			if value := strings.TrimSpace(metas[key]); value != "" {
				remote = value
				break
			}
		}
	}
	if remote == "" {
		return ""
	}
	resolved := remote
	if !IsAbsoluteURL(remote) {
		if base, err := url.Parse(sourceURL); err == nil && base.Scheme != "" && base.Host != "" {
			if rel, err := url.Parse(remote); err == nil {
				resolved = base.ResolveReference(rel).String()
			}
		} else {
			return ""
		}
	}
	data, mediaType, err := h.fetchRemote(resolved)
	if err != nil || len(data) == 0 {
		return ""
	}
	return buildDataURI(mediaType, data)
}

// IsAbsoluteURL reports whether raw has an http or https scheme.
func IsAbsoluteURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func (h *HTMLExtractor) fetchRemote(rawURL string) ([]byte, string, error) {
	client := h.Options.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	resp, err := client.Get(rawURL)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("fetch thumbnail: status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRemoteThumbnail+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > maxRemoteThumbnail {
		return nil, "", fmt.Errorf("remote thumbnail too large")
	}
	mediaType := media.CleanMediaType(resp.Header.Get("Content-Type"))
	if !media.IsImageMime(mediaType) {
		mediaType = media.CleanMediaType(media.MimeTypeForData(rawURL, data))
	}
	if !media.IsImageMime(mediaType) {
		return nil, "", fmt.Errorf("remote thumbnail is not an image")
	}
	return data, mediaType, nil
}

// RuneCount returns the number of runes in a string.
func RuneCount(s string) int {
	return utf8.RuneCountInString(s)
}
