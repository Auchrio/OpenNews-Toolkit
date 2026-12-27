package metadata

import (
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// MarkdownExtractor extracts metadata from Markdown story files.
type MarkdownExtractor struct {
	Options Options
}

func (m *MarkdownExtractor) maxPreview() int {
	if m.Options.MaxPreview > 0 {
		return m.Options.MaxPreview
	}
	return defaultMaxPreview
}

var (
	reMDHeading1   = regexp.MustCompile(`^#\s+(.*?)\s*#*\s*$`)
	reMDSetextLine = regexp.MustCompile(`^=+\s*$`)
	reMDByLine     = regexp.MustCompile(`(?i)^by[\s:]+(.+)$`)
	reMDDateLabel  = regexp.MustCompile(`(?i)^(published|date|posted|updated)(?:\s+on)?\s*[:\-–—]?\s*(.+)$`)
	reMDListItem   = regexp.MustCompile(`^(?:[-*+]|\d+[.)])\s+`)
	reMDImageIn    = regexp.MustCompile(`!\[[^\]]*\]\(\s*(<[^>]*>|[^)\s]+)(?:\s+[^)]*)?\)`)
	reMDImageWiki  = regexp.MustCompile(`!\[\[([^\]|#]+)(?:\|[^\]]*)?\]\]`)
	reMDLinkIn     = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	reMDLinkRef    = regexp.MustCompile(`^\[([^\]]+)\]:\s*\S+`)
	reMDHTMLTag    = regexp.MustCompile(`<[^>]*>`)
	reMDBlankLine  = regexp.MustCompile(`\n\s*\n`)
	reEmphasis     = strings.NewReplacer("**", "", "*", "", "__", "", "_", "", "~~", "", "~", "", "`", "")
)

// Extract reads a Markdown file and extracts metadata without modifying it.
func (m *MarkdownExtractor) Extract(path string) (Result, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Result{}, err
	}
	return m.ExtractString(string(data), path), nil
}

// ExtractString extracts metadata from Markdown content.
func (m *MarkdownExtractor) ExtractString(content, path string) Result {
	content = strings.TrimPrefix(content, "\ufeff")
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	front, body := splitFrontMatter(content)
	res := Result{}

	res.SourceURL = firstNonEmpty(
		front["sourceurl"], front["source_url"], front["canonical"],
	)
	res.Title = m.extractTitle(front, body, path)
	res.Author = m.extractAuthor(front, body)
	res.PublishedAt = m.extractPublishedAt(front, body, res.SourceURL)
	res.Preview = m.extractPreview(front, body)
	res.ThumbnailURI = m.extractThumbnail(front, body)
	return res
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// splitFrontMatter parses a leading YAML-style front matter block delimited by
// --- lines. Keys are lower-cased; values keep their original case.
func splitFrontMatter(content string) (map[string]string, string) {
	meta := make(map[string]string)
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return meta, content
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "---" || trimmed == "..." {
			end = i
			break
		}
	}
	if end < 0 {
		return meta, content
	}
	for _, line := range lines[1:end] {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon < 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:colon]))
		value := strings.TrimSpace(line[colon+1:])
		if len(value) >= 2 {
			if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
				value = value[1 : len(value)-1]
			}
		}
		if key != "" && value != "" {
			meta[key] = value
		}
	}
	body := strings.Join(lines[end+1:], "\n")
	return meta, body
}

func (m *MarkdownExtractor) extractTitle(front map[string]string, body, path string) string {
	if t := strings.TrimSpace(front["title"]); t != "" {
		return t
	}
	lines := strings.Split(body, "\n")
	inFence := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if loc := reMDHeading1.FindStringSubmatch(trimmed); loc != nil {
			if t := normalizeSpace(loc[1]); t != "" {
				return t
			}
		}
		if i+1 < len(lines) && reMDSetextLine.MatchString(strings.TrimSpace(lines[i+1])) && trimmed != "" {
			if !strings.HasPrefix(trimmed, "![") && !strings.HasPrefix(trimmed, "|") {
				return normalizeSpace(trimmed)
			}
		}
		break
	}
	return filenameTitle(path)
}

func stripEmphasis(s string) string {
	return reEmphasis.Replace(s)
}

func (m *MarkdownExtractor) headerLines() int { return 15 }

func (m *MarkdownExtractor) extractAuthor(front map[string]string, body string) string {
	if a := strings.TrimSpace(front["author"]); a != "" {
		return cleanAuthor(a)
	}
	count := 0
	inFence := false
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		count++
		if count > m.headerLines() {
			break
		}
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "![") || strings.HasPrefix(trimmed, "![[") {
			continue
		}
		flat := normalizeSpace(stripEmphasis(trimmed))
		if len([]rune(flat)) > 150 || strings.ContainsAny(flat, "?!") {
			continue
		}
		if loc := reMDByLine.FindStringSubmatch(flat); loc != nil {
			if a := cleanAuthor(loc[0]); a != "" {
				return a
			}
		}
	}
	return ""
}

func (m *MarkdownExtractor) extractPublishedAt(front map[string]string, body, sourceURL string) string {
	frontDate := firstNonEmpty(front["date"], front["published"], front["publishedat"], front["published_at"], front["pubdate"])
	if frontDate != "" {
		if normalized, err := NormalizePublishedAt(frontDate); err == nil {
			return normalized
		}
		if d := DateFromText(frontDate); d != "" {
			return d
		}
	}
	count := 0
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		count++
		if count > m.headerLines() {
			break
		}
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		flat := normalizeSpace(stripEmphasis(trimmed))
		loc := reMDDateLabel.FindStringSubmatch(flat)
		if loc == nil {
			continue
		}
		value := strings.TrimSpace(loc[2])
		if normalized, err := NormalizePublishedAt(value); err == nil {
			return normalized
		}
		if d := DateFromText(value); d != "" {
			return d
		}
	}
	if sourceURL != "" {
		if d := DateFromURL(sourceURL); d != "" {
			return d
		}
	}
	return ""
}

func isImageOnlyBlock(block string) bool {
	trimmed := strings.TrimSpace(block)
	if trimmed == "" {
		return false
	}
	stripped := reMDImageIn.ReplaceAllString(trimmed, "")
	stripped = reMDImageWiki.ReplaceAllString(stripped, "")
	return strings.TrimSpace(stripped) == ""
}

func stripMarkdownFormatting(block string) string {
	s := reMDImageIn.ReplaceAllString(block, "")
	s = reMDImageWiki.ReplaceAllString(s, "")
	s = reMDLinkIn.ReplaceAllString(s, "$1")
	s = reMDHTMLTag.ReplaceAllString(s, "")
	s = stripEmphasis(s)
	s = html.UnescapeString(s)
	return normalizeSpace(s)
}

func (m *MarkdownExtractor) extractPreview(front map[string]string, body string) string {
	if p := firstNonEmpty(front["preview"], front["description"], front["summary"], front["excerpt"]); p != "" {
		return truncatePreview(normalizeSpace(p), m.maxPreview())
	}
	blocks := reMDBlankLine.Split(body, -1)
	for _, block := range blocks {
		block = strings.TrimSpace(block)
		if block == "" {
			continue
		}
		firstLine := strings.TrimSpace(strings.SplitN(block, "\n", 2)[0])
		if strings.HasPrefix(firstLine, "#") ||
			strings.HasPrefix(firstLine, ">") ||
			strings.HasPrefix(firstLine, "![") ||
			strings.HasPrefix(firstLine, "|") ||
			strings.HasPrefix(firstLine, "---") ||
			strings.HasPrefix(firstLine, "===") ||
			strings.HasPrefix(firstLine, "***") ||
			reMDListItem.MatchString(firstLine) ||
			reMDLinkRef.MatchString(firstLine) ||
			isImageOnlyBlock(block) {
			continue
		}
		flatFirst := normalizeSpace(stripEmphasis(firstLine))
		if reMDByLine.MatchString(flatFirst) && len([]rune(flatFirst)) <= 150 {
			continue
		}
		if reMDDateLabel.MatchString(flatFirst) {
			continue
		}
		text := stripMarkdownFormatting(block)
		if len([]rune(text)) < 40 || len(strings.Fields(text)) < 6 {
			continue
		}
		return truncatePreview(text, m.maxPreview())
	}
	return ""
}

func firstImageIndex(s string) (string, int) {
	if loc := reMDImageIn.FindStringSubmatchIndex(s); loc != nil {
		raw := s[loc[2]:loc[3]]
		if strings.HasPrefix(raw, "<") && strings.HasSuffix(raw, ">") {
			raw = raw[1 : len(raw)-1]
		}
		return raw, loc[0]
	}
	return "", -1
}

func (m *MarkdownExtractor) extractThumbnail(front map[string]string, body string) string {
	if t := firstNonEmpty(front["thumbnail"], front["image"], front["featured_image"]); t != "" {
		return t
	}
	best := ""
	bestIndex := -1
	if loc := reMDImageIn.FindStringSubmatchIndex(body); loc != nil {
		raw := body[loc[2]:loc[3]]
		if strings.HasPrefix(raw, "<") && strings.HasSuffix(raw, ">") {
			raw = raw[1 : len(raw)-1]
		}
		best = strings.TrimSpace(raw)
		bestIndex = loc[0]
	}
	if loc := reMDImageWiki.FindStringSubmatchIndex(body); loc != nil {
		if bestIndex < 0 || loc[0] < bestIndex {
			best = strings.TrimSpace(body[loc[2]:loc[3]])
			bestIndex = loc[0]
		}
	}
	return best
}

// FileNameTitle is exported for callers needing the filename fallback title.
func FileNameTitle(path string) string {
	return filenameTitle(filepath.Base(path))
}

// FrontMatter returns the parsed front matter for a Markdown file.
func FrontMatter(content string) map[string]string {
	front, _ := splitFrontMatter(strings.ReplaceAll(content, "\r\n", "\n"))
	return front
}
