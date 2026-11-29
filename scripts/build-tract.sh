#!/usr/bin/env bash
# Builds the tract CLI from this repository into the given path.
# Shared by the composite actions so the CLI is built from the action checkout,
# not from the caller's workspace.
set -euo pipefail

out=${1:?usage: build-tract.sh <output-path>}
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
(cd "$root" && GOWORK=off go build -o "$out" ./cmd/tract)
