#!/usr/bin/env bash
# Runs the "Check contract" script of action.yml against local fixtures.
set -euo pipefail

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
shell=${BASH:-bash}

awk '/^    - name: Check contract$/ {step=1}
     step && /^      run: \|$/ {body=1; next}
     body {sub(/^        /, ""); print}' "$root/action.yml" > "$work/check.sh"
(cd "$root" && GOWORK=off go build -o "$work/tract" ./cmd/tract)

mkdir -p "$work/ws/app/[id]" "$work/ws/ev/a/b"
cp "$root/examples/hello/hello.tract.yaml" "$work/ws/c.tract.yaml"
cp "$root/examples/hello/pass.jsonl" "$work/ws/app/[id]/e.jsonl"
cp "$root/examples/hello/pass.jsonl" "$work/ws/ev/pass.jsonl"
cp "$root/examples/hello/fail.jsonl" "$work/ws/ev/a/b/fail.jsonl"
cd "$work/ws"

# run <expected step status> <expected exit-code output> <evidence> [VAR=value...]
run() {
  local want=$1 code=$2 evidence=$3 got=0
  shift 3
  : > "$work/output"
  env TRACT_ACTION_ROOT="$root" TRACT_CONTRACT=c.tract.yaml TRACT_EVIDENCE="$evidence" \
    TRACT_DIALECT_DIR= TRACT_SVG= TRACT_SVG_DIR= TRACT_FORMAT=text TRACT_SRC_HYGIENE= \
    TRACT_EXPECT_EXIT_CODE= TRACT_EXPECT_STDERR= TRACT_RUNNER_PATH=download \
    TRACT_DOWNLOADED_BINARY="$work/tract" GITHUB_OUTPUT="$work/output" \
    GITHUB_STEP_SUMMARY= RUNNER_TEMP="$work" RUNNER_OS=Linux "$@" \
    "$shell" "$work/check.sh" > "$work/log" 2>&1 || got=$?
  if [ "$got" != "$want" ] || ! grep -qx "exit-code=$code" "$work/output"; then
    echo "evidence '$evidence' $*: want status $want exit-code $code, got status $got" >&2
    cat "$work/output" "$work/log" >&2
    exit 1
  fi
}

run 0 0 'app/[id]/e.jsonl'
run 0 0 'ev/*.jsonl'
run 3 3 'missing/*.jsonl'
run 0 3 'missing/*.jsonl' TRACT_EXPECT_EXIT_CODE=3 TRACT_EXPECT_STDERR='no evidence files matched'
run 1 3 'missing/*.jsonl' TRACT_EXPECT_EXIT_CODE=3 TRACT_EXPECT_STDERR='something else'
run 0 3 'ev/*.jsonl' TRACT_SVG=a.svg TRACT_SVG_DIR=svgs TRACT_EXPECT_EXIT_CODE=3
run 0 0 'ev\pass*.jsonl' RUNNER_OS=Windows
if "$shell" -c 'shopt -s globstar' 2>/dev/null; then
  run 1 1 'ev/**/*.jsonl'
else
  run 3 3 'ev/**/*.jsonl'
  grep -q 'needs bash 4' "$work/log"
fi
echo "action input tests passed ($("$shell" -c 'echo "$BASH_VERSION"'))"
