# Omform

Omform applies semantic refactorings through a CLI or a stdio MCP server.
Give it a workspace-relative file and the current symbol selector. The
language worker computes the edits. The host checks and writes them and
returns an operation ID for Undo.

This is an unsigned local preview for Apple silicon macOS. Use a disposable
copy of a trusted project. MSBuild and package targets can run code with
your permissions. Stop concurrent editors and formatters during writes.

See the [product priorities](PRODUCT.md), [roadmap](ROADMAP.md) and
[development process](PROCESS.md).

## Build and check

Use Go 1.26 with cgo, Git, Bash, Node.js 24+, npm and the .NET 10 SDK.
Put gopls 0.24.0 on PATH for the installed Go tests. Building gopls
from source requires Go 1.27 or toolchain auto-selection.
The package script builds committed HEAD.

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
  bundles TypeScript 6.0.3 and 3.9.7. Linked files are unsupported.
- [Go method, function and type Rename and trailing parameter addition](docs/go-rename.md) in one trusted module, using
  cached dependencies and checking the default build plus `integration` when declared. Rename requires Go and gopls on PATH. Parameter addition needs only Go.
- Undo covers the latest successful operation in a worktree. Keep the
  same home and worktree across restarts. Stop on a partial or unknown
  result and follow the recovery instructions.

The [fixture exchange](docs/engine-protocol.md) illustrates the internal
worker protocol. Use the CLI or MCP to request edits.

[MIT license](LICENSE)
