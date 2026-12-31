# Go method Rename

Select a trusted root `go.mod` with `--trust-solution go.mod`. Use
`rename_symbol` or `omform rename` with the declaration file and current
source signature, for example `*Session.Acquire(context.Context)`.
Keep the receiver pointer. Omit parameter names and results. Repeat grouped
types and preserve aliases, receiver type parameters and variadic syntax.
Keep the method's export visibility. Free functions, interface declarations
and Change Signature are outside this operation.

Scope is the root module in the default build without custom tags, including active tests.
Other platforms, build tags, consumers in other modules and reflection are
outside this guarantee. A possible selector in an excluded Go file blocks
the rename even if it might refer to a different receiver. Use a trusted Go toolchain and gopls on PATH with
dependencies cached. Reject workspaces, nested modules, vendor trees and
local module replacements. Run offline against a private copy. Do not run
project tests as part of Rename.

Resolve the declaration and references by Go object identity. Require
gopls edits to agree with the verified identifier locations, including a leading method name in
its own Go doc comment when present, and validate
the result before granting host writes. Refuse missing targets, conflicts,
incomplete loading and additional edits without changing the checkout.
For files already formatted by gofmt, restore alignment after the verified
rename. Preserve existing layout in unformatted files. Formatting after
the operation can block Undo if it changes the recorded bytes.
Only the host commits changes after rechecking the tree. Preserve the
operation ID for restart Undo. Undo and recovery require no language server.
