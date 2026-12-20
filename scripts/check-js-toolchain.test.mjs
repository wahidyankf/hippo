import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import {
  copyFileSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  writeFileSync,
  mkdirSync,
} from "node:fs";
import os from "node:os";
import path from "node:path";
import { test } from "node:test";

const ARCHIVE_BUFFER_BYTES = 134_217_728;
const root = path.resolve(import.meta.dirname, "..");

/** @param {string} fixture
 * @param {NodeJS.ProcessEnv} env
 */
function assertFixture(fixture, env) {
  assert.equal(env.GIT_WORK_TREE, undefined);
  const discoveryEnv = { ...env };
  delete discoveryEnv.GIT_DIR;
  const top = execFileSync("git", ["rev-parse", "--show-toplevel"], {
    cwd: fixture,
    encoding: "utf8",
    env: discoveryEnv,
  }).trim();
  assert.equal(realpathSync(top), realpathSync(fixture));
  const gitDir = execFileSync("git", ["rev-parse", "--absolute-git-dir"], {
    cwd: fixture,
    encoding: "utf8",
    env,
  }).trim();
  assert.equal(realpathSync(gitDir), realpathSync(path.join(fixture, ".git")));
}

await test("the toolchain checker accepts supported headings and rejects class f", () => {
  const fixture = mkdtempSync(path.join(os.tmpdir(), "toolchain-test-"));
  const templates = path.join(fixture, "empty-templates");
  mkdirSync(templates);
  const env = Object.fromEntries(
    Object.entries(process.env).filter(([key]) => !key.startsWith("GIT_")),
  );
  Object.assign(env, {
    GIT_CEILING_DIRECTORIES: path.dirname(fixture),
    GIT_CONFIG_GLOBAL: os.devNull,
    GIT_CONFIG_SYSTEM: os.devNull,
    GIT_DIR: path.join(fixture, ".git"),
  });
  try {
    const archiveEnv = { ...env };
    delete archiveEnv.GIT_DIR;
    delete archiveEnv.GIT_CEILING_DIRECTORIES;
    const archive = execFileSync("git", ["archive", "HEAD"], {
      cwd: root,
      env: archiveEnv,
      maxBuffer: ARCHIVE_BUFFER_BYTES,
    });
    execFileSync("tar", ["-xf", "-", "-C", fixture], { input: archive });
    copyFileSync(
      path.join(root, "scripts/check-js-toolchain.mjs"),
      path.join(fixture, "scripts/check-js-toolchain.mjs"),
    );
    execFileSync(
      "git",
      ["init", "--quiet", `--template=${templates}`, fixture],
      { env },
    );
    const other = mkdtempSync(path.join(os.tmpdir(), "toolchain-other-"));
    try {
      const otherEnv = { ...env, GIT_DIR: path.join(other, ".git") };
      execFileSync(
        "git",
        ["init", "--quiet", `--template=${templates}`, other],
        { env: otherEnv },
      );
      assert.throws(() => assertFixture(fixture, otherEnv));
    } finally {
      rmSync(other, { force: true, recursive: true });
    }
    assertFixture(fixture, env);
    execFileSync("git", ["add", "-A"], { cwd: fixture, env });
    const config = path.join(fixture, ".oxlintrc.json");
    const original = readFileSync(config, "utf8");
    for (const [letter, expected] of [
      ["a", 0],
      ["e", 0],
      ["f", 1],
    ]) {
      writeFileSync(config, `// (${letter}) regression fixture\n${original}`);
      const run = spawnSync(
        process.execPath,
        ["scripts/check-js-toolchain.mjs"],
        {
          cwd: fixture,
          encoding: "utf8",
          env,
        },
      );
      assert.equal(run.status, expected, run.stderr);
      if (letter === "f") {
        assert.match(run.stderr, /heading that is not one of the classes/u);
      }
    }
  } finally {
    rmSync(fixture, { force: true, recursive: true });
  }
});
