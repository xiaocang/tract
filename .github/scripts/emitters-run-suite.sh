#!/usr/bin/env bash
# Run one collector smoke suite for one language.
#
#   emitters-run-suite.sh <language> <suite>
#
#   language  go | python | typescript | csharp | lua
#   suite     smoke        the collector writes the records the contracts expect
#             no-evidence  the same tests run with TRACT_EVIDENCE unset, and no
#                          file may be created
#             async        spawn lineage, unfinished work and complete=false closes
#
# Environment:
#   TRACT_EVIDENCE  evidence file path (set by the workflow); no-evidence needs it
#                   only to assert that the file stays absent
#   TRACT_BIN       tract CLI used for the contract checks (default: tract on PATH)
#
# Adding a language means adding one case below; the workflow stays unchanged.
set -euo pipefail

usage='usage: emitters-run-suite.sh <go|python|typescript|csharp|lua> <smoke|no-evidence|async>'
language=${1:?"$usage"}
suite=${2:?"$usage"}

smoke=examples/emitters/smoke
tract_bin=${TRACT_BIN:-tract}

# Test selections shared by smoke and no-evidence, which run the same tests once
# with evidence and once without.
go_collector='TestRecordsEvidence|TestSwallowedBadPayloadStaysIncomplete|TestExceptionClosesScope'
go_async='TestScopeSourceCallers|TestSpawnLinksParentAndClosesReliably|TestUnfinishedSpawnIsNotACompleteClose|TestFinishAfterCloseWritesNothing|TestSpawnedGoroutineFinishesBeforeClose'
csharp_collector='FullyQualifiedName~CollectorTests|FullyQualifiedName~ParallelTests|FullyQualifiedName~SourceNormalizationTests'
csharp_async='FullyQualifiedName~AsyncTests|FullyQualifiedName~AsyncLockOrderTests|FullyQualifiedName~RunAsyncTests'

# Each language loads its collector through its own loader, so the tests always
# see examples/emitters/<language> as the module under test.
if [ "$language" = lua ]; then
  export LUA_PATH="examples/emitters/lua/?.lua;;"
fi

# The no-evidence suite runs the very same commands with the variable removed
# from the environment instead of set to a path.
wrapper=(env)
if [ "$suite" = no-evidence ]; then
  wrapper=(env -u TRACT_EVIDENCE)
fi

run_suite() {
  case "$language" in
    go)
      case "$suite" in
        smoke|no-evidence) "${wrapper[@]}" go test ./"$smoke"/go -count=1 -run "$go_collector" ;;
        async) "${wrapper[@]}" go test ./"$smoke"/go -count=1 -run "$go_async" ;;
      esac
      ;;
    python)
      case "$suite" in
        smoke) "${wrapper[@]}" python -m pytest -q "$smoke"/python ;;
        no-evidence) "${wrapper[@]}" python -m pytest -q "$smoke"/python/test_collector.py ;;
        async) "${wrapper[@]}" python -m pytest -q "$smoke"/python/test_async.py ;;
      esac
      ;;
    typescript)
      case "$suite" in
        smoke|no-evidence) "${wrapper[@]}" npx --no-install vitest run "$smoke"/typescript/collector.test.ts ;;
        async) "${wrapper[@]}" npx --no-install vitest run "$smoke"/typescript/async.test.ts ;;
      esac
      ;;
    csharp)
      case "$suite" in
        smoke|no-evidence) "${wrapper[@]}" dotnet test "$smoke"/csharp/CollectorSmoke.csproj --configuration Release --filter "$csharp_collector" ;;
        async) "${wrapper[@]}" dotnet test "$smoke"/csharp/CollectorSmoke.csproj --configuration Release --filter "$csharp_async" ;;
      esac
      ;;
    lua)
      case "$suite" in
        smoke|no-evidence) "${wrapper[@]}" busted "$smoke"/lua/collector_spec.lua ;;
        async) "${wrapper[@]}" busted "$smoke"/lua/async_spec.lua ;;
      esac
      ;;
    *)
      echo "unknown language: $language" >&2
      exit 2
      ;;
  esac
}

check_async_contracts() {
  "$tract_bin" check "$smoke"/async.tract.yaml "$TRACT_EVIDENCE"

  # Unfinished work must never look like a reliable close, so the same evidence
  # has to be insufficient: exit status 2 is the pass condition.
  local result=0
  "$tract_bin" check "$smoke"/async-unfinished.tract.yaml "$TRACT_EVIDENCE" || result=$?
  if [ "$result" -ne 2 ]; then
    echo "expected tract check to report insufficiency (exit 2), got $result" >&2
    exit 1
  fi
}

case "$suite" in
  smoke|async)
    : "${TRACT_EVIDENCE:?"$suite suite needs TRACT_EVIDENCE"}"
    run_suite
    if [ "$suite" = async ]; then
      check_async_contracts
    fi
    ;;
  no-evidence)
    : "${TRACT_EVIDENCE:?"no-evidence suite needs TRACT_EVIDENCE to know which file must stay absent"}"
    # The suite that ran before this one already wrote a file at that path; move
    # it aside so the assertion below is about this run only.
    if [ -e "$TRACT_EVIDENCE" ]; then
      recorded=$(mktemp "${TRACT_EVIDENCE}.recorded.XXXXXX")
      mv "$TRACT_EVIDENCE" "$recorded"
      printf 'Previous evidence saved to %s\n' "$recorded"
    fi
    run_suite
    test ! -e "$TRACT_EVIDENCE"
    ;;
  *)
    echo "unknown suite: $suite" >&2
    exit 2
    ;;
esac
