package operationwire

import "strings"

// Refusal preserves public reason categories. Never forward compiler output.
func Refusal(code string) Receipt {
	reason := code
	var message string
	switch code {
	case "excluded_go_reference":
		reason = "incomplete_project"
		message = "A Go file outside the checked builds may reference this symbol. Check build tags and platform-specific callers before editing."
	case "missing_go_tools":
		reason = "engine_failed"
		message = "Put go and gopls on PATH for the Omform process."
	case "unsupported_go_layout":
		reason = "unsupported"
		message = "Select a single root Go module without go.work, nested modules, vendor directories or local replacements."
	case "prepared_snapshot_changed":
		reason = "stale"
		message = "The prepared C# session cannot continue safely. Check the worktree and restart with the original --restore-from or --build-from option. Undo needs no feed."
	case "missing_restore_assets":
		reason = "incomplete_project"
		message = "NuGet assets are missing in the private copy. For a trusted solution, restart with --restore-from and an absolute local package directory."
	case "build_failed":
		reason = "incomplete_project"
		message = "Private Debug build failed. Verify dotnet build on a trusted clean copy."
	case "restore_failed":
		reason = "incomplete_project"
		message = "Private restore failed. Verify the selected solution and all required versions in the local NuGet feed."
	case "stale_restore_assets":
		reason = "incomplete_project"
		message = "Restore evidence does not match the project or package directory. Check custom restore paths and prepare a fresh session."
	case "visual_studio_import":
		reason = "incomplete_project"
		message = "MSBuild could not load a Visual Studio component import (MSB4278). Verify the required build components with dotnet build on a trusted copy."
	case "missing_msbuild_import":
		reason = "incomplete_project"
		message = "MSBuild could not resolve an import (MSB4019). Check the imported props or targets in the selected build environment."
	case "multiple_project_contexts":
		reason = "incomplete_project"
		message = "Could not match every target framework to a unique project output. Check target frameworks and output paths."
	case "unsupported_mjs", "unsupported_cjs", "unsupported_mts", "unsupported_cts", "unsupported_tsx", "unsupported_jsx", "unsupported_ts", "unsupported_js", "unsupported_json":
		reason = "unsupported"
		ext := strings.TrimPrefix(code, "unsupported_")
		code = "unsupported_source_extension"
		message = "Unsupported ." + ext + " extension or casing. Use a tool that covers every source in this checkout. Omform accepts lowercase .ts and .js sources."
	case "typescript_version":
		reason = "incomplete_project"
		message = "Check node_modules/typescript/package.json. The installed version must match bundled TypeScript 3.9.7, 6.0.3 or 7.1.2."
	case "tsconfig":
		reason = "incomplete_project"
		message = "Check tsconfig.json and its base configs. Use relative extends paths inside the checkout and enable type checking."
	case "project_references":
		reason = "incomplete_project"
		message = "Check project references. Use one project. Only TypeScript 3 and 6 also support an empty root referencing a composite library and its consumer."
	case "missing_ts_helper":
		reason = "incomplete_project"
		message = "TypeScript cannot resolve an imported helper (TS2354). Prepare the project's tslib dependency in the checkout."
	case "typescript_diagnostics":
		reason = "incomplete_project"
		message = "TypeScript reported diagnostics. Run the matching tsc with --noEmit -p tsconfig.json and resolve the first error."
	case "incomplete_project":
		message = "Verify the selected entry, its references and dependencies in a clean build of a trusted copy."
	case "symbol_not_found":
		message = "Check the declaration file and current Owner.method(types) spelling, including generics and modifiers. Use type Name for a top-level C# class, Go defined type, or exported TypeScript interface or type alias and Func(types) for a Go function or named TypeScript export such as find<T>(T). Check any referenced parameter names."
	case "ambiguous_target":
		message = "The selector is not unique. Check the declaration file, overload types and project membership. Retry only with a unique target."
	case "invalid_name":
		message = "Choose a different valid identifier for the selected language."
	case "incompatible_file_group":
		message = "Source and staged file groups differ. Use a worktree and state directory with matching group ownership."
	}
	r := Receipt{"status": "failed", "reason": reason}
	if code != reason {
		r["blocker"] = code
	}
	if message != "" {
		r["message"] = message
	}
	return r
}
