# OpenNews Source Toolkit (Go)

A helper CLI for creating, maintaining, encrypting, and hosting an OpenNews source.
It complements the scraper in this repo and works with both Markdown and single-file HTML stories.

## Goals

- Manage an encrypted or plaintext OpenNews source while authoring files in plaintext.
- Add/remove individual stories or import whole folders of `.md` / `.html` files.
- Autofill missing manifest metadata from the files themselves.
- Host sources locally or on a server in three modes:
  - plaintext
  - pre-encrypted store
  - proxy-encrypted (plaintext on disk, encrypted on the wire)
- Keep compatibility with the OpenNews reader's `opennews-aes-gcm-v1` envelope.

## Non-goals

- Replacing the OpenNews web reader.
- Providing DRM or access control. Anyone with the source passphrase can read the content.
- Hiding that a source or story exists when the manifest is unencrypted.

---

## OpenNews format requirements

The toolkit must produce data the existing reader already accepts (see `how-to-create-a-source.md` in the OpenNews repo):

### Manifest

Standard form:

```json
{
  "source": {
    "title": "Example News",
    "description": "Optional description",
    "author": "Example News staff",
    "logo": "./logo.png",
    "key": "optional-but-public-key",
    "recommendedSources": ["https://example.org/other/manifest.json"]
  },
  "stories": [
    {
      "id": "stable-id",
      "title": "Story title",
      "author": "Reporter",
      "link": "./stories/stable-id.html",
      "thumbnail": "./images/stable-id.jpg",
      "preview": "Short summary",
      "publishedAt": "2026-12-25T09:00:00Z",
      "encrypted": true,
      "key": "optional-public-story-key",
      "sourceUrl": "https://publisher.example/article"
    }
  ],
  "archives": ["./archive/2025.json", {"url": "./archive/2024.json"}]
}
```

Notes:

- Story fields `date` and `published` are accepted aliases for `publishedAt`.
- Story `format` or `type` set to `"html"` (or `"text/html"`) marks an HTML story even without an `.html` link extension.
- Legacy map manifests (`{ "id": { "title": "...", "link": "..." } }`) are supported by the reader. The toolkit should normalize to the standard form but may read both.
- Relative `link`, `thumbnail`, and image URLs resolve relative to the manifest URL.
- A story is treated as encrypted when `encrypted: true` or its `link` ends in `.encrypted`.
- A thumbnail is treated as encrypted when its URL ends in `.encrypted`.
- Markdown body images are treated as encrypted when their URL ends in `.encrypted`; encrypted image envelopes must include `mediaType`.
- `archives` lists archive files that hold older stories. Entries may be strings or objects with `url`/`link`. Each archive file is either a JSON array of story objects or an object with a `stories` array; relative story links inside an archive resolve against the archive file URL (for example `../stories/old.md` from `archive/2025.json`). Archive files may be encrypted envelopes at the same URL.
- `source.recommendedSources` entries that point at local sub-source manifests (for example `./nyt/manifest.json` or `./nyt/`) identify a hub collection root. The hub manifest is a normal source for the reader; each subdirectory is a separate source mounted at `/<name>/manifest.json` when hosted.

### Encrypted envelope

Encryption is defined by the reader's Web Crypto helpers:

```json
{
  "format": "opennews-aes-gcm-v1",
  "algorithm": "AES-GCM",
  "kdf": "PBKDF2",
  "iterations": 250000,
  "salt": "base64-16-bytes",
  "iv": "base64-12-bytes",
  "ciphertext": "base64-ciphertext-with-gcm-tag",
  "mediaType": "image/jpeg"
}
```

Rules:

- AES-256-GCM.
- PBKDF2-HMAC-SHA-256, exactly `250000` iterations, 32-byte derived key.
- Random 16-byte salt and 12-byte IV for each encrypted item. Never reuse a salt/IV pair.
- `mediaType` is required for encrypted binary images; omitted for text.
- Text encryption covers UTF-8 bytes of the manifest JSON, story text, or Markdown.
- Encryption of the whole manifest means publishing an envelope at `manifest.json`.

### Reader constraints that affect hosting

- The reader validates `format`, `algorithm`, `kdf`, and `iterations` strictly.
- For unencrypted stories, previews may be fetched with a `Range: bytes=0-20479` request. Hosting must support `Range`/`Accept-Ranges` for plaintext Markdown/manifest files.
- For encrypted stories the reader fetches the full file without `Range`.
- Encrypted responses must be `application/json`.
- CORS is required if OpenNews is hosted on a different origin.

---

## Proposed CLI

Module: `github.com/Auchrio/opennews-toolkit` (or user's own repo). Binary: `onkit`.

```text
onkit init        [dir]        --title "..."
onkit add         <file>       --source-url URL
onkit add-dir     <dir>        --recursive
onkit remove      <id|url>     --delete-assets
onkit autofill    <dir>        --overwrite --dry-run
onkit list        [dir]
onkit validate    [dir]        --deep
onkit encrypt     <src>        --out <publish-dir>
onkit decrypt     <publish>    --out <src-dir>
onkit serve       <dir>        --mode plain|encrypted|proxy
```

### Common flags

```text
--manifest PATH        Manifest path inside the source (default: <dir>/manifest.json)
--key-env NAME         Read passphrase from environment variable
--key-file PATH        Read passphrase from a file (0600 recommended)
--key-stdin            Read passphrase from stdin
--dry-run              Print planned changes without writing
--json                 Machine-readable output
--verbose              Detailed progress
```

Never default to `--key` on the command line because process arguments are visible to other local users. Accept it only as a convenience, with a warning.

### `init`

Creates a source directory with an empty manifest:

```sh
onkit init ./source --title "The Daily Example" --author "Example Staff"
```

Creates:

```text
source/
  manifest.json
  stories/
  images/
```

### `add`

Adds one story file to the manifest and copies it into the source layout.

```sh
onkit add ./incoming/article.html \
  --source-url https://publisher.example/2026/12/25/article.html \
  --title "Optional override" \
  --author "Optional override" \
  --published-at 2026-12-25
```

Behavior:

- Detect format from extension (`.html`, `.htm`, `.md`, `.markdown`).
- Determine story ID:
  1. Use explicit `--id` if given.
  2. Derive a deterministic ID from the canonical `sourceUrl` (first 32 hex chars of SHA-256) if given.
  3. Otherwise derive from the normalized relative path or title+date.
  4. Check ID collisions; append a short suffix or return an error based on `--on-duplicate`.
- Copy the story to `stories/<id>.<ext>`.
- For HTML, extract the first embedded data-URI image to `images/<id>.<ext>` and set `thumbnail` if not supplied.
- Fill missing metadata unless `--no-autofill`.
- Update the manifest atomically after the file copy succeeds.

### `add-dir`

Batch-imports a folder of Markdown and/or HTML stories.

```sh
onkit add-dir ./downloads/today \
  --recursive \
  --autofill \
  --on-duplicate skip \
  --encrypt
```

Behavior:

1. Walk `--recursive` if requested; ignore dotfiles, `manifest.json`, `images/`, `stories/`, and files misnamed with temp extensions.
2. Classify each file by extension and content:
   - `.html` / `.htm`: single-file HTML or full-page HTML
   - `.md` / `.markdown`: Markdown
3. Run autofill for each candidate.
4. Compute ID and check duplicates:
   - by ID
   - by canonical `sourceUrl`
   - by normalized title + published date
5. Copy files/assets into the source directory and append manifest entries. Save the manifest after each accepted item so an interruption leaves a consistent source.
6. Apply `--on-duplicate`:
   - `skip` (default): leave existing entry untouched
   - `replace`: overwrite existing story file and metadata, keep ID
   - `error`: abort before writing anything (`--dry-run` can preview conflicts)
7. If `--encrypt` is set, encrypt the newly added/changed items and rewrite their references (see Encrypt workflow).

Additional flags:

```text
--on-duplicate skip|replace|error
--encrypt
--autofill / --no-autofill
--source-url-file FILE      Optional .tar/.txt mapping of file name -> source URL
--max-preview 280
```

### `remove`

```sh
onkit remove <id-or-source-url>
onkit remove <id-or-source-url> --delete-assets
```

Behavior:

- Match by `id`, exact `sourceUrl`, or canonicalized URL.
- Remove the manifest entry.
- Rewrite the manifest atomically.
- With `--delete-assets`, delete the story file and thumbnail if they are no longer referenced by any other entry.
- Refuse to delete unrelated shared files unless `--force` is given.
- Without `--delete-assets`, leave files in place (safe for rollback and audit).

### `autofill`

Standalone command that scans a source folder (or a manifest plus referenced files) and fills missing metadata.

```sh
onkit autofill ./source --recursive --missing-only
onkit autofill ./source --overwrite --dry-run
```

Behavior:

- Never overwrite existing values unless `--overwrite`.
- Process Markdown and HTML files listed in the manifest; optionally discover loose story files in a folder.
- Extract metadata using heuristics (below).
- Export embedded data-URI thumbnails to `images/` and point the manifest at them.
- Parse a sidecar `<file>.meta.json` if present for explicit overrides.
- Report a table of fields filled per story and any still-missing required fields.
- Preserve unknown fields in existing manifest entries.

### `list` and `validate`

`list` prints a compact table:

```text
ID       FORMAT  ENCRYPTED  PUBLISHED   TITLE
9f2a...  html    yes        2026-12-25  U.S. Chip Crackdown ...
```

`validate` checks:

- Manifest is valid JSON and matches a supported shape.
- Every story has `title` and `link`.
- IDs are unique.
- Duplicate `sourceUrl` or duplicate title+date values are reported.
- Referenced stories and thumbnails exist on disk.
- Referenced archive files exist, parse as arrays or `{ "stories": [...] }`, and their stories are checked with links resolved relative to the archive file.
- Encrypted flags and `.encrypted` extensions match.
- Unknown fields are preserved.
- With `--deep`, decrypt and validate every envelope (format, 250000 iterations, 16-byte salt, 12-byte IV, GCM authentication), verify `mediaType` on image envelopes, and verify image references in Markdown are encrypted when the story is encrypted.
- On a collection root, validate the hub manifest and every sub-source.
- Fail (non-zero exit) on errors, warn on missing optional metadata.

---

## Metadata autofill design

Package: `internal/metadata`.

### Interface

```go
type Result struct {
    Title        string
    Author       string
    Preview      string
    PublishedAt  string
    ThumbnailURI string   // data: URI if extracted from HTML
    SourceURL    string
}

type Extractor interface {
    Extract(path string) (Result, error)
}
```

Return partial results. The caller merges with existing manifest values and command-line overrides.

### HTML extraction

Inputs can be single-file HTML from the scraper or full publisher pages.

- Parse with `golang.org/x/net/html`; never execute scripts.
- `Title`: first `<h1>` text; fall back to `<title>`, then filename.
- `Author`: element whose class/id/data-testid contains `byline`; strip leading `By `; skip location sub-blocks (`#enhanced-byline`, `byline-location`).
- `PublishedAt`:
  1. first `<time datetime="...">` in or near the header
  2. known `<meta>` tags such as `article:published_time`
  3. date pattern in visible header text (e.g. `Dec. 25, 2026`)
  4. date in `sourceUrl` path (`/YYYY/MM/DD/`)
- `Preview`: first `<p>` outside `header`, `figure`, `figcaption`, `aside`, `footer` with at least 40 characters and 6 words; truncate to `--max-preview` with `...`; normalize whitespace.
- `Thumbnail`: first `<img>` with a `data:image/...` `src` or `srcset`; decode base64, map MIME to extension (`jpg`, `png`, `webp`, `avif`, `gif`, `svg`), write `images/<id>.<ext>`.
  - If the page uses remote `<img src>`, do not download by default; record URL only with `--fetch-remote-thumbnails`.
- Skip navigation/related-content regions when looking for paragraphs; prefer elements with article body markers (`name="articleBody"`, `data-unwall-nyt="1"`, `article`, `[role=main]`).

### Markdown extraction

- `Title`: first `# ` line; fall back to filename.
- `Author`: `By ...` line near the top, or front matter `author:` if present.
- `PublishedAt`: front matter `date:`, `Published:` line, or date in `sourceUrl`.
- `Preview`: first paragraph of at least 40 characters and 6 words, excluding headings, images, byline/date lines, and short captions; strip Markdown links/formatting; truncate.
- `Thumbnail`: first image (`![alt](url)` or `![[url]]`); if data URI, decode to `images/`; otherwise keep relative/absolute URL.
- Do not rewrite the Markdown file when only extracting metadata.

### Merge and write rules

1. CLI overrides > sidecar metadata > existing manifest values (unless `--overwrite`) > extracted values > defaults.
2. Normalize `publishedAt` to ISO 8601 (`2006-01-02T15:04:05Z07:00`); accept date-only.
3. Canonicalize relative paths to `./...`.
4. Preserve unknown manifest fields by decoding into `map[string]json.RawMessage` or a struct plus raw extension map.
5. Write manifest atomically: temp file in same directory, `Sync()`, `Close()`, `os.Rename()`.
6. Serialize manifest mutations with a lock file (e.g. `flock` on `.opennews.lock`) for concurrent CLI/server access.

### Duplicate detection

```go
func CanonicalStoryURL(raw string) string
// - lower-case host
// - remove `www.`
// - remove leading `https://unwall.app/`
// - strip query and fragment
// - strip trailing slash
```

Track:

- `ids`: map[string]struct{}
- `urls`: map[string]string (canonical URL -> id)
- `titleDate`: map[string]string (normalized title + published date -> id)

Deterministic IDs make reruns idempotent; fingerprint IDs with SHA-256 over the canonical URL or relative path and use the first 32 lowercase hex characters.

---

## Crypto implementation

Package: `internal/envelope`.

### Envelope type

```go
const (
    EnvelopeFormat     = "opennews-aes-gcm-v1"
    EnvelopeAlgorithm  = "AES-GCM"
    EnvelopeKDF        = "PBKDF2"
    EnvelopeIterations = 250000
    SaltSize           = 16
    IVSize             = 12
    KeySize            = 32
)

type Envelope struct {
    Format     string `json:"format"`
    Algorithm  string `json:"algorithm"`
    KDF        string `json:"kdf"`
    Iterations int    `json:"iterations"`
    Salt       string `json:"salt"`
    IV         string `json:"iv"`
    Ciphertext string `json:"ciphertext"`
    MediaType  string `json:"mediaType,omitempty"`
}
```

### Derive and encrypt

```go
func deriveKey(passphrase string, salt []byte) ([]byte, error) {
    if len(salt) != SaltSize {
        return nil, errors.New("invalid salt length")
    }
    return pbkdf2.Key([]byte(passphrase), salt, EnvelopeIterations, KeySize, sha256.New), nil
}

func Encrypt(passphrase string, plaintext []byte, mediaType string) (*Envelope, error) {
    salt := make([]byte, SaltSize)
    iv := make([]byte, IVSize)
    if _, err := rand.Read(salt); err != nil { return nil, err }
    if _, err := rand.Read(iv); err != nil { return nil, err }

    key, err := deriveKey(passphrase, salt)
    if err != nil { return nil, err }
    block, err := aes.NewCipher(key)
    if err != nil { return nil, err }
    gcm, err := cipher.NewGCM(block)
    if err != nil { return nil, err }

    ciphertext := gcm.Seal(nil, iv, plaintext, nil)
    return &Envelope{
        Format: EnvelopeFormat, Algorithm: EnvelopeAlgorithm,
        KDF: EnvelopeKDF, Iterations: EnvelopeIterations,
        Salt: base64.StdEncoding.EncodeToString(salt),
        IV:   base64.StdEncoding.EncodeToString(iv),
        Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
        MediaType: mediaType,
    }, nil
}
```

### Decrypt

- Validate all fixed fields strictly; reject any mismatch.
- Decode base64 with `StdEncoding`.
- Require salt 16 bytes and IV 12 bytes.
- Derive key, `gcm.Open(nil, iv, ciphertext, nil)`.
- Return distinct errors for malformed envelope vs wrong key (authentication failure).

### Key handling

- Cache derived keys only when the same salt is reused for a batch operation (e.g. decrypting a whole source with one passphrase could still use per-item salts so no cache benefit; fine).
- Zero key bytes best-effort after use (Go cannot guarantee memory wiping, but avoid retaining them).
- Accept passphrase only via env/file/stdin in production scripts; warn for flags.
- Do not write passphrases to manifests or logs.
- Support empty passphrase? Reject empty passphrases when encrypting; a decrypt attempt with empty key should produce a clear error.

---

## Encrypt / decrypt workflow

### On-disk encrypted store

Best for publishing: plaintext authoring directory plus generated publish directory.

```sh
onkit encrypt ./source --out ./publish --key-env OPENNEWS_SOURCE_KEY --encrypt-manifest
```

Steps:

1. Load and validate `source/manifest.json`.
2. For every story:
   - Read the story file.
   - Rewrite relative image references in Markdown/HTML so they end in `.encrypted`
     (e.g. `./images/photo.jpg` -> `./images/photo.jpg.encrypted`). Skip `data:`, `http:`, `https:` URLs unless `--encrypt-remote` is set.
   - Encrypt the rewritten text as an envelope; write `<story>.encrypted`.
   - For each referenced local image (or all files in `images/` when `--all-assets`): encrypt bytes as an envelope with `mediaType` from MIME/extension; write `<image>.encrypted`.
   - Update the manifest entry: `link` -> `.encrypted`, `thumbnail` -> `.encrypted`, `encrypted: true`.
3. Optionally rewrite `source.logo` / `source.avatar` to `.encrypted`.
4. If `--encrypt-manifest` is set, marshal the transformed manifest and encrypt it; write `publish/manifest.json` as an envelope.
   Otherwise write the transformed manifest as plain JSON (titles remain visible, content is encrypted).
5. Do not copy plaintext story/image files to `publish` by default. `--keep-plaintext` is an explicit override.
6. `--dry-run` lists planned outputs without writing.
7. Refuse to write into a non-empty `--out` unless `--force`; stage in a temp directory then rename for atomic publish if possible.

`onkit decrypt ./publish --out ./restored --key-env OPENNEWS_SOURCE_KEY` reverses this for editing, stripping `.encrypted` suffixes and restoring plaintext references.

### Proxy-encryption mode

The server keeps files plaintext on disk and encrypts each response before sending it.
This is convenient when a service (for example the scraper container) writes a plaintext source directory and you do not want a separate encrypt step.

```sh
onkit serve ./output.final \
  --mode proxy \
  --addr :8080 \
  --key-env OPENNEWS_SOURCE_KEY \
  --encrypt-manifest
```

Behavior:

- Requests for `manifest.json`:
  - with `--encrypt-manifest`: parse the manifest, rewrite all relative story/thumbnail/logo URLs to `.encrypted`, encrypt the manifest JSON, return envelope JSON;
  - without it: return the manifest JSON with rewritten `.encrypted` URLs (and optionally `encrypted: true` flags).
- Requests for `/stories/x.html.encrypted`:
  - map path by stripping the trailing `.encrypted`
  - read plaintext file
  - for Markdown, rewrite relative image refs to `.encrypted`; for HTML single-file content, images are usually data URIs, but rewrite relative `<img src>`/`srcset` if present
  - encrypt as text envelope and return `application/json`
- Requests for `/images/x.jpg.encrypted`:
  - read bytes, detect MIME from extension or `http.DetectContentType`, encrypt with `mediaType`, return envelope JSON
- Requests without `.encrypted` (except `manifest.json` when not encrypting the manifest) return `404` in proxy mode to avoid leaking plaintext. Optionally provide `--allow-plaintext` for debugging.
- Always return `Cache-Control: no-cache` or a content hash ETag that includes the key fingerprint and encryption options; never cache plaintext responses.
- The reader needs the same passphrase to decrypt. Do not put the passphrase into a plaintext manifest (`source.key` is public). Distribute it out of band. With `--encrypt-manifest`, the reader prompts for the source passphrase.
- Transport security is still required (HTTPS or a trusted network) for metadata privacy; TLS can be terminated by a reverse proxy.

---

## HTTP hosting server

Package: `internal/server`.

### Modes

```go
type Mode string
const (
    ModePlain     Mode = "plain"      // serve files as-is
    ModeEncrypted Mode = "encrypted"  // serve pre-encrypted store
    ModeProxy     Mode = "proxy"      // encrypt plaintext files on the fly
)
```

### Handler behavior

Use `http.ServeMux` or a custom `http.Handler` with:

- Path safety: `path.Clean`, reject `..`, resolve under `fs.Sub`/`os.DirFS(root)`. Never join untrusted path strings directly with `filepath.Join`.
- CORS headers on every response:
  - `Access-Control-Allow-Origin: *` (or configured origin)
  - `Access-Control-Allow-Methods: GET, HEAD, OPTIONS`
  - `Access-Control-Allow-Headers: Range`
  - `Access-Control-Expose-Headers: Content-Length, Content-Range, Accept-Ranges`
  - `OPTIONS` -> `204`
- `plain` mode: `http.FileServer`/`http.ServeContent` so `Range`, `If-Modified-Since`, and `Content-Type` work. Set `Accept-Ranges: bytes`.
- `encrypted` mode: serve `.json` envelopes with `Content-Type: application/json; charset=utf-8`. Full responses only; no range support. Missing files -> 404.
- `proxy` mode:
  - full responses only for envelopes
  - virtual `.encrypted` paths resolved by stripping the suffix
  - manifest rewriting as described above
  - reject plaintext paths by default
  - set `X-Content-Type-Options: nosniff`
  - clear error bodies (never include key material)
- Request timeouts: `ReadHeaderTimeout`, `ReadTimeout`, `WriteTimeout`, `IdleTimeout`.
- Optional access log without query strings.
- Graceful shutdown on SIGINT/SIGTERM.
- Optional TLS via `--tls-cert`/`--tls-key`.
- Optional `--max-body`/`--max-file-size` to bound memory for large single-file HTML (these can reach 8–10 MB).

### Proxy performance

PBKDF2 with 250,000 iterations runs per encrypted item. Encrypting a story plus its images can be CPU-heavy.

Mitigations:

- Bounded worker semaphore (e.g. `GOMAXPROCS`) around encryption.
- In-memory LRU cache keyed by `(relative path, size, modtime, content hash, key fingerprint, options)`, storing the completed envelope. Invalidate on file change; cap entries and bytes.
- `--no-cache` for strictly fresh salt/IV per response (same security profile, more CPU).
- Prefer `ModeEncrypted` for high-traffic public hosting; use `ModeProxy` for convenience or private distribution where plaintext at rest is acceptable.

### Validation on startup

- Verify root exists and `manifest.json` is readable.
- In encrypted mode, verify manifest parses and referenced files exist; do not require the key unless `--verify-key` is set.
- In proxy mode, require a passphrase (env/file/stdin). Refuse to start without one.
- Log the selected mode, address, and whether the manifest is encrypted, never the key.

---

## Repository layout

```text
opennews-toolkit/
  go.mod
  cmd/
    onkit/
      main.go
  internal/
    envelope/
      envelope.go
      envelope_test.go
    manifest/
      manifest.go
      rewrite.go
      manifest_test.go
    metadata/
      html.go
      markdown.go
      fill.go
      html_test.go
      markdown_test.go
    source/
      source.go        // add, add-dir, remove, list, validate, locking
      id.go
      paths.go
    server/
      server.go
      proxy.go
      server_test.go
  testdata/
    single-file-story.html
    article.md
    manifest.json
```

Recommended Go dependencies:

- `golang.org/x/crypto/pbkdf2` (PBKDF2)
- `golang.org/x/net/html` (HTML parsing)
- `github.com/gofrs/flock` (cross-platform manifest lock) or a small `syscall.Flock` build-tagged helper
- Standard library: `crypto/aes`, `crypto/cipher`, `crypto/rand`, `crypto/sha256`, `encoding/base64`, `encoding/json`, `net/http`, `os`, `path/filepath`, `time`
- CLI: standard `flag` or `github.com/spf13/cobra`; keep dependencies small.

---

## Suggested implementation phases

### Phase 1 — Crypto and manifest core

- Envelope encrypt/decrypt with strict validation.
- Manifest load/normalize/save with atomic writes and locking.
- Deterministic story IDs, canonical URL, duplicate indexes.
- `init`, `list`, `add`, `remove`, `validate`.

### Phase 2 — Batch import and autofill

- `add-dir` with recursive walk, duplicate modes, per-item manifest saves.
- HTML and Markdown metadata extractors.
- Thumbnail extraction from data URIs into `images/`.
- `autofill` with `--missing-only`, `--overwrite`, `--dry-run`.

### Phase 3 — Encrypt at rest

- `encrypt` / `decrypt` with separate publish directory.
- Relative URL rewriting for `.encrypted` references.
- Whole-manifest encryption option.
- Deep validation.

### Phase 4 — Hosting

- `serve --mode plain` with CORS, Range, timeouts.
- `serve --mode encrypted`.
- `serve --mode proxy` with manifest and Markdown rewriting, virtual `.encrypted` paths, MIME detection, caching.
- TLS and graceful shutdown.

### Phase 5 — Polish

- `--json` output, structured logs, exit codes.
- Dockerfile for the server container.
- Cross-language crypto test vectors.

---

## Testing

### Crypto tests

- Fixed salt/IV vector: encrypt known plaintext and compare against the browser/Node Web Crypto implementation from `how-to-create-a-source.md`.
- Round-trip text and binary (`mediaType` preserved).
- Wrong passphrase fails authentication.
- Reject malformed envelopes: wrong format/algorithm/kdf, iterations != 250000, salt != 16, IV != 12, invalid base64.

### Metadata tests

- Fixture single-file HTML: extracts title, byline, date, preview, data-URI thumbnail.
- Fixture Markdown: extracts title, `By` line, first image, preview.
- Already populated manifest fields preserved unless `--overwrite`.
- `--dry-run` performs no writes.

### Source tests

- `add` idempotency via canonical `sourceUrl`.
- `add-dir` duplicate modes: skip/replace/error.
- `remove --delete-assets` does not remove shared assets.
- Manifest remains valid JSON after simulated interruption (atomic rename).
- Lock contention returns a clear error.

### Server tests (`httptest`)

- Plain mode: Range request returns `206` and correct bytes; CORS headers present.
- Encrypted mode: cached file served as JSON; missing file 404.
- Proxy mode:
  - plaintext path returns 404
  - `.encrypted` path maps to plaintext file and returns a valid envelope
  - decrypted envelope matches original file
  - encrypted story/image references rewritten correctly
  - manifest response has `.encrypted` links/thumbnails (and is itself an envelope when `--encrypt-manifest`)
  - path traversal is rejected
  - passphrase is never present in logs or responses

### End-to-end

- Run scraper to produce `output.final`.
- `onkit add-dir` or operate directly on `output.final`.
- `onkit encrypt --out publish --encrypt-manifest`.
- `onkit serve publish --mode encrypted`.
- Point OpenNews at the hosted manifest, unlock with the passphrase, confirm stories and thumbnails render.
- Repeat with `serve --mode proxy` against the plaintext directory and confirm identical behavior.

---

## Operational notes

- Keep the plaintext authoring directory backed up and separate from the published encrypted directory.
- Generate a long random passphrase (32+ characters) and distribute it outside the source.
- Rotate keys by re-encrypting from plaintext with `onkit encrypt` and swapping the publish directory.
- Use HTTPS at the edge even for encrypted content; encryption is for content confidentiality, not for hiding all metadata such as file sizes or request patterns.
- Run the server as an unprivileged user with the source directory mounted read-only.
- Example Docker Compose pairing: scraper writes plaintext to a shared volume, `onkit serve --mode proxy` mounts it read-only and serves ciphertext with CORS.
- Hosted manifests must allow CORS `GET` requests if the reader is on another origin.
