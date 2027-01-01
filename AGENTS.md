# Working on Omform

- Start with [PRODUCT.md](PRODUCT.md), [ROADMAP.md](ROADMAP.md) and
  [PROCESS.md](PROCESS.md). Use the current checkpoint when available.
  A public contribution can start with a ticket or a self-contained PR.
- Branch from `dev`, use Conventional Commits and follow the
  [local checks](PROCESS.md#local-checks) and
  [promotion rules](PROCESS.md#gitflow-and-conventional-commits).
- Keep code, comments and documentation in English. Define small Go
  interfaces where the application consumes them. Keep language-specific
  logic in the engine adapters and share application behavior across CLI
  and MCP.
- Engines propose edits. The host validates them and owns writes,
  recovery and Undo. Reject invalid arguments and unsupported targets
  explicitly. Verify edits and refusals on disposable copies.
- Preserve the existing Go module path and private state directory for
  compatibility. Keep local handoffs and unpublished research out of Git.
