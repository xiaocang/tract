#!/bin/sh
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/../../../.." && pwd)
bin=$(mktemp -d "${TMPDIR:-/tmp}/tract-go-driver.XXXXXX")
trap 'rm -rf "$bin"' EXIT HUP INT TERM
(cd "$root" && go build -o "$bin/driver" ./conformance/emitter/drivers/go)
"$bin/driver" "$@"
