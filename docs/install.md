# Install a local Omform candidate

This local preview runs on Apple silicon macOS. Keep the executable
and both worker directories together. Use local APFS for the checkout
and home on the same volume. Put Git on PATH for Git worktrees. Provide
the .NET 10 SDK for C# or Node.js 24+ for TypeScript on the shell or MCP client's
PATH. The archive includes the TypeScript compiler. Go Rename requires
external Go and gopls executables on that same PATH. The tested versions
are Go 1.26.2 and gopls 0.24.0.

From the directory containing the archive and checksum, substitute the
actual build name below. Use a fresh directory for each install.

```sh
name=omform-0.0.0-rc.g0123456789ab-darwin-arm64
shasum -a 256 -c "$name.tar.gz.sha256" &&
  mkdir "$HOME/$name" &&
  tar -xzf "$name.tar.gz" -C "$HOME/$name" --strip-components 1
```

Check the digest against a trusted checksum. This local build has no
Developer ID signature or notarization. Keep it local. See
`notices/INDEX.txt` for component licenses and third-party notices.
Compare the first 12 characters of the installed REVISION with the suffix
of the MCP initialize response's serverInfo.version.

For an upgrade, stop the previous Omform or legacy `sifilis` process.
Keep the same user and `HOME`. Omform continues to use the private
`~/.sifilis` state directory. Install the new version into its own directory
and update the MCP command path below. Retain the previous installation.

To roll back between the tested local builds, stop the new host and
switch the command path back to the previous installation. Keep the
worktree, solution and home unchanged. Switching versions leaves source
edits in place. Use the last operation ID for Undo. Resolve any pending
recovery with the originating build before switching versions.

## Prepare a project

For trusted C# projects requiring NuGet packages, append
`--restore-from /absolute/local/feed` to `rename`, `change-signature` or
`serve`. The local directory must contain all required versions. This
authorizes one private restore. For generators that require compiled
tools, use `--build-from /absolute/local/feed` instead. It authorizes
restore and a Debug build with `--no-restore` in the same private copy.
Both options can execute project and package code with your permissions.
Only use them with trusted inputs. The copy excludes Git metadata, so
version tools may use a default version.

Method and class Rename check each declared target framework. Shared files must
belong to one project and agree on every edit across contexts. Distinct
target output paths are required. Change Signature, including parameter
rename, requires a single target per project.

With `serve --restore-from`, issue the next edit using the new signature.
For example, after renaming `Service.Process()` to `Run`, use
`Service.Run()` in the next request. Each edit has its own ID. Undo of
the second edit preserves the first. No additional restore runs.

Continuation requires a trusted SDK project with declarative restore
inputs. Omform checks the committed source hashes and private assets
before reevaluating the solution. Custom MSBuild targets, unverified
imports or property functions can require a restart. Use a fresh process
for projects whose package or SDK restore logic depends on source text.
Always restart after a successful edit with `--build-from`.

On `prepared_snapshot_changed`, inspect the current sources and restart
with the same preparation option. Do not retry the earlier successful
edit. Undo and recovery need no feed. Restart before editing again after
Undo, recovery or a failed write.

For [Go parameter addition](go-rename.md#append-a-required-parameter), only Go is needed.
For Go Rename, verify `go version` and `gopls version` in the launching environment.
Select a single trusted root module with cached dependencies. Omform uses
the local toolchain and offline module resolution. When a Go build
constraint mentions `integration`, both the default and integration builds
must load and agree on the target. No extra flag is needed. Other tags
and platforms are outside this check. It rejects nested modules, go.work, vendor
directories and local replacements. Check other platforms and downstream
modules separately. For a defined type use `--symbol 'type Store'`. For a package function use `--symbol 'Find(int)'`. For methods use the exact receiver type including
the pointer where present. Keep the same export visibility.

```sh
"$HOME/$name/omform" rename --root "$root" --trust-solution go.mod \
  --allow-writes --file store.go --symbol '*Store.Get(string)' --new-name Lookup
```

For TypeScript, prepare the required declarations as regular files. Use
a disposable copy without links, including npm bin links (use `npm ci
--no-bin-links` with a lockfile). Omform reads the exact version from
`node_modules/typescript/package.json` and runs its own bundled compiler.
Supported versions are 3.9.7, 6.0.3 and native 7.1.2. A missing manifest
selects 6.0.3. Any other version fails before writing.

Native 7.1.2 supports method Rename in one project without project
references. Keep relative config inheritance inside the workspace and
include every caller. The worker checks the native language server's edits
against compiler references and verifies bindings again after Rename.

### TypeScript interfaces and type aliases

In one TypeScript 6.0.3 or 7.1.2 project, select a named top-level
`export interface` or `export type` declaration in a `.ts` file.
For `export interface Page<T> { items: T[] }`, pass
`--symbol 'type Page' --new-name ResultPage` to CLI Rename or use
`type Page` as the MCP symbol. Omit generic parameters.

Use direct type references and type-only imports and re-exports.
For example, `import type {Page as Local}` becomes
`import type {ResultPage as Local}`. Local uses of `Local` keep their
spelling. Merged declarations, namespace-qualified references and
rewrites that would change explicit aliases are refused. Check consumers
outside the selected project separately.

### TypeScript functions

In one project on TypeScript 6.0.3 or 7.1.2, select a named top-level
function declared with `export function`. For example, to rename
`export function find<T>(value: T): T`, supply its declaration file and
`--symbol 'find<T>(T)' --new-name lookup` to `omform rename`. Use the same
symbol with MCP `rename_symbol`.

For a single top-level exported `const`, use the variable name and the
initializer's generic parameters and explicit parameter types. Select
`find<T>(T)` or `search<T>(T)` for the corresponding example below.

```ts
export const find = <T>(value: T) => value
export const search = function lookup<T>(value: T) { return value }
```

Rename changes the binding and its direct callers. The inner name
`lookup`, recursive calls to it and explicit import aliases stay intact.
Named imports and re-exports are supported when the compiler can update
them with simple replacements. For example, a plain re-export of a const
that requires inserting an alias is refused.

Overloads, default exports, mutable bindings, multiple declarations in
one statement, shorthand properties and namespace destructuring are
outside this scope. Check callers outside the project separately.

## Run CLI commands

Run `"$HOME/$name/omform" --help` or `omform rename --help` with
the install directory on PATH. Use a disposable checkout first. MSBuild
may execute project code with your permissions. Stop any MCP server
holding the same worktree. Keep the same HOME across commands.

For a trusted TypeScript worktree, select the root `tsconfig.json` of one
project or a library and its consumer. Keep inherited configs inside the
checkout. Replace the example paths and names below.
Use one shell command and let each step print its JSON result directly.

```sh
root=/absolute/path/to/checkout
rename_method() {
  "$HOME/$name/omform" rename --root "$root" --trust-solution tsconfig.json \
    --allow-writes --file lib/formatter.ts --symbol "$1" --new-name "$2"
}
rename_method 'Formatter.format(string, number)' render &&
rename_method 'Formatter.parse(string)' decode
```

For C# use the workspace-relative trusted solution instead of
`tsconfig.json`. See `omform --help` for Rename followed by Change
Signature using the updated selector. The C# worker needs local IPC
for MSBuild. In shells denying socket creation, solution loading may
fail after a minute. Omform does not retry through MCP.

For a C# extension method, keep `this` on the receiver type in `--symbol`.
For example, given `AsString(this Newline newline)` in `NewLineExtensions`,
put the current parameter name only in `--changes`. This example renames
that parameter to `newLine`. Set `root` and `feed` to absolute paths and
adapt the solution and file to your checkout.

```sh
"$HOME/$name/omform" change-signature --root "$root" --trust-solution Case.slnx \
  --allow-writes --restore-from "$feed" --file src/Markdig/Helpers/Newline.cs \
  --symbol 'NewLineExtensions.AsString(this Newline)' \
  --changes '[{"rename":"newline","to":"newLine"}]'
```

Each command takes the worktree lock separately. A failure exits
nonzero with a diagnostic on stderr. The `&&` chain stops and earlier
changes remain applied. Check the JSON status and any compiler
diagnostics even on success. Never replay a chain blindly after a
shell error. Save the last successful refactoring's `operation_id`.

```sh
"$HOME/$name/omform" undo --root "$root" --trust-solution tsconfig.json \
  --allow-writes --operation-id "$id"
```

Undo applies only to the latest successful edit. For a partial write
use `recover` with `--recovery-id` and the reported `recovery_id` instead
of `undo` and `--operation-id`. Keep the original root and solution.
If the outcome is unknown, stop and inspect before attempting any edit.

## Connect a stdio client

Replace both absolute paths and the relative solution path. Start with a
trusted disposable checkout. MSBuild may run project code with your
permissions. The following configuration grants write access. Omit
`--allow-writes` for a read-only C# binding.

```json
{
  "mcpServers": {
    "omform": {
      "command": "/Users/me/omform-0.0.0-rc.g0123456789ab-darwin-arm64/omform",
      "args": ["serve", "--allow-writes", "--root", "/Users/me/checkout", "--trust-solution", "Orders.slnx"]
    }
  }
}
```

For a top-level C# class use the declaration file and `type Name` without
namespaces or generic parameters. One declaration must match. Omform
updates explicit constructors and bound uses. The file keeps its name.

```sh
"$HOME/$name/omform" rename --root "$root" --trust-solution Orders.slnx \
  --allow-writes --file Library/Widget.cs --symbol 'type Widget' --new-name Component
```

For Go select the root `go.mod`. For TypeScript select the root `tsconfig.json` of the selected workspace.
Use one server per worktree. Ask the agent to use `rename_symbol` with
the current signature, for example `Orders.Process(int)`, and keep the
returned operation ID. Use `undo` with that ID for the latest operation.
Keep the same user, home and checkout when restarting. Preserve
`~/.sifilis` even when removing the installed directory.

Avoid concurrent editors and formatters. An external save in the last gap
before replacement can be lost. On a partial write stop editing and use
`recover` only with the reported recovery ID. An unknown outcome requires
manual inspection.
