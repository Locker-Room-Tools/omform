import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { editedFiles, startServer } from "./lsp.mjs";

test("both LSP edit forms use original UTF-16 offsets and leave files intact", (t) => {
  const root = mkdtempSync(join(tmpdir(), "lsp-edit-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const path = join(root, "fixture.txt");
  const uri = pathToFileURL(path).href;
  const source = "😀abc\r\nxyz";
  writeFileSync(path, source);
  const edits = [
    { range: { start: { line: 0, character: 2 }, end: { line: 0, character: 3 } }, newText: "long" },
    { range: { start: { line: 0, character: 4 }, end: { line: 1, character: 2 } }, newText: "!" },
  ];
  const expected = new Map([["fixture.txt", "😀longb!z"]]);
  assert.deepEqual(editedFiles(root, { changes: { [uri]: edits } }), expected);
  assert.deepEqual(editedFiles(root, { documentChanges: [{ textDocument: { uri }, edits }] }), expected);
  assert.equal(readFileSync(path, "utf8"), source);
  assert.throws(() => editedFiles(root, { changes: { [uri]: [...edits, edits[0]] } }), /overlapping/);
  assert.throws(() => editedFiles(root, { changes: { [import.meta.url]: edits } }), /outside/);
  assert.throws(() => editedFiles(root, { documentChanges: [{ kind: "delete", uri }] }), /file operation/);
});

test("a server exiting during initialization fails the request promptly", async () => {
  const server = startServer(process.cwd(), process.execPath, ["-e", "process.exit(2)"]);
  await assert.rejects(server.request("initialize", {}), /Server exited \(2\)/);
});

test("the client declines applyEdit and preserves ContentModified for the caller", async () => {
  const server = startServer(process.cwd(), process.execPath, ["-e", `
    function send(message) {
      const body = JSON.stringify({ jsonrpc: "2.0", ...message });
      process.stdout.write("Content-Length: " + Buffer.byteLength(body) + "\\r\\n\\r\\n" + body);
    }
    let input = "";
    process.stdin.on("data", (chunk) => {
      input += chunk;
      if (input.includes('"method":"exit"')) process.exit(0);
      if (input.includes('"method":"shutdown"')) send({ id: 2, result: null });
      else if (input.includes('"applied":false')) send({ id: 1, error: { code: -32801, message: "content modified" } });
      else if (input.includes('"method":"textDocument/rename"')) send({ id: 42, method: "workspace/applyEdit", params: { edit: {} } });
    });
  `], { timeout: 3000 });
  try {
    await assert.rejects(server.request("textDocument/rename", {}), { code: -32801 });
    assert.deepEqual(server.writes, [{ edit: {} }]);
  } finally {
    await server.stop();
  }
});
