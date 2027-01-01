#!/usr/bin/env bash
set -euo pipefail

driver_dir=$(cd -- "$(dirname -- "$0")" && pwd)
exec python -B "$driver_dir/driver.py" "$@"
