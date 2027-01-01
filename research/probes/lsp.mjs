import assert from "node:assert/strict";
import { readFileSync, realpathSync } from "node:fs";
import { isAbsolute, relative, sep } from "node:path";
import { fileURLToPath } from "node:url";

// The fixtures use UTF-16 positions and existing files only.
export function editedFiles(root, edit) {
  const files = new Map();
  const documents = edit.documentChanges ?? Object.entries(edit.changes).map(
    ([uri, edits]) => ({ textDocument: { uri }, edits }),
  );
  for (const { textDocument, edits } of documents) {
    assert(textDocument, "Unexpected file operation");
    const path = realpathSync(fileURLToPath(textDocument.uri));
    const name = relative(realpathSync(root), path);
    assert(!isAbsolute(name) && !name.split(sep).includes(".."), "Edit outside fixture");
    assert(!files.has(name), "Repeated document in edit");
    let text = readFileSync(path, "utf8");
    const lines = text.split("\n");
    function offset({ line, character }) {
      assert(Number.isInteger(line) && line >= 0 && line < lines.length);
      assert(Number.isInteger(character) && character >= 0 && character <= lines[line].replace(/\r$/, "").length);
      return lines.slice(0, line).reduce((total, part) => total + part.length + 1, character);
    }
    const changes = edits.map(({ range, newText }) => ({
      start: offset(range.start), end: offset(range.end), newText,
    }));
    let boundary = text.length;
    for (const { start, end, newText } of changes.sort((a, b) => a.start - b.start).reverse()) {
      assert(start <= end && end <= boundary && typeof newText === "string", "Invalid or overlapping edits");
      text = text.slice(0, start) + newText + text.slice(end);
      boundary = start;
    }
    files.set(name, text);
  }
  return files;
}

export { startServer } from "../../engines/typescript/lsp.mjs";
