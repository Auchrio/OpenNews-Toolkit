package metadata

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const tinyPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="

func fixturePath(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join("..", "..", "testdata", name)
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("fixture missing: %v", err)
	}
	return p
}

func TestHTMLExtractFixture(t *testing.T) {
	ex := &HTMLExtractor{}
	res, err := ex.Extract(fixturePath(t, "single-file-story.html"))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Title != "U.S. Chip Crackdown Reshapes Global Supply Chains" {
		t.Errorf("Title = %q", res.Title)
	}
	if res.Author != "Mara Chen" {
		t.Errorf("Author = %q", res.Author)
	}
	if res.PublishedAt != "2026-12-25T09:00:00Z" {
		t.Errorf("PublishedAt = %q", res.PublishedAt)
	}
	wantPreview := "Factories across three continents are renegotiating contracts as new export rules take effect, upending a supply network built over two decades."
	if res.Preview != wantPreview {
		t.Errorf("Preview = %q\nwant      %q", res.Preview, wantPreview)
	}
	if res.SourceURL != "https://publisher.example/2026/12/25/chip-crackdown.html" {
		t.Errorf("SourceURL = %q", res.SourceURL)
	}
	wantThumb := "data:image/png;base64," + tinyPNGBase64
	if res.ThumbnailURI != wantThumb {
		t.Errorf("ThumbnailURI = %q, want %q", res.ThumbnailURI, wantThumb)
	}
}

func TestHTMLExtractTitleFallbacks(t *testing.T) {
	ex := &HTMLExtractor{}
	res, err := ex.ExtractBytes([]byte(`<html><head><title>  Plain   Title  </title></head><body><p>hi</p></body></html>`), "fallback.html")
	if err != nil {
		t.Fatal(err)
	}
	if res.Title != "Plain Title" {
		t.Errorf("title fallback = %q", res.Title)
	}
	res, err = ex.ExtractBytes([]byte(`<html><body><p>no title</p></body></html>`), "dir/My Story Name.html")
	if err != nil {
		t.Fatal(err)
	}
	if res.Title != "My Story Name" {
		t.Errorf("filename fallback = %q", res.Title)
	}
}

func TestHTMLExtractBylineVariants(t *testing.T) {
	cases := []struct {
		name string
		html string
		want string
	}{
		{
			"class byline",
			`<html><body><div class="story-byline">By John Doe</div></body></html>`,
			"John Doe",
		},
		{
			"id byline",
			`<html><body><span id="author-byline">By: Jane Smith</span></body></html>`,
			"Jane Smith",
		},
		{
			"data-testid byline",
			`<html><body><div data-testid="byline-v2">By Alex Lee</div></body></html>`,
			"Alex Lee",
		},
		{
			"skip enhanced-byline",
			`<html><body><div id="enhanced-byline">Reporting from London</div><div class="byline">By Real Author</div></body></html>`,
			"Real Author",
		},
		{
			"skip byline-location child",
			`<html><body><div class="byline">By Real Author<span class="byline-location">New York</span></div></body></html>`,
			"Real Author",
		},
		{
			"meta author fallback",
			`<html><head><meta name="author" content="Meta Author"></head><body></body></html>`,
			"Meta Author",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ex := &HTMLExtractor{}
			res, err := ex.ExtractBytes([]byte(tc.html), "x.html")
			if err != nil {
				t.Fatal(err)
			}
			if res.Author != tc.want {
				t.Errorf("Author = %q, want %q", res.Author, tc.want)
			}
		})
	}
}

func TestHTMLExtractPublishedAtOrder(t *testing.T) {
	cases := []struct {
		name string
		html string
		want string
	}{
		{
			"time element",
			`<html><body><header><time datetime="2026-03-04T05:06:07Z">March 4</time></header></body></html>`,
			"2026-03-04T05:06:07Z",
		},
		{
			"time text only",
			`<html><body><article><time>March 4, 2026</time></article></body></html>`,
			"2026-03-04T00:00:00Z",
		},
		{
			"meta article published_time",
			`<html><head><meta property="article:published_time" content="2026-03-04T05:06:07Z"></head><body></body></html>`,
			"2026-03-04T05:06:07Z",
		},
		{
			"meta itemprops",
			`<html><head><meta itemprop="datePublished" content="2026-03-04"></head><body></body></html>`,
			"2026-03-04T00:00:00Z",
		},
		{
			"header text date",
			`<html><body><header><h1>Story</h1><div class="article-date">Dec. 25, 2026</div></header></body></html>`,
			"2026-12-25T00:00:00Z",
		},
		{
			"canonical url date",
			`<html><head><link rel="canonical" href="https://publisher.example/2026/07/09/story.html"></head><body></body></html>`,
			"2026-07-09T00:00:00Z",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ex := &HTMLExtractor{}
			res, err := ex.ExtractBytes([]byte(tc.html), "x.html")
			if err != nil {
				t.Fatal(err)
			}
			if res.PublishedAt != tc.want {
				t.Errorf("PublishedAt = %q, want %q", res.PublishedAt, tc.want)
			}
		})
	}
}

func TestHTMLExtractPreviewExclusions(t *testing.T) {
	html := `<html><body>
<header><p>A header paragraph that is definitely long enough to qualify as a preview.</p></header>
<figure><figcaption>A figcaption paragraph that is definitely long enough to qualify as a preview.</figcaption></figure>
<aside><p>An aside paragraph that is definitely long enough to qualify as a preview.</p></aside>
<footer><p>A footer paragraph that is definitely long enough to qualify as a preview.</p></footer>
<div class="related-stories"><p>A related stories paragraph that is definitely long enough to qualify as a preview.</p></div>
<main role="main"><p>This is the genuine article lead paragraph with plenty of words in it.</p></main>
</body></html>`
	ex := &HTMLExtractor{}
	res, err := ex.ExtractBytes([]byte(html), "x.html")
	if err != nil {
		t.Fatal(err)
	}
	want := "This is the genuine article lead paragraph with plenty of words in it."
	if res.Preview != want {
		t.Errorf("Preview = %q, want %q", res.Preview, want)
	}
}

func TestHTMLExtractPreviewTruncation(t *testing.T) {
	long := strings.Repeat("word ", 100)
	html := `<html><body><p>` + long + `</p></body></html>`
	ex := &HTMLExtractor{Options: Options{MaxPreview: 50}}
	res, err := ex.ExtractBytes([]byte(html), "x.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(res.Preview, "...") {
		t.Errorf("Preview should end with ellipsis: %q", res.Preview)
	}
	if len([]rune(res.Preview)) > 50 {
		t.Errorf("Preview length = %d, want <= 50", len([]rune(res.Preview)))
	}
}

func TestHTMLExtractThumbnailDataURIInSrcset(t *testing.T) {
	dataURI := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))
	html := `<html><body><img srcset="` + dataURI + ` 1x" src="https://cdn.example/a.jpg"></body></html>`
	ex := &HTMLExtractor{}
	res, err := ex.ExtractBytes([]byte(html), "x.html")
	if err != nil {
		t.Fatal(err)
	}
	if res.ThumbnailURI != dataURI {
		t.Errorf("ThumbnailURI = %q, want data URI", res.ThumbnailURI)
	}
}

func TestHTMLExtractRemoteThumbnailFetch(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	}))
	defer srv.Close()

	html := `<html><body><img src="` + srv.URL + `/lead.png"></body></html>`

	// Without the flag, remote images are not recorded.
	ex := &HTMLExtractor{}
	res, err := ex.ExtractBytes([]byte(html), "x.html")
	if err != nil {
		t.Fatal(err)
	}
	if res.ThumbnailURI != "" {
		t.Errorf("remote thumbnail should be ignored without flag, got %q", res.ThumbnailURI)
	}

	ex = &HTMLExtractor{Options: Options{FetchRemoteThumbnails: true, HTTPClient: srv.Client()}}
	res, err = ex.ExtractBytes([]byte(html), "x.html")
	if err != nil {
		t.Fatal(err)
	}
	want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	if res.ThumbnailURI != want {
		t.Errorf("ThumbnailURI = %q, want %q", res.ThumbnailURI, want)
	}
}

func TestDecodeDataURI(t *testing.T) {
	mt, data, ok := DecodeDataURI("data:image/png;base64," + tinyPNGBase64)
	if !ok || mt != "image/png" || len(data) == 0 {
		t.Fatalf("base64 data URI failed: %q %d %v", mt, len(data), ok)
	}
	mt, data, ok = DecodeDataURI("data:image/svg+xml,%3Csvg%3E%3C/svg%3E")
	if !ok || mt != "image/svg+xml" || string(data) != "<svg></svg>" {
		t.Fatalf("percent-encoded data URI failed: %q %q %v", mt, data, ok)
	}
	if _, _, ok := DecodeDataURI("not a data uri"); ok {
		t.Fatal("invalid data URI should fail")
	}
	if _, _, ok := DecodeDataURI("data:image/png;base64,!!!"); ok {
		t.Fatal("invalid base64 should fail")
	}
}

func TestExtractFileUnsupported(t *testing.T) {
	if _, err := ExtractFile("story.pdf", Options{}); err == nil {
		t.Fatal("expected error for unsupported extension")
	}
}
