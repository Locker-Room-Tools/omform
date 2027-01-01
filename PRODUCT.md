# Omform

A coding agent should be able to change a declaration and its callers in
one request, even when those callers span projects. The agent supplies
the target and intent. Omform selects a capable language engine, checks
the proposed edits and reports what happened to the files.

## What comes first

1. **Correct changes.** Edit the intended symbol in the selected scope.
   Preserve unrelated code and existing local edits. Refuse work when the
   engine cannot establish scope or the inputs have changed.
2. **Predictable tools.** Give each change one meaning. Report invalid
   arguments, unavailable capabilities and ambiguous targets explicitly.
   Keep engine selection, scheduling and response packing inside the host.
3. **Recoverable writes.** Let the agent undo the latest successful change
   in the worktree. When the outcome is uncertain, preserve recovery data
   and block further writes there until reconciliation.
4. **Less agent work.** Keep successful replies small as the caller count
   grows. Measure total turns, time and context per correct change,
   including verification and repairs.

The M10 candidate used the working name
`sifilis`. Omform preserves its worktree identity,
exclusive lock, Undo history and pending recovery state.

A script should be able to request the same operations as an MCP client.
Keep target validation, writes and recovery in the shared application.
For a known sequence, measure whether the agent can submit all edits
in one round trip. Track completion time, waits and corrections separately.
Include independent edits and edits that depend on earlier results.
Require visible per-step receipts and stop on failure. Evaluate help
first and test guidance against observed composition problems.

## Boundaries

Target discovery, navigation and general diagnostics belong to the agent's
existing tools. A client can supply a file and method signature without
Synapse or an open IDE. A successful edit confirms the resulting bytes. The client
still needs to verify the program's behavior.

## When to expand

Choose the next operation or language from a real task where the current
tools fall short. Require an engine that can demonstrate the necessary
scope, a successful example and a refusal that protects the user's files.
For signature changes, check argument evaluation order and overload binding.
Early engine probes found behavior changes in
patches that still compiled or ran.

Compare agents on the same task with and without Omform. Count failed
attempts and manual repairs when deciding whether the benefit warrants
maintaining a new integration.
