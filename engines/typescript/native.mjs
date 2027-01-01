import {mkdirSync, readFileSync, realpathSync, writeFileSync} from "node:fs";
import {dirname, join, relative, resolve} from "node:path";
import {fileURLToPath} from "node:url";
import {API, TypeFlags} from "typescript-7/sync";
import {createFileSystemWithLib} from "typescript-7/fs";
import {NodeFlags, SyntaxKind, getTokenAtPosition} from "typescript-7/ast";
import * as syntax from "typescript-7/ast/is";
import {computeLineStarts, createScanner, isIdentifierText} from "typescript-7/ast/scanner";
import {startServer} from "./lsp.mjs";

const version = "7.1.2";
const platform = join(import.meta.dirname, "node_modules/@typescript", "typescript-" + process.platform + "-" + process.arch);
const compiler = join(platform, "lib/tsc");

function tokens(text) {
    const scanner = createScanner(true, undefined, text);
    const parts = [];
    while (scanner.scan() !== SyntaxKind.EndOfFile) parts.push(scanner.getTokenText());
    return JSON.stringify(parts);
}

function rejectDynamic(project, sources, name, check) {
    const receivers = [];
    function visit(node) {
        if ((syntax.isPropertyAccessExpression(node) && node.name.text === name) ||
            (syntax.isElementAccessExpression(node) &&
             (syntax.isStringLiteral(node.argumentExpression) || syntax.isNoSubstitutionTemplateLiteral(node.argumentExpression)) &&
             node.argumentExpression.text === name)) receivers.push(node.expression);
        node.forEachChild(visit);
    }
    for (const file of sources) visit(project.program.getSourceFile(file));
    if (receivers.length) check(!project.checker.getTypeAtLocation(receivers).some(t => t.flags & TypeFlags.Any), "unsupported");
}

// The API sees only the snapshot and the bundled standard library. The LSP
// gets a disposable copy. Its edits must exactly match the API's references.
export async function nativeRename(input, entry, file, symbol, newName, {select, check, prepareEdits, exportRefs, isTypeDeclaration}) {
    const root = realpathSync(process.env.OMFORM_TS_STAGE);
    const path = name => {
        const p = resolve(root, name);
        check(p.startsWith(root + "/") && !p.includes("\\"), "unauthorized");
        return p;
    };
    for (const dir of [platform, join(import.meta.dirname, "node_modules/typescript-7")]) {
        check(JSON.parse(readFileSync(join(dir, "package.json"))).version === version, "typescript_version");
    }
    const files = new Map(Object.entries(input).map(([f, text]) => [path(f), text]));
    const target = path(file);
    const api = new API({cwd: root, tsserverPath: compiler, runExternalCode: false});
    try {
        const configs = new Set();
        function config(name) {
            check(files.has(name) && name.endsWith(".json") && !name.includes("/node_modules/"), "tsconfig");
            if (configs.has(name)) return;
            configs.add(name);
            const {config: raw, error} = api.parseConfigFileTextToJson(name, files.get(name));
            check(!error && raw && !raw.compilerOptions?.noCheck, "tsconfig");
            check(!raw.references?.length, "project_references");
            // Match tsc --noEmit without changing the user's config.
            if (name === path(entry)) {
                files.set(name, JSON.stringify({...raw, compilerOptions: {...raw.compilerOptions, noEmit: true}}));
            }
            for (const base of [raw.extends ?? []].flat()) {
                check(typeof base === "string" && /^\.{1,2}\//.test(base), "tsconfig");
                const p = resolve(dirname(name), base);
                config(p.endsWith(".json") ? p : p + ".json");
            }
        }
        config(path(entry));

        function inspect(position) {
            const snap = api.createSnapshot({
                openProjects: [path(entry)],
                fileSystem: createFileSystemWithLib([...files]),
            });
            try {
                const [project] = snap.getProjects();
                check(project?.configFileName === path(entry), "tsconfig");
                const {program, parsedCommandLine: cfg} = project;
                check(!cfg.errors.length && !cfg.options.noCheck && (!cfg.options.allowJs || cfg.options.checkJs), "tsconfig");
                const sources = new Set(cfg.fileNames);
                check(sources.has(target), "unauthorized");
                for (const f of sources) check(files.has(f) && !f.includes("/node_modules/"));
                for (const f of program.getSourceFileNames()) {
                    if (!f.endsWith(".d.ts")) check(sources.has(f));
                }
                check(!program.getConfigFileParsingDiagnostics().length && !program.getProgramDiagnostics().length &&
                    !program.getGlobalDiagnostics().length && !program.getSyntacticDiagnostics().length &&
                    !program.getSemanticDiagnostics().length && !program.getDeclarationDiagnostics().length,
                    position !== undefined ? "rename_conflict" : "typescript_diagnostics");
                const source = program.getSourceFile(target);
                const name = position === undefined ? select(source, symbol, syntax, tokens, SyntaxKind, NodeFlags) : getTokenAtPosition(source, position);
                const renameExports = syntax.isFunctionDeclaration(name.parent) || isTypeDeclaration(name.parent, syntax);
                const topLevel = renameExports || syntax.isVariableDeclaration(name.parent);
                if (position !== undefined) {
                    check(syntax.isIdentifier(name) && name.text === newName && name.getStart() === position &&
                        (syntax.isMethodDeclaration(name.parent) || topLevel), "rename_conflict");
                }
                check(project.checker.getSymbolAtLocation(name)?.declarations.length === 1,
                    position === undefined ? "ambiguous_target" : "rename_conflict");

                const groups = project.languageService.getReferencedSymbolsForNode(name, name.getStart());
                if (topLevel) {
                    check(file.endsWith(".ts"), "unsupported");
                    const refs = exportRefs(groups.map(g => g.references.map(r => r.resolve())), name, sources, syntax);
                    return {old: name.text, at: name.getStart(), sources, renameExports, ...refs};
                }
                rejectDynamic(project, sources, name.text, check);
                check(groups.length === 1, "ambiguous_target");
                const hits = groups[0].references.map(ref => {
                    const node = ref.resolve();
                    const f = node.getSourceFile().fileName;
                    check(sources.has(f) && node.getText() === name.text, "unsupported");
                    return {f, at: node.getStart()};
                });
                return {old: name.text, at: name.getStart(), hits, sources};
            } finally {
                snap.dispose();
            }
        }

        const {old, at, hits, sources, bindings, renameExports} = inspect();
        check(isIdentifierText(newName) && old !== newName && newName !== "constructor", "invalid_name");
        for (const [f, text] of files) {
            mkdirSync(dirname(f), {recursive: true});
            writeFileSync(f, text, {flag: "wx"});
        }
        await confirmRename(root, file, files, old, at, newName, hits, check, renameExports);
        const {edits, position, expected} = prepareEdits(files, hits, target, at, old, newName, f => relative(root, f));
        const next = inspect(position);
        check(bindings === next.bindings && next.old === newName && next.hits.every(h => expected.delete(h.f + ":" + h.at)) && !expected.size, "rename_conflict");
        return {old, offset: Buffer.byteLength(input[file].slice(0, at)), edits,
            configs: [...configs].map(f => relative(root, f)), sources: [...sources].map(f => relative(root, f))};
    } finally {
        api.close();
    }
}

async function confirmRename(root, file, files, old, at, newName, hits, check, renameExports) {
    const server = startServer(root, compiler, ["--lsp", "--stdio"], {
        timeout: 10000,
        renameExports,
        // 7.1.2 can report cancellation after acknowledging shutdown and receiving exit.
        allowExit: (code, stderr) => code === 1 && stderr.trim() === "context canceled",
    });
    try {
        const init = await server.request("initialize", {processId: null, rootUri: server.uri(""),
            capabilities: {workspace: {configuration: !!renameExports}, textDocument: {rename: {prepareSupport: true}}}});
        check(init.serverInfo?.version === version, "typescript_version");
        check((init.capabilities.positionEncoding ?? "utf-16") === "utf-16", "unsupported");
        server.notify("initialized", {});
        const text = files.get(join(root, file));
        const textDocument = {uri: server.uri(file)};
        server.notify("textDocument/didOpen", {textDocument: {...textDocument, languageId: "typescript", version: 1, text}});
        const lines = computeLineStarts(text.slice(0, at));
        const position = {line: lines.length - 1, character: at - lines.at(-1)};
        const edit = await server.request("textDocument/rename", {textDocument, position, newName});
        check(edit?.changes && !edit.documentChanges && !server.writes.length, "unsupported");
        const remaining = new Set(hits.map(h => h.f + ":" + h.at));
        for (const [uri, edits] of Object.entries(edit.changes)) {
            const f = fileURLToPath(uri);
            check(files.has(f), "unauthorized");
            const starts = computeLineStarts(files.get(f));
            for (const {range: {start, end}, newText} of edits) {
                check(start.line === end.line && end.character - start.character === old.length &&
                    newText === newName && remaining.delete(f + ":" + (starts[start.line] + start.character)), "unsupported");
            }
        }
        check(!remaining.size, "rename_conflict");
    } finally {
        await server.stop();
    }
}
