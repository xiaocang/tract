#!/usr/bin/env bash
set -euo pipefail

ref=${TRACT_ACTION_REF:-}
repository=${TRACT_ACTION_REPOSITORY:-}
work=$(mktemp -d "${RUNNER_TEMP:-/tmp}/tract-download.XXXXXX")

use_build() {
  rm -rf -- "$work"
  echo "Tract action: building from source ($1)"
  printf 'runner-path=build\n' >> "$GITHUB_OUTPUT"
  exit 0
}

if [[ ! "$ref" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || [[ ! "$repository" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]]; then
  use_build "no exact release ref"
fi

case "${RUNNER_OS:-}" in Linux) os=linux ;; macOS) os=darwin ;; Windows) os=windows ;; *) use_build "unsupported OS" ;; esac
case "${RUNNER_ARCH:-}" in X64) arch=amd64 ;; ARM64) arch=arm64 ;; *) use_build "unsupported architecture" ;; esac
version=${ref#v}
extension=tar.gz
binary=tract
if [ "$os" = windows ]; then extension=zip; binary=tract.exe; fi
archive="tract_${version}_${os}_${arch}.${extension}"
base="https://github.com/${repository}/releases/download/${ref}"
status=$(curl -sSL -o "$work/$archive" -w '%{http_code}' "$base/$archive") || use_build "release unavailable"
if [ "$status" = 404 ]; then use_build "release asset unavailable"; fi
if [ "$status" != 200 ]; then use_build "release unavailable (HTTP $status)"; fi
curl -fsSL -o "$work/checksums.txt" "$base/checksums.txt"
expected=$(awk -v filename="$archive" '$2 == filename {print $1; count++} END {if (count != 1) exit 1}' "$work/checksums.txt")
if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum < "$work/$archive" | awk '{print $1}')
else
  actual=$(shasum -a 256 < "$work/$archive" | awk '{print $1}')
fi
if [[ ! "$expected" =~ ^[0-9a-f]{64}$ ]] || [ "$actual" != "$expected" ]; then
  echo "::error::Tract release checksum mismatch" >&2
  exit 1
fi
if [ "$os" = windows ]; then
  if [ -n "${SYSTEMROOT:-${SystemRoot:-}}" ] && [ -f "${SYSTEMROOT:-${SystemRoot:-}}/System32/tar.exe" ]; then
    if ! "${SYSTEMROOT:-${SystemRoot:-}}/System32/tar.exe" -xOf "$work/$archive" "$binary" > "$work/$binary"; then
      echo "::error::Tract release extraction failed" >&2
      exit 1
    fi
  elif ! unzip -p "$work/$archive" "$binary" > "$work/$binary"; then
    echo "::error::Tract release extraction failed" >&2
    exit 1
  fi
else
  tar -xOzf "$work/$archive" "$binary" > "$work/$binary"
fi
chmod +x "$work/$binary"
if [ "$("$work/$binary" --version)" != "$version" ]; then
  echo "::error::Tract release version does not match $ref" >&2
  exit 1
fi
echo "Tract action: using verified release $ref"
printf 'runner-path=download\nbinary=%s\n' "$work/$binary" >> "$GITHUB_OUTPUT"
