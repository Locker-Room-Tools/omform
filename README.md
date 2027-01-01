<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/brand/omform-dark.svg">
    <img src="assets/brand/omform-light.svg" width="295" alt="Omform">
  </picture>
</p>

<p align="center">Semantic refactoring for coding agents through the CLI and MCP.</p>

Give Omform a workspace-relative file, the current symbol selector and
the change you want. The language worker computes the edits. The host
checks and writes them and returns an operation ID for Undo.

This source preview builds an unsigned local package for Apple silicon macOS. Use a disposable
copy of a trusted project. MSBuild and package targets can run code with
your permissions. Stop concurrent editors and formatters during writes.

See the [product priorities](PRODUCT.md), [roadmap](ROADMAP.md) and
[development process](PROCESS.md).

## First edit from source

<img align="right" width="48" height="48" alt="" src="assets/brand/editor.svg">

On Apple silicon macOS, install Git, Go 1.26 with cgo, Bash, Node.js 24+,
npm, jq and the .NET 10 SDK. Allow network access for the initial build.
Use a trusted checkout on local APFS. The package script builds committed
HEAD and keeps the executable and workers together. No global installation
or language server is needed for this example.

From the repository root, run this block in Bash. It edits a fresh copy
of the included C# solution under your home directory.

```bash
(
  set -eo pipefail
  archive=$(bash scripts/package.sh | tail -n 1)
  demo=$(mktemp -d "$HOME/omform-demo.XXXXXXXX")
  echo "Demo directory: $demo"
  tar -xzf "$archive" -C "$demo" --strip-components 1
  fixture=research/probes/roslyn/fixture
  cp -R "$fixture" "$demo/work"
  run() {
    "$demo/omform" "$1" --root "$demo/work" --trust-solution Fixture.slnx \
      --allow-writes "${@:2}"
  }
  receipt=$(run rename --file Library/Measurements.cs \
    --symbol 'Measurements.Measure(int, int)' --new-name Compute)
  echo "$receipt"
  grep -F 'Measurements.Compute(9, 4) + Unrelated.Measure(9, 4)' "$demo/work/Consumer/Usage.cs"
  run undo --operation-id "$(jq -er .operation_id <<< "$receipt")"
  diff -r "$fixture" "$demo/work"
)
```

Expect two edits in two files. The caller still uses `Unrelated.Measure`.
Undo starts a new process and restores the original files. A successful
`diff` prints nothing. Repeating the original rename before Undo would
return `symbol_not_found` because the declaration now has a different name.
Keep the printed directory to try more commands or remove it when finished.

## Check the full package

For Go Rename tests also put gopls 0.24.0 on PATH. Building gopls from
source requires Go 1.27 or toolchain auto-selection.

```sh
set -eo pipefail
archive=$(bash scripts/package.sh | tail -n 1)
bash tests/package.sh "$archive"
```

Follow the [installation guide](docs/install.md) for setup, CLI examples,
MCP configuration, Undo and recovery. Use `omform --help` for command
syntax. A successful edit still needs an independent build or test.

## Supported scope

- C# method and top-level class Rename across agreeing target frameworks.
  Use `type Widget` for a single class declaration. The file keeps its name.
  Change Signature requires one target per project. NuGet preparation requires an explicit
  local feed. A verified restore-only MCP session can continue after an
  edit. Restart after a private build or a stale preparation refusal.
- TypeScript method Rename in a single project or a referenced composite
  pair. Keep relative config inheritance inside the checkout. The worker
  bundles 6.0.3 and 3.9.7 for both layouts and native TypeScript 7.1.2
  for single projects. TypeScript 6.0.3 and 7.1.2 also support [exported
  function Rename](docs/install.md#typescript-functions) in one project,
  including arrows and named function expressions assigned to a single
  exported const. Both versions support [interface and type alias
  Rename](docs/install.md#typescript-interfaces-and-type-aliases) with
  type-only imports and re-exports. Linked files are unsupported.
- [Go method, function and type Rename and trailing parameter addition](docs/go-rename.md) in one trusted module, using
  cached dependencies and checking the default build plus `integration` when declared. Rename requires Go and gopls on PATH. Parameter addition needs only Go.
- Undo covers the latest successful operation in a worktree. Keep the
  same home and worktree across restarts. Stop on a partial or unknown
  result and follow the recovery instructions.

The [fixture exchange](docs/engine-protocol.md) illustrates the internal
worker protocol. Use the CLI or MCP to request edits.

[Code · MIT](LICENSE) · [Artwork and permissions](ASSETS.md)
