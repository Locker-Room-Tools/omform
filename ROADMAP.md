# Roadmap

Milestones describe outcomes independently of release numbers.

## Milestones

| Milestone | What closes it | State |
| --- | --- | --- |
| M0 · Feasibility | Six engine probes establish which edits can be computed headlessly and where guarantees differ. | Done |
| M1 · Execution contract | Define valid inputs, explicit refusals, evidence for a write and recovery boundaries for one controlled fixture. | Done |
| M2 · First refactoring | A client renames a C# method across projects through MCP and undoes it on a disposable copy. | Done |
| M3 · Safe writes | Demonstrate writer coordination, durable Undo and recovery for supported user worktrees. | Done |
| M4 · Agent value | Measure correctness, turns, time and cost per correct task against existing tools. | Closed · limited evidence |
| M4 follow-up · Target selection | Determine whether Sifilis reduces wrong edits or missed callers when names repeat. | Closed |
| M6 · Second language | Execute Rename on a referenced JS/TS project with the same API and write guarantees. | Done |
| M5 · Second operation | Verify a second refactoring including runtime behavior on a representative case. | Done |
| M7 · Agent experience and value | Decide which workflows merit investment using completed agent tasks and measured overhead. | Done |
| M8 · Execution performance | Reduce the measured bottleneck without relaxing binding or write checks. | Done |
| M9 · Refactoring coverage | Address a repeated reason for manual repairs or fallback to shell. | Done |
| M10 · Distribution and real usage | Install and use a named, packaged release in an independent checkout. | Done · local RC |
| M11 · Everyday use | Upgrade from M10 and check ordinary project workflows. | Done · limited compatibility |
| M12 · Scriptable refactoring | Decide whether agents can compose safe CLI operations from help alone. | Closed · initial study |
| M13 · Language integration | Measure host changes for a third Rename adapter. | Closed · fixed Go snapshot |
| M14 · Distributed changes | Pass an existing token through a selected C# call chain and undo all edits together. | Closed · local prototype |
| M15 · Real-world compatibility | Verify first use on upstream checkouts with their original project files. | Done · prepared projects |
| M16 · Dogfooding | Complete an installed cross-project edit on a working codebase and rehearse the private/public split locally. | Done · local rehearsal |
| M17 · Public distribution | Review source history, CI, dependency notices and signing. Rehearse clean installation, upgrade and rollback before publication. | Closed · local rehearsal |
| M18 · Go support | Rename a method across packages in a Go module through CLI and MCP and undo after restart. | Done · local candidate |
| M19 · Self-hosted dogfooding | Use Omform in its own development and record manual repairs and refusals. | Done |
| M20 · Compatibility | Preserve Go formatting through Undo and rename a shared C# method across target frameworks. | Done · local candidate |
| M21 · Rename coverage | Rename a defined type or package function across a Go module using the existing Rename tool. | Done · local candidate |
| M22 · Go build coverage | Rename across default and integration builds with a single Undo. | Done · local candidate |
| M23 · Go Change Signature | Evaluate adding a parameter with different arguments at production and test callers. | Closed · discovery only |
| M23.1 · Go parameter addition | Append a required Go parameter with a shared argument or explicit diagnostics. | Done · local candidate |
| M24 · C# and TypeScript Rename | Decide where type Rename removes repeated manual edits in a real consumer task. | Closed · discovery only |
| M24.1 · C# class Rename | Rename a top-level class and its callers in one operation without moving files. | Done · local candidate |
| M25 · Move Symbol | Compare a cross-namespace move against normal agent tools. | Closed · deferred |
| M26 · C# session continuity | Decide whether two dependent edits can share a prepared MCP connection safely. | Closed · discovery only |
| M26.1 · Prepared C# edits | Apply dependent edits in one verified restore-only MCP session and undo the latest edit. | Done · local candidate |
| M27 · Agent workflow | Compare a fresh agent using the installed guide with ordinary tools on a real change. | Closed · paired comparison |
| M28 · Public preview readiness | Verify clean installation, language limits and recovery from the public export. | Done · local rehearsal |
| M29 · Public source preview | Build from source and verify a first refactoring and Undo. | Done |
| M29.1 · Public development workflow | Document ticket and PR workflows and introduce Omform artwork. | Done |
| M30 · Native TypeScript feasibility | Verify method Rename with the native compiler on a real project. | Done |
| M30.1 · Native TypeScript Rename | Rename a method and undo it through CLI and MCP in one TypeScript 7.1.2 project. | Done |
| M31 · TypeScript function feasibility | Verify compiler edits across named imports, re-exports and aliases. | Done |
| M31.1 · TypeScript function Rename | Rename an exported function and undo it through CLI and MCP in one supported project. | Done |
| M32 · TypeScript const feasibility | Verify binding selection, alias preservation and recursive calls. | Done |
| M32.1 · TypeScript const Rename | Rename an exported arrow or named function expression through CLI and MCP. | Done |
| M33 · TypeScript type feasibility | Verify generic references and type-only consumers on both compilers. | Done |
| M33.1 · TypeScript interface and alias Rename | Rename an exported interface or type alias through CLI and MCP with restart Undo. | Verified locally |

## Following milestones

| Milestone | Outcome |
| --- | --- |
| Pending review | Revisit TypeScript class Rename and the Go library. |
