#!/usr/bin/env bash
set -euo pipefail

archive=${1:?expected a local tar.gz package}
if [[ $(go env GOOS GOARCH CGO_ENABLED) != $'darwin\narm64\n1' ]]; then
  echo "Package tests require macOS arm64 with cgo enabled" >&2
  exit 1
fi
install=$(mktemp -d)
trap 'rm -rf "$install"' EXIT
(
  cd "$(dirname "$archive")"
  file=$(basename "$archive")
  shasum -a 256 "$file" | cmp - "$file.sha256"
  tar -xzf "$file" --strip-components 1 -C "$install"
)
cd "$(dirname "$0")/.."
for component in go-sdk golang.org_x_tools golang.org_x_mod Microsoft.CodeAnalysis.CSharp/ typescript-3 typescript-7/NOTICE.txt @typescript/typescript-darwin-arm64/LICENSE; do
  grep -Fq "$component" "$install/notices/INDEX.txt"
done
test -s "$install/notices/dotnet-LICENSE.txt"
OMFORM_TEST_INSTALL="$install" go test -count=1 -tags integration \
  -run '^TestInstalledPackage$' ./cmd/omform
