import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { pathToFileURL } from "node:url";
import { join } from "node:path";

export function startServer(root, executable, args, { env, onNotification, timeout = 60_000, allowExit, renameExports } = {}) {
  const child = spawn(executable, args, { cwd: root, env });
  const pending = new Map();
  const watchers = new Map();
  const writes = [];
  let buffer = Buffer.alloc(0);
  let stderr = "";
  let failure;
  let nextId = 0;
  function fail(error) {
    failure = error;
    for (const complete of pending.values()) complete({ error: error.message });
  }
  child.once("error", fail);
  child.once("close", (code, signal) => {
    fail(new Error(`Server exited (${code ?? signal})\n${stderr}`));
  });
  child.stderr.setEncoding("utf8").on("data", (chunk) => { stderr += chunk; });
  child.stdin.on("error", fail);

  function send(message) {
    const body = JSON.stringify({ jsonrpc: "2.0", ...message });
    child.stdin.write(`Content-Length: ${Buffer.byteLength(body)}\r\n\r\n${body}`);
  }

  child.stdout.on("data", (chunk) => {
    buffer = Buffer.concat([buffer, chunk]);
    for (;;) {
      const headerEnd = buffer.indexOf("\r\n\r\n");
      if (headerEnd < 0) break;
      const length = Number(/Content-Length:\s*(\d+)/i.exec(buffer.subarray(0, headerEnd).toString())[1]);
      const bodyStart = headerEnd + 4;
      if (buffer.length < bodyStart + length) break;
      const message = JSON.parse(buffer.subarray(bodyStart, bodyStart + length));
      buffer = buffer.subarray(bodyStart + length);
      if (message.method && Object.hasOwn(message, "id")) {
        let result;
        switch (message.method) {
          case "client/registerCapability":
            for (const registration of message.params.registrations) {
              if (registration.method === "workspace/didChangeWatchedFiles") {
                watchers.set(registration.id, registration.registerOptions.watchers);
              }
            }
            result = null;
            break;
          case "client/unregisterCapability":
            for (const registration of message.params.unregisterations) watchers.delete(registration.id);
            result = null;
            break;
          case "window/workDoneProgress/create":
            result = null;
            break;
          case "workspace/workspaceFolders":
            result = [{ uri: uri("."), name: "fixture" }];
            break;
          case "workspace/configuration":
            result = message.params.items.map(item => renameExports && item.section === "js/ts"
              ? { preferences: { useAliasesForRenames: false } } : null);
            break;
          case "workspace/applyEdit":
            writes.push(message.params);
            result = { applied: false };
            break;
        }
        send(result === undefined
          ? { id: message.id, error: { code: -32601, message: "Client method unavailable" } }
          : { id: message.id, result });
      } else if (message.method) {
        onNotification?.(message.method, message.params);
      } else {
        pending.get(message.id)?.(message);
      }
    }
  });

  function request(method, params) {
    if (failure) return Promise.reject(failure);
    return new Promise((fulfill, reject) => {
      const id = ++nextId;
      const timer = setTimeout(() => {
        pending.delete(id);
        reject(new Error(`Timed out requesting ${method}\n${stderr}`));
      }, timeout);
      pending.set(id, (message) => {
        clearTimeout(timer);
        pending.delete(id);
        if (message.error) {
          const error = new Error(`${method}: ${JSON.stringify(message.error)}\n${stderr}`);
          error.code = message.error.code;
          reject(error);
        } else {
          fulfill(message.result);
        }
      });
      send({ id, method, params });
    });
  }

  const uri = (file) => pathToFileURL(join(root, file)).href;
  return {
    request,
    notify: (method, params) => send({ method, params }),
    uri,
    watchers,
    writes,
    async stop() {
      try {
        if (failure) throw failure;
        await request("shutdown");
        const exited = once(child, "close", { signal: AbortSignal.timeout(timeout) });
        send({ method: "exit" });
        const [code, signal] = await exited;
        if (allowExit?.(code, stderr)) return;
        assert.equal(code, 0, `Server exit ${code ?? signal}\n${stderr}`);
      } finally {
        child.kill();
      }
    },
  };
}
