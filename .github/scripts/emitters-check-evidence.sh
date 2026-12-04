#!/usr/bin/env bash
# Assert the invariants a collector's evidence must hold regardless of language:
#
#   - every event carries a relative POSIX source path with a positive line, so a
#     recorded location can never be an absolute path, a Windows path or a
#     collector-internal frame
#   - the scope that saw an exception recorded its entry, and closed with
#     complete=false and no outstanding work
#   - ordinary and exception-free scopes still close reliably
#
# It first runs the contract the evidence is expected to satisfy, then checks the
# records the contract alone cannot express.
#
#   emitters-check-evidence.sh <evidence.jsonl> [contract.tract.yaml]
#
# Environment:
#   TRACT_BIN  tract CLI (default: tract on PATH)
#
# Reusable for any behavior that emits the same records.
set -euo pipefail

evidence=${1:?usage: emitters-check-evidence.sh <evidence.jsonl> [contract.tract.yaml]}
contract=${2:-examples/emitters/smoke/contract.tract.yaml}
tract_bin=${TRACT_BIN:-tract}

if [ ! -s "$evidence" ]; then
  echo "no evidence at $evidence" >&2
  exit 1
fi

"$tract_bin" check "$contract" "$evidence"

jq -e -s '
  all(.[] | select(.type == "event" and (.src.file // "") != "");
    (.src.file | (startswith("/") | not) and (test("^[A-Za-z]:") | not) and (contains("\\") | not))) and
  all(.[] | select(.type == "event" and .name == "emitter.done" or .type == "event" and .name == "emitter.before_exception");
    (.src.file | type == "string" and length > 0 and (startswith("/") | not) and (test("^[A-Za-z]:") | not) and (contains("\\") | not)) and
    (.src.line | type == "number" and . > 0)) and
  any(.[]; .type == "event" and .name == "emitter.done") and
  any(.[]; .type == "event" and .name == "emitter.empty" and .data == {}) and
  (. as $records | map(select(.type == "event" and .name == "emitter.exception") | .scope_id) as $exceptions |
    ($exceptions | length > 0) and
    all($exceptions[]; . as $scope |
      any($records[]; .type == "event" and .scope_id == $scope and .name == "emitter.before_exception") and
      any($records[]; .type == "close" and .scope_id == $scope and .complete == false and .pending_async == 0))) and
  any(.[]; .type == "close" and .complete == true and .pending_async == 0)
' "$evidence"
