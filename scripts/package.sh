#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
if [[ $(uname -sm) != "Darwin arm64" || $(go env GOOS GOARCH CGO_ENABLED) != $'darwin\narm64\n1' ]]; then
  echo "Local packages require macOS arm64 with native Go and cgo enabled" >&2
  exit 1
fi

revision=$(git rev-parse HEAD)
version="0.0.0-rc.g${revision:0:12}"
name="omform-$version-darwin-arm64"
mkdir -p bin
out="$PWD/bin"
stage=$(mktemp -d "$out/package.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
pkg="$stage/$name"
mkdir -p "$stage/src" "$pkg/typescript"
git archive "$revision" | tar -xf - -C "$stage/src"
cd "$stage/src"
go build -trimpath -ldflags "-X github.com/Locker-Room-Tools/sifilis/internal/mcpserver.version=$version" -o "$pkg/omform" ./cmd/omform
dotnet publish engines/roslyn -c Release -r osx-arm64 --self-contained false \
  -p:PublishReadyToRun=true -p:DebugType=None -p:DebugSymbols=false -o "$pkg/roslyn"
if [[ -e "$pkg/roslyn/Worker.pdb" ]] || LC_ALL=C grep -aFq "$stage" "$pkg/roslyn/Worker.dll"; then
  echo "Worker contains local debug metadata" >&2
  exit 1
fi
cp engines/typescript/{worker.cjs,native.mjs,lsp.mjs,package.json,package-lock.json} "$pkg/typescript/"
npm ci --prefix "$pkg/typescript" --ignore-scripts --no-audit --no-fund --no-bin-links
node scripts/notices.mjs "$pkg" "$(command -v dotnet)"
cp LICENSE docs/install.md "$pkg/"
printf '%s\n' "$revision" >"$pkg/REVISION"
cd "$stage"
COPYFILE_DISABLE=1 tar -czf "$name.tar.gz" "$name"
shasum -a 256 "$name.tar.gz" >"$name.tar.gz.sha256"
mv "$name.tar.gz" "$name.tar.gz.sha256" "$out/"
echo "$out/$name.tar.gz"
