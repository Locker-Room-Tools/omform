# Go Rename

Select a trusted root `go.mod` with `--trust-solution go.mod`. Use
`rename_symbol` or `omform rename` with the declaration file and current
source signature, for example `*Session.Acquire(context.Context)`.
Keep the receiver pointer. Omit parameter names and results. Repeat grouped
types and preserve aliases, receiver type parameters and variadic syntax.
For a package-level defined type use `type Store`, even for `Store[T any]`.
Omit type parameters only for the type selector. Preserve export visibility.
For a package function use `Find(int)` or `Map[T, U](T, U)` without a
receiver or package prefix. Include generic parameter names in order.
Omit constraints. Supply the new identifier alone in every case.

Aliases, implicit embedded field edits, interface methods and Change
Signature are unsupported. Avoid implicit entry points. Omform refuses
init, main in package main, bodyless functions and functions prefixed
with Test, Benchmark, Fuzz or Example in test files.

Scope is the root module on the current platform, including active tests.
Always check the default build. If a Go build constraint mentions
`integration`, also check `-tags=integration` on the same snapshot.
The declaration must resolve in both builds. A shared file must have
identical reference sites in each, including an empty set. Require exact
gopls edits and verify updated bindings separately on private copies.
Combine disjoint files, count shared edits once and journal one operation.
A failed load or conflicting binding blocks the entire rename.

Other platforms, additional tags, consumers in other modules and reflection are
outside this guarantee. A possible method selector or package identifier in an excluded Go file blocks
the rename even if it might refer to a different receiver. Use a trusted Go toolchain and gopls on PATH with
dependencies cached. Reject workspaces, nested modules, vendor trees and
local module replacements. Run offline against a private copy. Do not run
project tests as part of Rename.

Resolve the declaration and references by Go object identity. Require
gopls edits to agree with the verified identifier locations, including a leading declaration name in
its own Go doc comment when present, and validate
the result before granting host writes. Refuse missing targets, conflicts,
incomplete loading and additional edits without changing the checkout.
For files already formatted by gofmt, restore alignment after the verified
rename. Preserve existing layout in unformatted files. Formatting after
the operation can block Undo if it changes the recorded bytes.
Only the host commits changes after rechecking the tree. Preserve the
operation ID for restart Undo. Undo and recovery require no language server.
