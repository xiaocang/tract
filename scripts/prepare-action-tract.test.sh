#!/usr/bin/env bash
set -euo pipefail

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
mkdir -p "$work/bin" "$work/assets" "$work/content"
cat > "$work/bin/curl" <<'SCRIPT'
#!/usr/bin/env bash
set -euo pipefail
output=
status=false
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) output=$2; shift 2 ;;
    -w) status=true; shift 2 ;;
    -*) shift ;;
    *) url=$1; shift ;;
  esac
done
file="$FIXTURE_DIR/${url##*/}"
if [ -f "$file" ]; then
  cp "$file" "$output"
  if [ "$status" = true ]; then printf 200; fi
else
  if [ "$status" = true ]; then printf 404; else exit 22; fi
fi
SCRIPT
cat > "$work/content/tract" <<'SCRIPT'
#!/usr/bin/env bash
printf '%s\n' 1.2.3
SCRIPT
chmod +x "$work/bin/curl" "$work/content/tract"
tar -czf "$work/assets/tract_1.2.3_linux_amd64.tar.gz" -C "$work/content" tract
(cd "$work/assets" && shasum -a 256 tract_1.2.3_linux_amd64.tar.gz > checksums.txt)
export FIXTURE_DIR="$work/assets" PATH="$work/bin:$PATH"
export RUNNER_OS=Linux RUNNER_ARCH=X64 RUNNER_TEMP="$work"
export TRACT_ACTION_REPOSITORY=xiaocang/tract GITHUB_OUTPUT="$work/output"

export TRACT_ACTION_REF=v1.2.3
bash "$root/scripts/prepare-action-tract.sh"
grep -qx 'runner-path=download' "$GITHUB_OUTPUT"
binary=$(sed -n 's/^binary=//p' "$GITHUB_OUTPUT")
test "$("$binary" --version)" = 1.2.3

# GNU sha256sum prefixes a backslash when an argument contains one. Exercise
# the Windows archive branch with that output behavior on any CI host.
cat > "$work/bin/sha256sum" <<'SCRIPT'
#!/usr/bin/env bash
set -euo pipefail
if [ "$#" -eq 0 ]; then
  shasum -a 256
else
  digest=$(shasum -a 256 < "$1")
  case "$1" in *\\*) printf '\\' ;; esac
  printf '%s  %s\n' "${digest%% *}" "$1"
fi
SCRIPT
chmod +x "$work/bin/sha256sum"
cp "$work/content/tract" "$work/content/tract.exe"
(cd "$work/content" && zip -q "$work/assets/tract_1.2.3_windows_amd64.zip" tract.exe)
(cd "$work/assets" && shasum -a 256 tract_1.2.3_windows_amd64.zip > checksums.txt)
mkdir -p "$work/windows\\temp"
mkdir -p "$work/Windows Root/System32"
cat > "$work/Windows Root/System32/tar.exe" <<'SCRIPT'
#!/usr/bin/env bash
set -euo pipefail
printf 'called\n' >> "$TAR_CALLS"
test "$1" = -xOf
unzip -p "$2" "$3"
SCRIPT
chmod +x "$work/Windows Root/System32/tar.exe"
export SYSTEMROOT="$work/Windows Root" TAR_CALLS="$work/tar-calls"
export RUNNER_OS=Windows RUNNER_TEMP="$work/windows\\temp"
: > "$GITHUB_OUTPUT"
bash "$root/scripts/prepare-action-tract.sh"
grep -qx called "$TAR_CALLS"
grep -qx 'runner-path=download' "$GITHUB_OUTPUT"
binary=$(sed -n 's/^binary=//p' "$GITHUB_OUTPUT")
test "$("$binary" --version)" = 1.2.3

# Systems without the Windows tar retain the unzip path.
real_unzip=$(command -v unzip)
cat > "$work/bin/unzip" <<'SCRIPT'
#!/usr/bin/env bash
printf 'called\n' >> "$UNZIP_CALLS"
exec "$REAL_UNZIP" "$@"
SCRIPT
chmod +x "$work/bin/unzip"
export REAL_UNZIP="$real_unzip" UNZIP_CALLS="$work/unzip-calls"
unset SYSTEMROOT SystemRoot
: > "$GITHUB_OUTPUT"
bash "$root/scripts/prepare-action-tract.sh"
grep -qx called "$UNZIP_CALLS"
grep -qx 'runner-path=download' "$GITHUB_OUTPUT"
rm "$work/bin/unzip"
export SYSTEMROOT="$work/Windows Root"

: > "$GITHUB_OUTPUT"
printf 'broken' >> "$work/assets/tract_1.2.3_windows_amd64.zip"
if bash "$root/scripts/prepare-action-tract.sh"; then
  echo 'Corrupt Windows release was accepted' >&2
  exit 1
fi
if grep -q '^runner-path=' "$GITHUB_OUTPUT"; then
  echo 'Corrupt Windows release must not fall back to building' >&2
  exit 1
fi
# Even a checksum-valid archive must fail if the requested executable is absent.
(cd "$work/content" && zip -q "$work/assets/missing.zip" tract)
cp "$work/assets/missing.zip" "$work/assets/tract_1.2.3_windows_amd64.zip"
(cd "$work/assets" && shasum -a 256 tract_1.2.3_windows_amd64.zip > checksums.txt)
: > "$GITHUB_OUTPUT"
if bash "$root/scripts/prepare-action-tract.sh"; then
  echo 'Windows release without executable was accepted' >&2
  exit 1
fi
if grep -q '^runner-path=' "$GITHUB_OUTPUT"; then
  echo 'Missing executable must not fall back to building' >&2
  exit 1
fi
printf 'not a zip' > "$work/assets/tract_1.2.3_windows_amd64.zip"
(cd "$work/assets" && shasum -a 256 tract_1.2.3_windows_amd64.zip > checksums.txt)
: > "$GITHUB_OUTPUT"
if bash "$root/scripts/prepare-action-tract.sh"; then
  echo 'Malformed Windows archive was accepted' >&2
  exit 1
fi
if grep -q '^runner-path=' "$GITHUB_OUTPUT"; then
  echo 'Malformed archive must not fall back to building' >&2
  exit 1
fi
rm "$work/bin/sha256sum"
export RUNNER_OS=Linux RUNNER_TEMP="$work"
(cd "$work/assets" && shasum -a 256 tract_1.2.3_linux_amd64.tar.gz > checksums.txt)

: > "$GITHUB_OUTPUT"
export TRACT_ACTION_REF=v1
bash "$root/scripts/prepare-action-tract.sh"
grep -qx 'runner-path=build' "$GITHUB_OUTPUT"

: > "$GITHUB_OUTPUT"
export TRACT_ACTION_REF=v1.2.4
bash "$root/scripts/prepare-action-tract.sh"
grep -qx 'runner-path=build' "$GITHUB_OUTPUT"

: > "$GITHUB_OUTPUT"
export TRACT_ACTION_REF=v1.2.3
printf 'broken' >> "$work/assets/tract_1.2.3_linux_amd64.tar.gz"
if bash "$root/scripts/prepare-action-tract.sh"; then
  echo 'Corrupt release was accepted' >&2
  exit 1
fi
if grep -q '^runner-path=' "$GITHUB_OUTPUT"; then
  echo 'Corrupt release must not fall back to building' >&2
  exit 1
fi

printf '#!/usr/bin/env bash\nprintf "9.9.9\\n"\n' > "$work/content/tract"
tar -czf "$work/assets/tract_1.2.3_linux_amd64.tar.gz" -C "$work/content" tract
(cd "$work/assets" && shasum -a 256 tract_1.2.3_linux_amd64.tar.gz > checksums.txt)
if bash "$root/scripts/prepare-action-tract.sh"; then
  echo 'Release with wrong version was accepted' >&2
  exit 1
fi
if grep -q '^runner-path=' "$GITHUB_OUTPUT"; then
  echo 'Wrong version must not fall back to building' >&2
  exit 1
fi
