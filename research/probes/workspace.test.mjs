import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import {
  linkSync, mkdirSync, mkdtempSync, realpathSync, renameSync, rmSync,
  statSync, symlinkSync, writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

function sandbox(t) {
  const root = mkdtempSync(join(tmpdir(), "sifilis-workspace-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  return realpathSync(root);
}

function identity(path) {
  const { dev, ino } = statSync(path, { bigint: true });
  return [dev, ino];
}

test("one Git repository can have independent checkouts at the same commit", t => {
  const root = sandbox(t);
  const main = join(root, "main");
  const linked = join(root, "second checkout");
  const nested = join(main, "src");
  const env = { PATH: process.env.PATH, HOME: root, GIT_CONFIG_NOSYSTEM: "1", GIT_CEILING_DIRECTORIES: root };
  function git(cwd, ...args) {
    return execFileSync("git", args, { cwd, env, encoding: "utf8" }).trimEnd();
  }
  const top = path => git(path, "rev-parse", "--show-toplevel");
  const common = path => git(path, "rev-parse", "--path-format=absolute", "--git-common-dir");

  git(root, "init", "-q", main);
  git(main, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
    "commit", "-q", "--allow-empty", "-m", "Fixture");
  git(main, "worktree", "add", "-q", "--detach", linked, "HEAD");
  assert.equal(git(main, "rev-parse", "HEAD"), git(linked, "rev-parse", "HEAD"));
  assert.equal(common(main), common(linked));
  assert.notEqual(git(main, "rev-parse", "--absolute-git-dir"), git(linked, "rev-parse", "--absolute-git-dir"));
  assert.notDeepEqual(identity(top(main)), identity(top(linked)));

  mkdirSync(nested);
  assert.equal(top(nested), main);
  git(nested, "init", "-q");
  assert.equal(top(nested), nested);
});

test("a path can alias another object or be rebound to a different directory", {
  skip: process.platform === "win32",
}, t => {
  const root = sandbox(t);
  const project = join(root, "project");
  const alias = join(root, "alias");
  mkdirSync(project);
  symlinkSync(project, alias);
  assert.equal(realpathSync(alias), project);
  assert.deepEqual(identity(alias), identity(project));

  const source = join(project, "source");
  const other = join(root, "other");
  writeFileSync(source, "original");
  linkSync(source, other);
  assert.notEqual(realpathSync(source), realpathSync(other));
  assert.deepEqual(identity(source), identity(other));
  assert.equal(statSync(source).nlink, 2);

  const before = identity(project);
  renameSync(project, join(root, "previous"));
  mkdirSync(project);
  assert.equal(realpathSync(alias), project);
  assert.notDeepEqual(identity(alias), before);
});
