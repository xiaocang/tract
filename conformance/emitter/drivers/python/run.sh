#!/usr/bin/env bash
set -euo pipefail

driver_dir=$(cd -- "$(dirname -- "$0")" && pwd)
exec "${PYTHON:-python3}" -B "$driver_dir/driver.py" "$@"
