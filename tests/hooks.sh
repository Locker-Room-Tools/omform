#!/usr/bin/env bash
set -euo pipefail

hooks=$PWD/.githooks
repo=$(mktemp -d)
trap 'rm -rf "$repo"' EXIT
cd "$repo"
git init -q
git config user.name Test
git config user.email test@example.invalid
git config commit.gpgsign false
git config core.hooksPath "$hooks"

reject() {
  if git commit -qm "$1" 2>/dev/null; then
    echo "Unexpected commit: $1" >&2
    exit 1
  fi
}

printf 'package sample\nvar x=1\n' > 'file one.go'
git add .
gofmt -w 'file one.go'
reject 'fix: staged Go is unformatted'
git add .
printf 'invalid Go\n' > 'file one.go'
reject 'no prefix'
reject 'feat: '
git commit -qm 'feat(host)!: check only staged content'
printf 'trailing space \n' > notes
git add notes
reject 'docs: check whitespace'
