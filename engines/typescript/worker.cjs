"use strict";

let ts;
const path = require("node:path").posix;
const { readFileSync } = require("node:fs");
const root = "/workspace";
const absolute = name => path.resolve(root, name);
const relative = name => path.relative(root, name);
class Refusal extends Error {}
const fail = reason => { throw new Refusal(reason); };
const requireScope = (ok, code = "incomplete_project") => { if (!ok) fail(code); };

// Only the compiler's own standard declarations come from disk.
function project(files, entry) {
    const lib = path.dirname(ts.getDefaultLibFilePath({}));
    const dirs = new Map();
    for (const name of files.keys()) {
        for (let child = name; child !== root; child = path.dirname(child)) {
            requireScope(child.startsWith(root + "/"));
            const parent = path.dirname(child);
            if (!dirs.has(parent)) dirs.set(parent, { files: [], directories: [] });
            const dir = dirs.get(parent);
            if (files.has(child)) dir.files.push(path.basename(child));
            else if (!dir.directories.includes(path.basename(child))) dir.directories.push(path.basename(child));
        }
    }
    const readFile = name => {
        name = absolute(name);
        if (path.dirname(name) === lib && /^lib[.\w-]*\.d\.ts$/.test(path.basename(name))) return ts.sys.readFile(name);
        return files.get(name);
    };
    const host = {
        useCaseSensitiveFileNames: true, readFile,
        fileExists: name => readFile(name) !== undefined,
        directoryExists: name => dirs.has(absolute(name)) || absolute(name) === lib,
        getDirectories: dir => dirs.get(absolute(dir))?.directories ?? [],
        readDirectory: (dir, exts, exclude, include, depth) =>
            ts.matchFiles(dir, exts, exclude, include, true, root, depth,
                p => dirs.get(absolute(p)) ?? { files: [], directories: [] }, p => p),
        onUnRecoverableConfigFileDiagnostic: () => fail("tsconfig"),
        getCurrentDirectory: () => root,
    };
    const configs = new Set();
    function parse(name) {
        const config = ts.getParsedCommandLineOfConfigFile(name, {}, host);
        requireScope(config && !config.errors.length && !config.options.noCheck, "tsconfig");
        for (const file of [name, ...(config.options.configFile.extendedSourceFiles ?? [])]) {
            requireScope(files.has(file) && file.endsWith(".json") && !file.includes("/node_modules/"), "tsconfig");
            const raw = ts.readConfigFile(file, readFile).config;
            for (const base of [raw.extends ?? []].flat()) {
                requireScope(typeof base === "string" && /^\.{1,2}\//.test(base) &&
                    path.resolve(path.dirname(file), base).startsWith(root + "/"), "tsconfig");
            }
            configs.add(relative(file));
        }
        return config;
    }
    const solution = parse(entry);
    let app = solution, library;
    if (solution.projectReferences?.length) {
        requireScope(!solution.fileNames.length && solution.projectReferences.length === 2, "project_references");
        const pair = solution.projectReferences.map(ref => parse(ts.resolveProjectReferencePath(ref)));
        app = pair.find(c => c.projectReferences?.length === 1);
        library = pair.find(c => !c.projectReferences?.length);
        requireScope(app?.options.composite && library?.options.composite &&
            ts.resolveProjectReferencePath(app.projectReferences[0]) === library.options.configFilePath, "project_references");
    }
    const sources = new Set();
    for (const c of library ? [app, library] : [app]) {
        requireScope(c.fileNames.length && (!c.options.allowJs || c.options.checkJs));
        for (const file of c.fileNames) {
            requireScope(files.has(file) && !sources.has(file) && !file.includes("/node_modules/"));
            sources.add(file);
        }
    }
    if (library) {
        for (const file of files.keys()) {
            if (/\.[cm]?[jt]sx?$/i.test(file)) requireScope(sources.has(file));
        }
    }
    function service(config) {
        const ls = ts.createLanguageService({
            ...host, useCaseSensitiveFileNames: () => true,
            getScriptFileNames: () => config.fileNames,
            getScriptVersion: () => "1",
            getScriptSnapshot: name => {
                const text = readFile(name);
                return text === undefined ? undefined : ts.ScriptSnapshot.fromString(text);
            },
            getCompilationSettings: () => config.options,
            getDefaultLibFileName: ts.getDefaultLibFilePath,
            getProjectReferences: () => config.projectReferences,
            getParsedCommandLine: parse,
            useSourceOfProjectReferenceRedirect: () => true,
        });
        const program = ls.getProgram();
        const [first] = ts.getPreEmitDiagnostics(program);
        if (first) fail(first.code === 2354 ? "missing_ts_helper" : "typescript_diagnostics");
        return ls;
    }
    if (library) service(library).dispose();
    const ls = service(app);
    for (const file of sources) requireScope(ls.getProgram().getSourceFile(file));
    for (const file of ls.getProgram().getSourceFiles()) {
        if (!file.isDeclarationFile) requireScope(sources.has(file.fileName));
    }
    return { ls, sources, configs: [...configs] };
}

function tokens(text) {
    const scanner = ts.createScanner(ts.ScriptTarget.Latest, true, ts.LanguageVariant.Standard, text);
    const parts = [];
    while (scanner.scan() !== ts.SyntaxKind.EndOfFileToken) parts.push(scanner.getTokenText());
    return JSON.stringify(parts);
}

function select(source, selector, syntax = ts, tokenize = tokens) {
    const generic = node => node.typeParameters ? "<" + Array.from(node.typeParameters, p => p.name.text).join(",") + ">" : "";
    const matches = [];
    for (const owner of source.statements) {
        if (!syntax.isClassDeclaration(owner) || !owner.name) continue;
        for (const method of owner.members) {
            if (!syntax.isMethodDeclaration(method) || !syntax.isIdentifier(method.name)) continue;
            const params = Array.from(method.parameters, p => (p.dotDotDotToken ? "..." : "") + (p.type?.getText() ?? ""));
            const name = owner.name.text + generic(owner) + "." + method.name.text + generic(method);
            if (tokenize(name + "(" + params.join(",") + ")") === tokenize(selector)) matches.push(method);
        }
    }
    if (!matches.length) fail("symbol_not_found");
    if (matches.length > 1) fail("ambiguous_target");
    const method = matches[0];
    if (!method.body || Array.from(method.parameters).some(p => !p.type) || method.parent.heritageClauses?.length) fail("unsupported");
    return method.name;
}

// An explicit any receiver can hide an old spelling even from a clean rebuild.
function rejectDynamicCalls(program, sources, name) {
    const checker = program.getTypeChecker();
    function visit(node) {
        if ((ts.isPropertyAccessExpression(node) && node.name.text === name ||
            ts.isElementAccessExpression(node) && ts.isStringLiteralLike(node.argumentExpression) &&
            node.argumentExpression.text === name) &&
            checker.getTypeAtLocation(node.expression).flags & ts.TypeFlags.Any)
            fail("unsupported");
        ts.forEachChild(node, visit);
    }
    for (const file of sources) visit(program.getSourceFile(file));
}

// Build the postimage backwards, then translate each binding to its new UTF-16 position.
function prepareEdits(files, hits, target, at, old, newName, relative) {
    const edits = [];
    const expected = new Set();
    const shifts = new Map();
    for (const {f, at} of hits.sort((a, b) => b.at - a.at)) {
        const text = files.get(f);
        requireScope(text.slice(at, at + old.length) === old, "rename_conflict");
        edits.push({file: relative(f), offset: Buffer.byteLength(text.slice(0, at))});
        files.set(f, text.slice(0, at) + newName + text.slice(at + old.length));
    }
    let position;
    for (const {f, at: start} of hits.reverse()) {
        const shift = shifts.get(f) ?? 0;
        if (f === target && start === at) position = start + shift;
        expected.add(f + ":" + (start + shift));
        shifts.set(f, shift + newName.length - old.length);
    }
    requireScope(position !== undefined, "rename_conflict");
    return {edits, position, expected};
}

// Only select bundled compilers. Never require code from the snapshot.
function tsVersion(manifest) {
    try { return JSON.parse(manifest).version; } catch { fail("typescript_version"); }
}

async function rename({ files: input, entry, file, symbol, newName }) {
    const manifest = input["node_modules/typescript/package.json"];
    const version = manifest === undefined ? "6.0.3" : tsVersion(manifest);
    if (version === "7.1.2") {
        const {nativeRename} = await import("./native.mjs");
        return nativeRename(input, entry, file, symbol, newName, select, requireScope, prepareEdits);
    }
    ts = version === "3.9.7" ? require("typescript-3") : require("typescript");
    requireScope(version === ts.version, "typescript_version");
    const files = new Map(Object.entries(input).map(([name, text]) => [absolute(name), text]));
    const {ls, sources, configs} = project(files, absolute(entry));
    const target = absolute(file);
    if (!sources.has(target)) fail("unauthorized");
    const source = ls.getProgram().getSourceFile(target);
    const name = select(source, symbol);
    if (newName === "constructor" || !ts.isIdentifierText(newName, ts.ScriptTarget.Latest) || name.text === newName) fail("invalid_name");
    const checker = ls.getProgram().getTypeChecker();
    const binding = checker.getSymbolAtLocation(name);
    if (binding?.declarations?.length !== 1) fail("ambiguous_target");
    rejectDynamicCalls(ls.getProgram(), sources, name.text);
    const locations = ls.findRenameLocations(target, name.getStart(), false, false, true);
    if (!locations?.length) fail("unsupported");
    const hits = locations.map(({fileName, textSpan, prefixText, suffixText}) => {
        requireScope(sources.has(fileName) && !prefixText && !suffixText && textSpan.length === name.text.length, "unsupported");
        return {f: fileName, at: textSpan.start};
    });
    const {edits, position, expected} = prepareEdits(files, hits, target, name.getStart(), name.text, newName, relative);
    let next;
    try { next = project(files, absolute(entry)).ls; } catch { fail("rename_conflict"); }
    const rebound = next.findRenameLocations(target, position, false, false, true);
    if (!rebound || rebound.some(l => !expected.delete(l.fileName + ":" + l.textSpan.start)) || expected.size)
        fail("rename_conflict");
    return {configs, sources: [...sources].map(relative), old:name.text, offset:Buffer.byteLength(source.text.slice(0,name.getStart())), edits};
}

rename(JSON.parse(readFileSync(0, "utf8"))).then(
    result => process.stdout.write(JSON.stringify(result)),
    error => process.stdout.write(JSON.stringify({reason: error instanceof Refusal ? error.message : "engine_failed"})),
);
