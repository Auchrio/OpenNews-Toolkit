package metadata

import (
	"strings"
	"testing"
)

func TestMarkdownExtractFixture(t *testing.T) {
	ex := &MarkdownExtractor{}
	res, err := ex.Extract(fixturePath(t, "article.md"))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Title != "Walking Backwards Into the Future" {
		t.Errorf("Title = %q", res.Title)
	}
	if res.Author != "Elena Vasquez" {
		t.Errorf("Author = %q", res.Author)
	}
	if res.PublishedAt != "2026-12-25T00:00:00Z" {
		t.Errorf("PublishedAt = %q", res.PublishedAt)
	}
	wantPreview := "The city council voted on Tuesday to make the plan permanent, extending a pilot program that has served thousands of residents over the past two years."
	if res.Preview != wantPreview {
		t.Errorf("Preview = %q\nwant      %q", res.Preview, wantPreview)
	}
	if res.ThumbnailURI != "./images/skyline.jpg" {
		t.Errorf("ThumbnailURI = %q", res.ThumbnailURI)
	}
}

func TestMarkdownExtractFrontMatter(t *testing.T) {
	input := `---
title: "Front Matter Title"
author: 'Sam Writer'
date: 2026-05-06
sourceUrl: https://publisher.example/articles/thing
thumbnail: ./images/front.jpg
---

# Body Heading That Should Not Win

By Ignored Author

A paragraph that is long enough to be a valid preview for the story extraction test.
`
	ex := &MarkdownExtractor{}
	res := ex.ExtractString(input, "x.md")
	if res.Title != "Front Matter Title" {
		t.Errorf("Title = %q", res.Title)
	}
	if res.Author != "Sam Writer" {
		t.Errorf("Author = %q", res.Author)
	}
	if res.PublishedAt != "2026-05-06T00:00:00Z" {
		t.Errorf("PublishedAt = %q", res.PublishedAt)
	}
	if res.SourceURL != "https://publisher.example/articles/thing" {
		t.Errorf("SourceURL = %q", res.SourceURL)
	}
	if res.ThumbnailURI != "./images/front.jpg" {
		t.Errorf("ThumbnailURI = %q", res.ThumbnailURI)
	}
}

func TestMarkdownExtractBylineEmphasisAndWikiImage(t *testing.T) {
	input := `# Title Here

**By** Dana O'Neil

![[images/wiki-first.png|120]]

Published on January 9, 2026

Some longer introductory paragraph that will be picked as preview text for this story.
`
	ex := &MarkdownExtractor{}
	res := ex.ExtractString(input, "x.md")
	if res.Author != "Dana O'Neil" {
		t.Errorf("Author = %q", res.Author)
	}
	if res.PublishedAt != "2026-01-09T00:00:00Z" {
		t.Errorf("PublishedAt = %q", res.PublishedAt)
	}
	if res.ThumbnailURI != "images/wiki-first.png" {
		t.Errorf("ThumbnailURI = %q", res.ThumbnailURI)
	}
}

func TestMarkdownExtractPreviewStripsFormattingAndSkipsShortBlocks(t *testing.T) {
	input := `# Title

> A blockquote that is long enough to pass the threshold but should be skipped.

- A list item that is long enough to pass the threshold but should be skipped.

![img](./images/a.jpg)

A **bold** paragraph with a [link](https://example.com/x) and more than enough words to qualify.
`
	ex := &MarkdownExtractor{}
	res := ex.ExtractString(input, "x.md")
	want := "A bold paragraph with a link and more than enough words to qualify."
	if res.Preview != want {
		t.Errorf("Preview = %q, want %q", res.Preview, want)
	}
}

func TestMarkdownExtractPublishedFromURL(t *testing.T) {
	input := "# Title\n\nA paragraph long enough to be considered preview text for the story.\n"
	ex := &MarkdownExtractor{}
	res := ex.ExtractString(input, "x.md")
	if res.PublishedAt != "" {
		t.Fatalf("expected no date without URL, got %q", res.PublishedAt)
	}
	input = "---\nsourceUrl: https://publisher.example/2026/03/15/story\n---\n\n# Title\n"
	res = ex.ExtractString(input, "x.md")
	if res.PublishedAt != "2026-03-15T00:00:00Z" {
		t.Errorf("PublishedAt from URL = %q", res.PublishedAt)
	}
}

func TestMarkdownExtractWithUTF8BOM(t *testing.T) {
	input := "\ufeff---\ntitle: BOM Title\nsourceUrl: https://publisher.example/bom\n---\n\n# Ignored Heading\n\nBy Bo M.\n\nA paragraph with enough words to be selected as preview content for this story.\n"
	ex := &MarkdownExtractor{}
	res := ex.ExtractString(input, "bom.md")
	if res.Title != "BOM Title" {
		t.Errorf("Title = %q", res.Title)
	}
	if res.SourceURL != "https://publisher.example/bom" {
		t.Errorf("SourceURL = %q", res.SourceURL)
	}
	if res.Author != "Bo M." {
		t.Errorf("Author = %q", res.Author)
	}
	if res.Preview == "" {
		t.Error("Preview should be extracted")
	}
	// BOM without front matter still parses the heading.
	res = ex.ExtractString("\ufeff# Heading With BOM\n\nA paragraph with enough words to be selected as preview content for this story.\n", "bom2.md")
	if res.Title != "Heading With BOM" {
		t.Errorf("Title without front matter = %q", res.Title)
	}
}

func TestMarkdownExtractFilenameTitleFallback(t *testing.T) {
	ex := &MarkdownExtractor{}
	res := ex.ExtractString("Just a paragraph with enough words to be a preview for this file.\n", "dir/My Long Read.md")
	if res.Title != "My Long Read" {
		t.Errorf("Title = %q", res.Title)
	}
}

func TestMarkdownExtractPreviewTruncation(t *testing.T) {
	ex := &MarkdownExtractor{Options: Options{MaxPreview: 40}}
	res := ex.ExtractString("# T\n\n"+strings.Repeat("word ", 60)+"\n", "x.md")
	if !strings.HasSuffix(res.Preview, "...") || len([]rune(res.Preview)) > 40 {
		t.Errorf("Preview = %q (len %d)", res.Preview, len([]rune(res.Preview)))
	}
}
