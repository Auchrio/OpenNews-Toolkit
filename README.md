# OpenNews Toolkit (`onkit`)

A helper CLI for creating, maintaining, encrypting, and hosting an OpenNews
source. It complements the scraper and works with both Markdown and single-file
HTML stories, staying compatible with the OpenNews reader's
`opennews-aes-gcm-v1` envelope.

See [opennews-source-toolkit-go.md](./opennews-source-toolkit-go.md) for the
full design document.

## Build

```sh
go build -o onkit ./cmd/onkit
```

The binary is called `onkit`.

### Cross-compiling

Generate static builds for all major platforms and architectures into `dist/`:

```powershell
# Windows (PowerShell 5.1+)
.\scripts\build.ps1
```

```sh
# Linux / macOS
./scripts/build.sh
```

Both scripts build `CGO_ENABLED=0` binaries for `linux/amd64`, `linux/arm64`,
`linux/armv7`, `linux/386`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`,
`windows/arm64`, and `windows/386`. The version defaults to
`git describe --tags --always --dirty` (falling back to `0.1.0`) and is
stamped into `onkit --version` via `-ldflags "-X main.cliVersion=..."`;
override it with `-Version` (PowerShell) or `VERSION=1.2.3` (bash). Outputs are
written to `dist/` (override with `-OutputDir` or `OUT_DIR`) together with
`dist/SHA256SUMS.txt`.

## Quick start

```sh
# Create a source directory with manifest.json, stories/, and images/
onkit init ./source --title "The Daily Example" --author "Example Staff"

# Add a single story (autofills metadata from the file)
onkit add ./incoming/article.html --source-url https://publisher.example/2026/12/25/article.html

# Batch-import a folder of Markdown/HTML stories
onkit add-dir ./downloads/today --recursive --on-duplicate skip

# Inspect and validate
onkit list ./source
onkit validate ./source
onkit validate ./source --deep --key-env OPENNEWS_SOURCE_KEY

# Standalone metadata autofill (never overwrites unless --overwrite)
onkit autofill ./source --dry-run
onkit autofill ./source

# Encrypt into a publish directory (separate from the plaintext source)
onkit encrypt ./source --out ./publish --encrypt-manifest --key-env OPENNEWS_SOURCE_KEY

# Restore a publish directory for editing
onkit decrypt ./publish --out ./restored --key-env OPENNEWS_SOURCE_KEY

# Remove a story
onkit remove <id-or-source-url> --delete-assets
```

## Commands

| Command | Purpose |
| --- | --- |
| `onkit init [dir]` | Create `manifest.json`, `stories/`, `images/` |
| `onkit add <file>` | Add one story file to the manifest |
| `onkit add-dir <dir>` | Batch-import Markdown/HTML stories |
| `onkit remove <id\|url>` | Remove a story entry (optionally delete assets) |
| `onkit autofill [dir]` | Fill missing metadata from story files |
| `onkit list [dir]` | Print a compact story table |
| `onkit validate [dir]` | Validate manifest, references, flags, envelopes (`--deep`) |
| `onkit encrypt <src> --out <dir>` | Produce an encrypted publish directory |
| `onkit decrypt <publish> --out <dir>` | Restore plaintext files from a publish directory |
| `onkit serve [dir]` | Host a source over HTTP (`plain`, `encrypted`, `proxy`) |

### Collections, hubs, and archives

`onkit` handles both a single source directory and a scraper-style collection:

```text
output/
  manifest.json        # hub: source.recommendedSources -> ./nyt/manifest.json, ./wsj/...
  nyt/
    manifest.json      # recent stories in "stories", older chunks in "archives"
    stories/
    images/
    archive/           # e.g. 2025.json referenced by manifest "archives"
  wsj/
    manifest.json
    ...
```

- A root `manifest.json` whose `source.recommendedSources` point at local
  sub-source manifests (for example `./nyt/manifest.json`) is a **hub
  manifest**. The hub is a regular source for the reader (it advertises
  recommendations) and the subdirectories are separate sources.
- Manifests can list archive files in a top-level `archives` array. Entries may
  be strings (`"./archive/2025.json"`) or objects (`{"url": "..."}` /
  `{"link": "..."}`). Each archive file is either a JSON array of story objects
  or an object with a `stories` array. Relative links inside an archive resolve
  against the archive file URL, so links in `archive/2025.json` usually start
  with `../stories/...`.
- `validate`, `list`, `autofill`, `encrypt`, and `decrypt` accept a single
  source or a collection root; on a collection root they process the hub
  manifest and every sub-source.
- `encrypt` encrypts archive files the same way as manifests: with
  `--encrypt-manifest` they become `opennews-aes-gcm-v1` envelopes at the same
  paths and archive story links are rewritten to `.encrypted`. Without
  `--encrypt-manifest` the archive JSON stays plaintext with rewritten links.
  `decrypt` restores both.
- Story `format: "html"` and `type: "html"` hints are honored in addition to
  `.html`/`.htm` link extensions.

### Common flags

```text
--manifest PATH   Manifest path inside the source (default: <dir>/manifest.json)
--key-env NAME    Read the passphrase from an environment variable
--key-file PATH   Read the passphrase from a file (0600 recommended)
--key-stdin       Read the passphrase from stdin
--dry-run         Print planned changes without writing
--json            Machine-readable output
--verbose         Detailed progress output
```

`--key VALUE` is accepted as a convenience but warns: process arguments are
visible to other local users. Prefer `--key-env`, `--key-file`, or `--key-stdin`.
Passphrases are never written to manifests, logs, or responses.

For `add`, `add-dir`, and `remove`, the source is the current directory (or the
directory containing `--manifest`). Use `--manifest` to target a source from
elsewhere.

### `add` and `add-dir` metadata

- **HTML**: title from `<h1>`/`<title>`, author from byline elements (skipping
  location sub-blocks), date from `<time>`/meta tags/header text/URL path,
  preview from the first qualifying `<p>` in the article body, and the first
  embedded `data:image/...` thumbnail exported to `images/<id>.<ext>`.
- **Markdown**: title from the first `# ` heading, author from a `By ...` line or
  front matter, date from front matter/`Published:` lines/URL path, preview from
  the first qualifying paragraph, first image as thumbnail (data URIs exported
  to `images/<id>.<ext>`).
- **Sidecars**: `<file>.meta.json` (or `<file-without-ext>.meta.json`) provides
  explicit per-file overrides.
- **IDs**: explicit `--id`, else the first 32 hex chars of SHA-256 over the
  canonical `sourceUrl`, else normalized relative path or title+date.
- **Duplicate handling**: `--on-duplicate skip|replace|error` (default `skip`).
  `error` aborts before writing anything; combine with `--dry-run` to preview.
- **`add-dir --encrypt`**: encrypts newly added/changed stories and their
  referenced local images in place (rewriting references to `.encrypted`).

### `encrypt` / `decrypt`

`encrypt` reads the plaintext source and writes only encrypted envelopes into
`--out` (plaintext is not copied unless `--keep-plaintext`):

```sh
onkit encrypt ./source --out ./publish \
  --key-env OPENNEWS_SOURCE_KEY \
  --encrypt-manifest
```

Options: `--encrypt-manifest`, `--all-assets`, `--keep-plaintext`, `--force`
(replace a non-empty output directory), `--encrypt-remote`. The output is staged
in a temp directory and moved into place atomically.

### `serve` modes

```sh
# Plaintext source, files as-is (Range + CORS supported)
onkit serve ./source --mode plain --addr :8080

# Pre-encrypted store from `onkit encrypt`
onkit serve ./publish --mode encrypted --addr :8080

# Plaintext on disk, encrypted on the wire (passphrase required)
onkit serve ./source --mode proxy --addr :8080 \
  --key-env OPENNEWS_SOURCE_KEY --encrypt-manifest
```

- All responses include CORS headers (`Access-Control-Allow-Origin: *` by
  default, `--cors-origin` to restrict) and `OPTIONS` returns `204`.
- `plain` mode supports `Range`/`Accept-Ranges` and conditional requests.
- `encrypted` mode serves envelopes as `application/json; charset=utf-8` with
  no range support.
- `proxy` mode maps `/path.encrypted` to the plaintext file, rewrites relative
  image references to `.encrypted`, encrypts the response with a fresh salt/IV,
  returns `404` for plaintext paths (unless `--allow-plaintext` for debugging),
  caches completed envelopes in an LRU (`--no-cache` for fresh salt/IV every
  request), and caps file sizes with `--max-file-size`.
- `serve` options: `--mode`, `--addr`, `--encrypt-manifest`,
  `--allow-plaintext`, `--cors-origin`, `--no-cache`, `--max-file-size`,
  `--encrypt-remote`, `--verify-key`, `--access-log` (paths only, no query
  strings), `--tls-cert`, `--tls-key`.
- Graceful shutdown on SIGINT/SIGTERM; request read/write/idle timeouts are set.

#### Hosting multiple sources

A directory that contains immediate subdirectories that each have a
`manifest.json` is hosted as a **multi-source root**. Every sub-source is
mounted under its directory name in all three modes:

```text
collection/
  manifest.json                 # optional hub manifest
  daily-example/manifest.json
  weekly-review/manifest.json
```

If the root also has a `manifest.json` whose `source.recommendedSources` point
at local sub-source manifests (for example `./daily-example/manifest.json`), it
is served as the hub at `/manifest.json` in addition to the sub-sources. Without
such a hub, the root itself must not have a `manifest.json`.

```sh
onkit serve ./collection --mode proxy --addr :8080 \
  --key-env OPENNEWS_SOURCE_KEY --encrypt-manifest

# GET http://localhost:8080/                              -> JSON index
# GET http://localhost:8080/manifest.json                 -> hub (when present)
# GET http://localhost:8080/daily-example/manifest.json
# GET http://localhost:8080/weekly-review/manifest.json
```

- Relative references inside each sub-source resolve against that sub-source's
  manifest URL (`/daily-example/manifest.json`), so
  `./stories/x.html.encrypted` maps to `/daily-example/stories/x.html.encrypted`.
  Archive files and archive story links resolve the same way.
- `GET /` returns a JSON index of hosted sources:
  `{"manifest":"/manifest.json","sources":[{"name":"daily-example","manifest":"/daily-example/manifest.json","manifestEncrypted":true}]}`
  (the `manifest` fields appear when a hub manifest is served).
- In `proxy` mode archive files referenced by a manifest are rewritten and
  encrypted like manifests: story links inside them gain `.encrypted`, and with
  `--encrypt-manifest` the archive JSON response itself is an envelope.
- Unknown source prefixes, paths without a source prefix, and traversal
  attempts return `404`.
- One passphrase applies to every sub-source by default. To use different keys:
  - with `--key-env NAME`, per-source overrides are read from `NAME_<SOURCE>`
    variables (upper-cased, non-alphanumeric characters replaced with `_`),
    falling back to `NAME` — e.g. `OPENNEWS_SOURCE_KEY_BETA` overrides
    `OPENNEWS_SOURCE_KEY` for `beta/`;
  - with `--key-file PATH`, pointing `PATH` at a directory reads one file per
    source named after the source (`<PATH>/beta`);
  - `--key-stdin` and `--key` apply one passphrase to every source.
- A hub `manifest.json` (when present) uses the shared passphrase (or the
  default `NAME` variable for `--key-env`); per-source overrides apply to the
  sub-sources.
- In `encrypted` mode `--verify-key` verifies every sub-source with its
  passphrase.

The reader needs the same passphrase to decrypt. Distribute it out of band;
never put it in a plaintext manifest. Use HTTPS at the edge even for encrypted
content.

## Docker

The image defaults to **proxy mode**. Mount a plaintext source directory at
`/source` (read-only) and every response is encrypted on the wire, including
`manifest.json`:

```sh
docker build -t onkit .
docker run --rm -p 8080:8080 \
  -v "$PWD/source:/source:ro" \
  -e OPENNEWS_SOURCE_KEY='your-long-random-passphrase' \
  onkit
```

The default command is:

```text
onkit serve /source --mode proxy --addr :8080 --encrypt-manifest --key-env OPENNEWS_SOURCE_KEY
```

Mounting a multi-source root (a directory of source subdirectories, optionally
with a hub `manifest.json`) at `/source` works with the same command: each
subdirectory is served at `/<subdir>/manifest.json`, a hub manifest is served at
`/manifest.json`, and `/` returns the source index (see
[Hosting multiple sources](#hosting-multiple-sources)); per-source keys can be
supplied with `OPENNEWS_SOURCE_KEY_<SOURCE>` variables such as
`OPENNEWS_SOURCE_KEY_DAILY_EXAMPLE`.

To serve a pre-encrypted publish directory instead, override the command:

```sh
docker run --rm -p 8080:8080 -v "$PWD/publish:/source:ro" \
  onkit serve /source --mode encrypted --addr :8080
```

### Setting the encryption key

Proxy mode requires a passphrase. Pick exactly one source and pass it to the
container:

- **Environment variable (image default):** `--key-env OPENNEWS_SOURCE_KEY`
  with `-e OPENNEWS_SOURCE_KEY='...'`, `--env-file`, or Compose
  `environment:`.

  ```sh
  # .env file referenced by Compose or passed with --env-file
  OPENNEWS_SOURCE_KEY=your-long-random-passphrase
  ```

- **Key file (recommended for Docker secrets):** mount a file and use
  `--key-file`. Trailing CR/LF is stripped, so a file written with `echo` works.

  ```sh
  docker run --rm -p 8080:8080 \
    -v "$PWD/source:/source:ro" \
    -v "$PWD/source.key:/run/secrets/onkit-key:ro" \
    onkit serve /source --mode proxy --addr :8080 --encrypt-manifest \
      --key-file /run/secrets/onkit-key
  ```

- **stdin:** use `--key-stdin` with `docker run -i` and pipe the passphrase in.

- **`--key VALUE`** works but prints a warning: command-line arguments are
  visible to other local users and show up in `docker inspect`.

Note that `docker inspect` also exposes `-e` environment values; on shared
hosts prefer a mounted key file or Docker secret over an environment variable.

Example Compose pairing with a scraper that writes plaintext to a shared volume:

```yaml
services:
  scraper:
    # ... writes plaintext source into /data
    volumes:
      - scraped:/data

  onkit:
    image: onkit
    environment:
      OPENNEWS_SOURCE_KEY: ${OPENNEWS_SOURCE_KEY}
    volumes:
      - scraped:/source:ro
    ports:
      - "8080:8080"
```

Prefer `--mode encrypted` for public high-traffic hosting; use proxy mode for
convenience or private distribution.

## Envelope format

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

AES-256-GCM with PBKDF2-HMAC-SHA-256 (250000 iterations, 32-byte key), random
16-byte salt and 12-byte IV per item. `mediaType` is required for encrypted
binary images and omitted for text.

## Security notes

- Generate a long random passphrase (32+ characters) and distribute it outside
  the source.
- Keep the plaintext authoring directory backed up and separate from the
  published encrypted directory.
- Rotate keys by re-encrypting from plaintext with `onkit encrypt` and swapping
  the publish directory.
- Run the server as an unprivileged user with the source directory mounted
  read-only.
- Encrypted sources are not DRM: anyone with the passphrase can read the
  content, and an unencrypted manifest reveals that stories exist.

## Development

```sh
go test ./...
go vet ./...
```

Layout:

```text
cmd/onkit/            CLI commands
internal/collection/  single-source, multi-source, and hub discovery
internal/envelope/    opennews-aes-gcm-v1 envelope crypto
internal/manifest/    manifest/archive load/normalize/save and URL rewriting
internal/metadata/    HTML/Markdown metadata extraction and merging
internal/media/       MIME helpers
internal/source/      init/add/add-dir/remove/autofill/list/validate/encrypt/decrypt
internal/server/      HTTP hosting (plain, encrypted, proxy)
testdata/             fixtures used by tests
```

