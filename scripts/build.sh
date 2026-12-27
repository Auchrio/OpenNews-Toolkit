#!/usr/bin/env bash
# Cross-compiles onkit for all major platforms and architectures into dist/.
#
# The version is stamped into the binary via -ldflags "-X main.cliVersion=...".
# Override it with VERSION=1.2.3 and the output directory with OUT_DIR=path.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "$script_dir/.." && pwd)"

version="${VERSION:-}"
if [[ -z "$version" ]] && command -v git >/dev/null 2>&1; then
  version="$(git -C "$repo_root" describe --tags --always --dirty 2>/dev/null || true)"
fi
if [[ -z "$version" ]]; then
  version="0.1.0"
fi

# Keep artifact names filesystem-safe.
safe_version="$(printf '%s' "$version" | sed 's/[^A-Za-z0-9._+-]/-/g; s/^-*//; s/-*$//')"
if [[ -z "$safe_version" ]]; then
  safe_version="dev"
fi

out_dir="${OUT_DIR:-$repo_root/dist}"
if [[ "$out_dir" != /* ]]; then
  out_dir="$repo_root/$out_dir"
fi

if ! command -v go >/dev/null 2>&1; then
  echo "go was not found in PATH" >&2
  exit 1
fi

targets=(
  "linux/amd64"
  "linux/arm64"
  "linux/arm/7"
  "linux/386"
  "darwin/amd64"
  "darwin/arm64"
  "windows/amd64"
  "windows/arm64"
  "windows/386"
)

rm -rf "$out_dir"
mkdir -p "$out_dir"

sums_file="$out_dir/SHA256SUMS.txt"
: > "$sums_file"

cd "$repo_root"
for target in "${targets[@]}"; do
  IFS=/ read -r goos goarch goarm <<< "$target"
  goarm="${goarm:-}"

  platform_arch="$goarch"
  if [[ -n "$goarm" ]]; then
    platform_arch="${goarch}v${goarm}"
  fi

  ext=""
  if [[ "$goos" == "windows" ]]; then
    ext=".exe"
  fi

  file_name="onkit_${safe_version}_${goos}_${platform_arch}${ext}"
  out_path="$out_dir/$file_name"

  echo "Building ${goos}/${platform_arch} -> ${file_name}"
  if [[ -n "$goarm" ]]; then
    CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" GOARM="$goarm" \
      go build -trimpath -ldflags "-s -w -X main.cliVersion=${safe_version}" -o "$out_path" ./cmd/onkit
  else
    CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
      go build -trimpath -ldflags "-s -w -X main.cliVersion=${safe_version}" -o "$out_path" ./cmd/onkit
  fi

  if command -v sha256sum >/dev/null 2>&1; then
    hash="$(sha256sum "$out_path" | awk '{print $1}')"
  else
    hash="$(shasum -a 256 "$out_path" | awk '{print $1}')"
  fi
  printf '%s  %s\n' "$hash" "$file_name" >> "$sums_file"
done

echo
printf '%-16s %-52s %s\n' "TARGET" "FILE" "SIZE"
for target in "${targets[@]}"; do
  IFS=/ read -r goos goarch goarm <<< "$target"
  goarm="${goarm:-}"
  platform_arch="$goarch"
  if [[ -n "$goarm" ]]; then
    platform_arch="${goarch}v${goarm}"
  fi
  ext=""
  if [[ "$goos" == "windows" ]]; then
    ext=".exe"
  fi
  file_name="onkit_${safe_version}_${goos}_${platform_arch}${ext}"
  size="$(wc -c < "$out_dir/$file_name" | tr -d ' ')"
  printf '%-16s %-52s %s bytes\n' "${goos}/${platform_arch}" "$file_name" "$size"
done

echo
echo "Built ${#targets[@]} artifacts for version ${safe_version} in ${out_dir}"
echo "Checksums: ${sums_file}"
