#!/usr/bin/env sh
set -eu
here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
exec dotnet run --project "$here/Driver.csproj" --configuration Release -- "$@"
