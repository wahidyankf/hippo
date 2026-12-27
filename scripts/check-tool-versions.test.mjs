// Regression tests for the tool-versions gate. Each case runs the checker in a sandbox whose PATH holds only fake
// python3, jq, and uv executables, so the versions the checker reads are the ones a case sets.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  mkdirSync,
  mkdtempSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import os from "node:os";
import path from "node:path";
import { test } from "node:test";

const SCRIPT = path.join(import.meta.dirname, "check-tool-versions.mjs");
const PINS = `min_version = "2026.12.6"

[tools]
jq = "1.8.2"
node = "24.24.0"
pnpm = "12.29.0"
python = "3.14.11"
uv = "0.13.15"
`;
const REPORTS = {
  jq: "jq-1.8.2",
  python3: "Python 3.14.11",
  uv: "uv 0.13.15 (x86_64-unknown-linux-gnu)",
};
const MODE_EXECUTABLE = 0o755;
const STATUS_EXIT_TWO = 2;
const PROBLEM_COUNT = 3;

class Sandbox {
  /** @param {import("node:test").TestContext} t - The test that owns the sandbox. */
  constructor(t) {
    this.dir = mkdtempSync(path.join(os.tmpdir(), "check-tool-versions-"));
    t.after(() => rmSync(this.dir, { force: true, recursive: true }));
    this.bin = path.join(this.dir, "bin");
    mkdirSync(this.bin);
    this.project = path.join(this.dir, "project");
    mkdirSync(this.project);
    this.writePins(PINS);
  }

  /** @param {string} text - The new contents of .mise.toml. */
  writePins(text) {
    writeFileSync(path.join(this.project, ".mise.toml"), text);
  }

  /**
   * A fake command that prints one line and exits with the status.
   * @param {string} name - The command name.
   * @param {string} line - The text it prints; it must hold no single quote.
   * @param {number} [status] - The exit status.
   */
  fake(name, line, status = 0) {
    const script = path.join(this.bin, name);
    writeFileSync(
      script,
      `#!/bin/sh\nprintf '%s\\n' '${line}'\nexit ${status}\n`,
    );
    chmodSync(script, MODE_EXECUTABLE);
  }

  /** Fake commands for every tool, each reporting the pinned version. */
  allMatching() {
    for (const [name, line] of Object.entries(REPORTS)) {
      this.fake(name, line);
    }
  }

  run() {
    return spawnSync(process.execPath, [SCRIPT], {
      cwd: this.project,
      encoding: "utf8",
      env: { PATH: this.bin },
    });
  }
}

/**
 * @param {import("node:child_process").SpawnSyncReturns<string>} result - A run of the checker.
 * @param {string} message - Text that the standard error must contain.
 */
function failsWith(result, message) {
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.ok(result.stderr.includes(message), result.stderr);
}

await test("the versions that python3, jq, and uv report match the pins", (t) => {
  const sandbox = new Sandbox(t);
  sandbox.allMatching();
  const result = sandbox.run();
  assert.equal(result.status, 0, result.stderr);
  assert.equal(
    result.stdout,
    "tool versions match .mise.toml: python 3.14.11, jq 1.8.2, uv 0.13.15\n",
  );
});

await test("a seeded wrong Python version fails", (t) => {
  const sandbox = new Sandbox(t);
  sandbox.allMatching();
  sandbox.fake("python3", "Python 3.14.4");
  failsWith(
    sandbox.run(),
    "python3 reports 3.14.4, but .mise.toml pins python 3.14.11",
  );
});

await test("a wrong jq version fails", (t) => {
  const sandbox = new Sandbox(t);
  sandbox.allMatching();
  sandbox.fake("jq", "jq-1.8.1");
  failsWith(sandbox.run(), "jq reports 1.8.1, but .mise.toml pins jq 1.8.2");
});

await test("a wrong uv version fails", (t) => {
  const sandbox = new Sandbox(t);
  sandbox.allMatching();
  sandbox.fake("uv", "uv 0.13.1 (x86_64-unknown-linux-gnu)");
  failsWith(sandbox.run(), "uv reports 0.13.1, but .mise.toml pins uv 0.13.15");
});

await test("every mismatch is reported in one run", (t) => {
  const sandbox = new Sandbox(t);
  sandbox.fake("python3", "Python 3.14.4");
  sandbox.fake("jq", "jq-1.8.1");
  sandbox.fake("uv", "uv 0.13.1");
  const result = sandbox.run();
  assert.equal(result.status, 1);
  assert.equal(
    result.stderr.trim().split("\n").length,
    PROBLEM_COUNT,
    result.stderr,
  );
});

await test("a missing tool fails", (t) => {
  const sandbox = new Sandbox(t);
  sandbox.fake("python3", REPORTS.python3);
  sandbox.fake("uv", REPORTS.uv);
  failsWith(sandbox.run(), "jq is not available");
});

await test("a tool whose version command exits nonzero fails", (t) => {
  const sandbox = new Sandbox(t);
  sandbox.allMatching();
  sandbox.fake("uv", "uv 0.13.15", STATUS_EXIT_TWO);
  failsWith(sandbox.run(), `uv --version exited ${STATUS_EXIT_TWO}`);
});

await test("an unrecognised version line fails", (t) => {
  const sandbox = new Sandbox(t);
  sandbox.allMatching();
  sandbox.fake("jq", "jq version 1.8.2");
  failsWith(
    sandbox.run(),
    "jq --version printed an unrecognised version: jq version 1.8.2",
  );
});

await test("a missing pin fails", (t) => {
  const sandbox = new Sandbox(t);
  sandbox.allMatching();
  sandbox.writePins(PINS.replace('uv = "0.13.15"\n', ""));
  failsWith(sandbox.run(), ".mise.toml does not pin uv");
});

await test("a missing .mise.toml fails", (t) => {
  const sandbox = new Sandbox(t);
  sandbox.allMatching();
  rmSync(path.join(sandbox.project, ".mise.toml"));
  failsWith(sandbox.run(), "cannot read .mise.toml");
});

await test("a [tools] line that is not a plain pin fails", (t) => {
  const sandbox = new Sandbox(t);
  sandbox.allMatching();
  sandbox.writePins(
    PINS.replace('uv = "0.13.15"', 'uv = { version = "0.13.15" }'),
  );
  failsWith(sandbox.run(), ".mise.toml:8 is not an exact tool pin");
});

await test("a tool pinned twice fails", (t) => {
  const sandbox = new Sandbox(t);
  sandbox.allMatching();
  sandbox.writePins(
    PINS.replace('uv = "0.13.15"', 'uv = "0.13.15"\nuv = "0.13.15"'),
  );
  failsWith(sandbox.run(), ".mise.toml pins uv twice");
});

await test("the reader takes pins from [tools] only, and skips comments, other tables, and top-level keys", (t) => {
  const sandbox = new Sandbox(t);
  sandbox.allMatching();
  sandbox.writePins(`# A comment before the tables.
min_version = "2026.12.6"

  [settings]
python = "9.9.9"

[tools] # the pins
  # a comment inside the table
  jq = "1.8.2"
  node = "24.24.0" # a trailing comment
  pnpm = "12.29.0"
  python = "3.14.11"
  uv = "0.13.15"

[tools.extra]
python = "9.9.9"
`);
  const result = sandbox.run();
  assert.equal(result.status, 0, result.stderr);
});
