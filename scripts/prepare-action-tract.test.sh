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
