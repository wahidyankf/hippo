// Regression tests for the managed CI Node retirement. Each case runs the script against a fixture home that holds fake
// mise and Node executables, so no case touches the real toolchain.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  chmodSync,
  cpSync,
  linkSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  openSync,
  readFileSync,
  readlinkSync,
  realpathSync,
  renameSync,
  rmSync,
  statSync,
  symlinkSync,
  unlinkSync,
  writeFileSync,
} from "node:fs";
import os from "node:os";
import path from "node:path";
import { test } from "node:test";
import { retire } from "./retire-ci-node-npm.mjs";

const SCRIPT = path.join(import.meta.dirname, "retire-ci-node-npm.mjs");
const WRAPPER_BODY = "#!/bin/sh\necho stand-in launcher\n";
const REFUSED = "npm retirement refused: ";
const RETIRED = "bundled npm retired";
// The permission bits and the file type bits together: 0o10000.
const PERMISSION_LIMIT = 4096;
const MODE_EXECUTABLE = 0o755;
const MODE_FILE = 0o644;
const MODE_PRIVATE = 0o700;
const MODE_GROUP_WRITABLE = 0o775;
const MODE_OTHER_WRITABLE = 0o757;
const MODE_WORLD_WRITABLE = 0o777;
const MODE_GROUP_WRITABLE_FILE = 0o664;
const MODE_LOCKED = 0o000;

/**
 * @param {string} target - A path.
 * @returns {import("node:fs").Stats | null} The status without following a link, or null when the path is absent.
 */
function lstatOrNull(target) {
  try {
    return lstatSync(target);
  } catch (error) {
    if (error instanceof Error && "code" in error && error.code === "ENOENT") {
      return null;
    }
    throw error;
  }
}

/**
 * @param {string} target - A path.
 * @returns {boolean} Whether the path exists, without following a final link.
 */
function present(target) {
  return lstatOrNull(target) !== null;
}

/**
 * @param {string} target - A path.
 * @returns {boolean} Whether the path is a symbolic link.
 */
function isLink(target) {
  return lstatOrNull(target)?.isSymbolicLink() === true;
}

/**
 * @param {string} target - A path.
 * @returns {boolean} Whether the path is a regular file.
 */
function isFile(target) {
  return lstatOrNull(target)?.isFile() === true;
}

/**
 * @param {string} target - A path.
 * @returns {boolean} Whether the path is a directory.
 */
function isDir(target) {
  return lstatOrNull(target)?.isDirectory() === true;
}

/**
 * @param {string} text - The text to hash.
 * @returns {string} Its SHA-256 digest in hexadecimal.
 */
function sha256(text) {
  return createHash("sha256").update(text).digest("hex");
}

/**
 * @param {string} target - A path.
 * @returns {number} The permission bits and the file type bits of the path.
 */
function modeOf(target) {
  return statSync(target).mode % PERMISSION_LIMIT;
}

/**
 * @param {import("node:child_process").SpawnSyncReturns<string>} result - A run of the script.
 * @param {string} [message] - The exact refusal, without its prefix; any refusal when omitted.
 */
function refused(result, message) {
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.ok(
    result.stderr.startsWith(REFUSED) && result.stderr.endsWith("\n"),
    result.stderr,
  );
  if (message !== undefined) {
    assert.equal(result.stderr, `${REFUSED}${message}\n`);
  }
}

/** @param {import("node:child_process").SpawnSyncReturns<string>} result - A run of the script. */
function succeeded(result) {
  assert.equal(result.status, 0, result.stderr);
}

/**
 * The environment of a child run: the test process environment without the variables that change how Node or mise
 * read their configuration.
 * @returns {NodeJS.ProcessEnv} The environment.
 */
function isolatedEnvironment() {
  const excluded = new Set([
    "MISE_DATA_DIR",
    "XDG_DATA_HOME",
    "NODE_OPTIONS",
    "NODE_TEST_CONTEXT",
  ]);
  return Object.fromEntries(
    Object.entries(process.env).filter(([key]) => !excluded.has(key)),
  );
}

/**
 * Runs each case as a subtest, in order.
 * @param {import("node:test").TestContext} t - The test that owns the subtests.
 * @param {{ label: string, check: () => void }[]} cases - The subtests.
 */
async function subtests(t, cases) {
  await Promise.all(cases.map(({ label, check }) => t.test(label, check)));
}

/**
 * @param {string} target - A directory to create, with any missing parents.
 * @returns {string} The directory.
 */
function makeDirectory(target) {
  /** @type {string[]} */
  const missing = [];
  for (
    let current = target;
    !present(current);
    current = path.dirname(current)
  ) {
    missing.unshift(current);
  }
  for (const made of missing) {
    mkdirSync(made);
    chmodSync(made, MODE_EXECUTABLE);
  }
  return target;
}

/**
 * @param {string} target - A file to write.
 * @param {string} text - Its contents.
 * @param {number} [mode] - Its mode, set after the write so that the umask cannot widen it.
 */
function writeFixture(target, text, mode = MODE_FILE) {
  writeFileSync(target, text);
  chmodSync(target, mode);
}

class Fixture {
  /** @param {import("node:test").TestContext} t - The test that owns the fixture. */
  constructor(t) {
    this.home = realpathSync(
      mkdtempSync(path.join(os.tmpdir(), "retire-ci-node-npm-")),
    );
    t.after(() => rmSync(this.home, { force: true, recursive: true }));
    this.version = "24.24.0";
    this.config = path.join(this.home, ".mise.toml");
    writeFixture(this.config, `[tools]\nnode = "${this.version}"\n`);
    this.image = path.join(
      this.home,
      ".local/share/mise/installs/node",
      this.version,
    );
    makeDirectory(path.join(this.image, "bin"));
    makeDirectory(path.join(this.image, "lib/node_modules/npm"));
    makeDirectory(path.join(this.home, ".local/share/mise"));
    writeFixture(
      path.join(this.image, "lib/node_modules/npm/package.json"),
      '{"name":"npm"}',
    );
    writeFixture(
      path.join(this.image, "bin/node"),
      "#!/bin/sh\necho v24.24.0\n",
      MODE_EXECUTABLE,
    );
    for (const name of ["npm", "npx"]) {
      symlinkSync(
        `../lib/node_modules/npm/bin/${name}-cli.js`,
        path.join(this.image, "bin", name),
      );
    }
    this.mise = path.join(this.home, "mise");
    this.writeMise();
    /** @type {NodeJS.ProcessEnv} */
    this.env = {
      ...isolatedEnvironment(),
      HOME: this.home,
      PATH: "/usr/bin:/bin",
      TEST_IMAGE: this.image,
    };
  }

  /**
   * @param {{ ls?: string, where?: string, reshim?: string }} [bodies] - Shell bodies for the three mise subcommands.
   */
  writeMise({
    ls = String.raw`printf "%s\n" "$TEST_SELECTION"`,
    where = String.raw`printf "%s\n" "$TEST_IMAGE"`,
    reshim = ":",
  } = {}) {
    writeFixture(
      this.mise,
      `#!/bin/sh\ncase "$1" in\nls) ${ls} ;;\nwhere) ${where} ;;\nreshim) ${reshim} ;;\n*) exit 1 ;;\nesac\n`,
      MODE_EXECUTABLE,
    );
  }

  selection() {
    return {
      active: true,
      install_path: this.image,
      installed: true,
      requested_version: this.version,
      source: { path: this.config, type: "mise.toml" },
      version: this.version,
    };
  }

  shimDir() {
    return path.join(
      path.dirname(path.dirname(path.dirname(this.image))),
      "shims",
    );
  }

  /**
   * @param {unknown} [selection] - The records that mise ls reports; a string is sent as it is.
   * @param {string} [script] - The script to run.
   * @returns {import("node:child_process").SpawnSyncReturns<string>} The result of the run.
   */
  runScript(selection, script = SCRIPT) {
    const records =
      typeof selection === "string"
        ? selection
        : JSON.stringify(selection ?? [this.selection()]);
    return spawnSync(process.execPath, [script, this.mise], {
      cwd: this.home,
      encoding: "utf8",
      env: { ...this.env, TEST_SELECTION: records },
    });
  }

  /**
   * @param {Set<string>} [wrappers] - An allow-list in place of the shipped one.
   * @param {(shim: string) => void} [removeShim] - The shim removal in place of the real one.
   * @param {(target: string, flags: number) => number} [openTarget] - The open of a repair target in place of the
   *   real one.
   * @param {string} [nodeVersion] - The Node version that runs the removal; the running Node when omitted.
   * @returns {string} The success message.
   */
  retireInProcess(wrappers, removeShim, openTarget, nodeVersion) {
    return retire({
      argv: [this.mise],
      cwd: this.home,
      env: { ...this.env, TEST_SELECTION: JSON.stringify([this.selection()]) },
      nodeVersion,
      openTarget,
      removeShim,
      wrappers,
    });
  }

  /** The state a refused run must leave unchanged. */
  assertIntact() {
    assert.equal(isLink(path.join(this.image, "bin/npm")), true);
    assert.equal(isLink(path.join(this.image, "bin/npx")), true);
    assert.equal(isDir(path.join(this.image, "lib/node_modules/npm")), true);
  }

  /** The state a successful run leaves behind. */
  assertRetired() {
    assert.equal(present(path.join(this.image, "bin/npm")), false);
    assert.equal(present(path.join(this.image, "bin/npx")), false);
    assert.equal(present(path.join(this.image, "lib/node_modules/npm")), false);
    assert.equal(
      present(path.join(this.image, ".ci-npm-retirement-pending")),
      false,
    );
    assert.equal(isFile(path.join(this.image, "bin/node")), true);
  }
}

await test("removes the bundled npm and npx, and a second run changes nothing", (t) => {
  const f = new Fixture(t);
  succeeded(f.runScript());
  f.assertRetired();
  succeeded(f.runScript());
});

await test("a repinned Node image is retired and the older image is kept", (t) => {
  const f = new Fixture(t);
  const oldImage = f.image;
  f.version = "24.99.1";
  f.image = path.join(path.dirname(oldImage), f.version);
  cpSync(oldImage, f.image, { recursive: true, verbatimSymlinks: true });
  writeFixture(
    path.join(f.image, "bin/node"),
    `#!/bin/sh\necho v${f.version}\n`,
    MODE_EXECUTABLE,
  );
  writeFixture(f.config, `[tools]\nnode = "${f.version}"\n`);
  f.env.TEST_IMAGE = f.image;
  succeeded(f.runScript());
  f.assertRetired();
  assert.equal(isLink(path.join(oldImage, "bin/npm")), true);
  assert.equal(isDir(path.join(oldImage, "lib/node_modules/npm")), true);
});

await test("the selection must be one exact, active, installed project pin", async (t) => {
  const f = new Fixture(t);
  const selection = f.selection();
  const cases = [
    { input: [], message: "one active Node selection required" },
    {
      input: [selection, selection],
      message: "one active Node selection required",
    },
    {
      input: [{ ...selection, requested_version: "24" }],
      message: "exact installed Node selection required",
    },
    {
      input: [{ ...selection, requested_version: "24", version: "24" }],
      message: "exact installed Node selection required",
    },
    {
      input: [{ ...selection, installed: false }],
      message: "exact installed Node selection required",
    },
    {
      input: [{ ...selection, active: false }],
      message: "exact installed Node selection required",
    },
    {
      input: [
        {
          ...selection,
          source: { path: path.join(f.home, "other.toml"), type: "mise.toml" },
        },
      ],
      message: "unexpected Node selection source",
    },
  ].map(({ input, message }) => ({
    check: () => {
      refused(f.runScript(input), message);
      f.assertIntact();
    },
    label: JSON.stringify(input),
  }));
  await subtests(t, cases);
});

await test("the selected install path must agree with mise where", (t) => {
  const f = new Fixture(t);
  refused(
    f.runScript([{ ...f.selection(), install_path: f.home }]),
    "unexpected Node install path",
  );
  f.assertIntact();
});

await test("stale shims that link to mise are removed without a package", (t) => {
  const f = new Fixture(t);
  succeeded(f.runScript());
  const shims = makeDirectory(f.shimDir());
  for (const name of ["npm", "npx"]) {
    symlinkSync(f.mise, path.join(shims, name));
  }
  succeeded(f.runScript());
  assert.equal(present(path.join(shims, "npm")), false);
  assert.equal(present(path.join(shims, "npx")), false);
});

await test("a foreign shim refuses before any change", (t) => {
  const f = new Fixture(t);
  symlinkSync("/bin/sh", path.join(makeDirectory(f.shimDir()), "npm"));
  refused(f.runScript(), "unexpected mise shim");
  f.assertIntact();
});

await test("a group-writable owned image is repaired", (t) => {
  const f = new Fixture(t);
  chmodSync(f.image, MODE_GROUP_WRITABLE);
  succeeded(f.runScript());
  assert.equal(modeOf(f.image), MODE_EXECUTABLE);
});

await test("an other-writable owned image is repaired", (t) => {
  const f = new Fixture(t);
  chmodSync(f.image, MODE_OTHER_WRITABLE);
  succeeded(f.runScript());
  assert.equal(modeOf(f.image), MODE_EXECUTABLE);
});

await test("a repair target that no one else can write is not opened", (t) => {
  const f = new Fixture(t);
  /** @type {string[]} */
  const opened = [];
  /**
   * @param {string} target - The repair target.
   * @param {number} flags - The open flags.
   * @returns {number} The descriptor.
   */
  const recordOpen = (target, flags) => {
    opened.push(target);
    return openSync(target, flags);
  };
  assert.equal(f.retireInProcess(undefined, undefined, recordOpen), RETIRED);
  assert.equal(opened.includes(f.image), false);
});

await test("a repair target swapped for another object between its check and its open is refused", (t) => {
  const f = new Fixture(t);
  chmodSync(f.image, MODE_GROUP_WRITABLE);
  const checked = statSync(f.image);
  const moved = `${f.image}.moved`;
  /**
   * @param {string} target - The repair target.
   * @param {number} flags - The open flags.
   * @returns {number} The descriptor.
   */
  const swapBeforeOpen = (target, flags) => {
    if (target === f.image) {
      renameSync(f.image, moved);
      makeDirectory(f.image);
      chmodSync(f.image, MODE_GROUP_WRITABLE);
    }
    return openSync(target, flags);
  };
  assert.throws(() => f.retireInProcess(undefined, undefined, swapBeforeOpen), {
    message: "permission repair target changed",
  });
  assert.equal(statSync(moved).ino, checked.ino);
  assert.equal(modeOf(moved), MODE_GROUP_WRITABLE);
  assert.notEqual(statSync(f.image).ino, checked.ino);
  assert.equal(modeOf(f.image), MODE_GROUP_WRITABLE);
});

await test("a repair target whose mode changes between its check and its open is refused unchanged", (t) => {
  const f = new Fixture(t);
  chmodSync(f.image, MODE_GROUP_WRITABLE);
  /**
   * @param {string} target - The repair target.
   * @param {number} flags - The open flags.
   * @returns {number} The descriptor.
   */
  const changeBeforeOpen = (target, flags) => {
    if (target === f.image) {
      chmodSync(f.image, MODE_WORLD_WRITABLE);
    }
    return openSync(target, flags);
  };
  assert.throws(
    () => f.retireInProcess(undefined, undefined, changeBeforeOpen),
    { message: "permission repair target changed" },
  );
  assert.equal(modeOf(f.image), MODE_WORLD_WRITABLE);
});

await test("a foreign launcher refuses before any change", (t) => {
  const f = new Fixture(t);
  unlinkSync(path.join(f.image, "bin/npm"));
  writeFixture(path.join(f.image, "bin/npm"), "foreign", MODE_EXECUTABLE);
  refused(f.runScript(), "unexpected launcher");
  assert.equal(isLink(path.join(f.image, "bin/npx")), true);
});

await test("a regular-file launcher whose digest is listed is retired", (t) => {
  const f = new Fixture(t);
  const launcher = path.join(f.image, "bin/npm");
  unlinkSync(launcher);
  writeFixture(launcher, WRAPPER_BODY, MODE_EXECUTABLE);
  refused(f.runScript(), "unexpected launcher");
  assert.equal(
    isFile(launcher),
    true,
    "the shipped allow-list must not hold this body",
  );
  assert.equal(f.retireInProcess(new Set([sha256(WRAPPER_BODY)])), RETIRED);
  f.assertRetired();
});

await test("a group-writable listed launcher is repaired before it is retired", (t) => {
  const f = new Fixture(t);
  const launcher = path.join(f.image, "bin/npm");
  unlinkSync(launcher);
  writeFixture(launcher, WRAPPER_BODY, MODE_GROUP_WRITABLE);
  assert.equal(f.retireInProcess(new Set([sha256(WRAPPER_BODY)])), RETIRED);
  f.assertRetired();
});

await test("a package manifest that is not an object is refused cleanly", async (t) => {
  const f = new Fixture(t);
  const manifest = path.join(f.image, "lib/node_modules/npm/package.json");
  const cases = ["[]", '"npm"', "1", "null", "{"].map((body) => ({
    check: () => {
      writeFixture(manifest, body);
      refused(f.runScript());
      f.assertIntact();
    },
    label: body,
  }));
  await subtests(t, cases);
});

await test("an image outside the mise data directory is refused", (t) => {
  const f = new Fixture(t);
  f.env.MISE_DATA_DIR = path.join(f.home, "other");
  refused(f.runScript());
  f.assertIntact();
});

await test("a symlinked ancestor of the data directory is supported", (t) => {
  const f = new Fixture(t);
  const alias = path.join(f.home, "ancestor-alias");
  symlinkSync(path.join(f.home, ".local"), alias, "dir");
  f.env.MISE_DATA_DIR = path.join(alias, "share/mise");
  succeeded(f.runScript());
  assert.equal(isLink(path.join(f.image, "bin/npm")), false);
});

await test("a custom MISE_DATA_DIR is supported", (t) => {
  const f = new Fixture(t);
  const dataDir = path.join(f.home, "custom-data");
  renameSync(path.join(f.home, ".local/share/mise"), dataDir);
  f.image = path.join(dataDir, "installs/node", f.version);
  f.env.MISE_DATA_DIR = dataDir;
  f.env.TEST_IMAGE = f.image;
  const shims = makeDirectory(path.join(dataDir, "shims"));
  symlinkSync(f.mise, path.join(shims, "npm"));
  succeeded(f.runScript());
  assert.equal(present(path.join(shims, "npm")), false);
});

await test("a foreign shim that reshim creates is not removed", (t) => {
  const f = new Fixture(t);
  const shims = makeDirectory(f.shimDir());
  f.writeMise({ reshim: 'ln -s /bin/sh "$MISE_SHIMS/npm"' });
  f.env.MISE_SHIMS = shims;
  refused(f.runScript(), "unexpected mise shim");
  assert.equal(readlinkSync(path.join(shims, "npm")), "/bin/sh");
  assert.equal(isDir(path.join(f.image, ".ci-npm-retirement-pending")), true);
});

await test("a shim that reshim recreates for mise is removed", (t) => {
  const f = new Fixture(t);
  const shims = makeDirectory(f.shimDir());
  f.writeMise({ reshim: 'ln -s "$MISE_SHIMS_TARGET" "$MISE_SHIMS/npm"' });
  f.env.MISE_SHIMS = shims;
  f.env.MISE_SHIMS_TARGET = f.mise;
  succeeded(f.runScript());
  assert.equal(present(path.join(shims, "npm")), false);
});

await test("an XDG data directory is supported", (t) => {
  const f = new Fixture(t);
  const dataDir = path.join(f.home, "xdg/mise");
  makeDirectory(path.dirname(dataDir));
  renameSync(path.join(f.home, ".local/share/mise"), dataDir);
  f.image = path.join(dataDir, "installs/node", f.version);
  f.env.XDG_DATA_HOME = path.dirname(dataDir);
  f.env.TEST_IMAGE = f.image;
  succeeded(f.runScript());
  assert.equal(isLink(path.join(f.image, "bin/npm")), false);
});

await test("a failed reshim leaves a marker that the next run retries", (t) => {
  const f = new Fixture(t);
  const marker = path.join(f.image, ".ci-npm-retirement-pending");
  f.writeMise({ reshim: "exit 9" });
  refused(f.runScript());
  assert.equal(isDir(marker), true);
  f.writeMise();
  succeeded(f.runScript());
  assert.equal(present(marker), false);
});

await test("a fresh marker is owner-only 0700 whatever the umask", (t) => {
  const f = new Fixture(t);
  const marker = path.join(f.image, ".ci-npm-retirement-pending");
  f.writeMise({ reshim: "exit 9" });
  const result = spawnSync(
    "/bin/sh",
    [
      "-c",
      'umask 277 && exec "$0" "$1" "$2"',
      process.execPath,
      SCRIPT,
      f.mise,
    ],
    {
      cwd: f.home,
      encoding: "utf8",
      env: { ...f.env, TEST_SELECTION: JSON.stringify([f.selection()]) },
    },
  );
  refused(result);
  assert.equal(modeOf(marker), MODE_PRIVATE);
});

await test("a partial quarantine is recovered", (t) => {
  const f = new Fixture(t);
  const marker = path.join(f.image, ".ci-npm-retirement-pending");
  makeDirectory(marker);
  chmodSync(marker, MODE_PRIVATE);
  renameSync(
    path.join(f.image, "lib/node_modules/npm"),
    path.join(marker, "npm"),
  );
  unlinkSync(path.join(marker, "npm/package.json"));
  succeeded(f.runScript());
  assert.equal(present(marker), false);
});

await test("symlinks inside the removed npm tree are removed without being followed", (t) => {
  const f = new Fixture(t);
  const pkg = path.join(f.image, "lib/node_modules/npm");
  const outsideDir = makeDirectory(path.join(f.home, "outside"));
  const sentinel = path.join(outsideDir, "sentinel");
  writeFixture(sentinel, "outside directory");
  const outsideFile = path.join(f.home, "outside-file");
  writeFixture(outsideFile, "outside file");
  symlinkSync(outsideDir, path.join(pkg, "dir-link"));
  symlinkSync(outsideFile, path.join(pkg, "file-link"));
  succeeded(f.runScript());
  f.assertRetired();
  assert.equal(readFileSync(sentinel, "utf8"), "outside directory");
  assert.equal(readFileSync(outsideFile, "utf8"), "outside file");
});

// The cases below reach the argument, environment, path, and selection checks that the original suite did not reach.

await test("the command line takes exactly one absolute mise path", (t) => {
  const f = new Fixture(t);
  for (const args of [[], ["mise"]]) {
    const result = spawnSync(process.execPath, [SCRIPT, ...args], {
      cwd: f.home,
      encoding: "utf8",
      env: f.env,
    });
    refused(result, "absolute mise executable required");
  }
});

await test("HOME must be set", (t) => {
  const f = new Fixture(t);
  delete f.env.HOME;
  refused(f.runScript(), "'HOME'");
});

await test("a relative home or a parent segment in the data path is refused", (t) => {
  const f = new Fixture(t);
  f.env.HOME = "relative-home";
  refused(f.runScript(), "invalid mise data directory");
  f.env.HOME = f.home;
  f.env.MISE_DATA_DIR = `${f.home}/x/../.local/share/mise`;
  refused(f.runScript(), "invalid mise data directory");
  f.env.MISE_DATA_DIR = "";
  f.env.XDG_DATA_HOME = "/x/../y";
  refused(f.runScript(), "invalid mise data directory");
});

await test("a data directory whose parent does not exist is refused", (t) => {
  const f = new Fixture(t);
  f.env.MISE_DATA_DIR = path.join(f.home, "missing/mise");
  refused(f.runScript());
});

await test("a symlinked shims directory is refused", (t) => {
  const f = new Fixture(t);
  const target = makeDirectory(path.join(f.home, "elsewhere"));
  symlinkSync(target, f.shimDir());
  refused(f.runScript(), "unsafe shims directory");
  f.assertIntact();
});

await test("an unsearchable shims directory is refused", (t) => {
  const f = new Fixture(t);
  const shims = makeDirectory(f.shimDir());
  chmodSync(shims, MODE_LOCKED);
  try {
    refused(f.runScript());
  } finally {
    chmodSync(shims, MODE_EXECUTABLE);
  }
  f.assertIntact();
});

await test("a mise executable that others can write is refused", (t) => {
  const f = new Fixture(t);
  makeDirectory(f.shimDir());
  chmodSync(f.mise, MODE_GROUP_WRITABLE);
  refused(f.runScript(), "unsafe mise executable");
  f.assertIntact();
});

await test("a mise executable that this user cannot run is refused", (t) => {
  const f = new Fixture(t);
  makeDirectory(f.shimDir());
  // Mise answers `where` and then loses its execute bit, so only the shim check sees the change.
  f.writeMise({
    where: String.raw`printf "%s\n" "$TEST_IMAGE"; chmod 644 "$0"`,
  });
  refused(f.runScript(), "unsafe mise executable");
  f.assertIntact();
});

await test("a shim that is not a link is refused", (t) => {
  const f = new Fixture(t);
  writeFixture(path.join(makeDirectory(f.shimDir()), "npx"), "not a link");
  refused(f.runScript(), "unexpected mise shim");
  f.assertIntact();
});

await test("a shim that survives its removal refuses and keeps the marker", (t) => {
  const f = new Fixture(t);
  symlinkSync(f.mise, path.join(makeDirectory(f.shimDir()), "npm"));
  const shim = path.join(f.shimDir(), "npm");
  assert.throws(
    () =>
      f.retireInProcess(undefined, (target) => {
        unlinkSync(target);
        symlinkSync(f.mise, target);
      }),
    { message: "mise shims remain" },
  );
  assert.equal(isLink(shim), true);
  assert.equal(present(path.join(f.image, ".ci-npm-retirement-pending")), true);
});

await test("a shim that dangles is refused", (t) => {
  const f = new Fixture(t);
  symlinkSync(
    path.join(f.home, "missing"),
    path.join(makeDirectory(f.shimDir()), "npm"),
  );
  refused(f.runScript());
  f.assertIntact();
});

await test("a selection source that is relative or unresolvable is refused", (t) => {
  const f = new Fixture(t);
  const selection = f.selection();
  refused(
    f.runScript([
      { ...selection, source: { path: ".mise.toml", type: "mise.toml" } },
    ]),
    "unexpected Node selection source",
  );
  refused(
    f.runScript([
      {
        ...selection,
        source: {
          path: path.join(f.home, "gone/.mise.toml"),
          type: "mise.toml",
        },
      },
    ]),
    "unexpected Node selection source",
  );
});

await test("a source directory that cannot be searched is refused", (t) => {
  const f = new Fixture(t);
  const locked = makeDirectory(path.join(f.home, "locked"));
  writeFixture(path.join(locked, ".mise.toml"), "[tools]\n");
  chmodSync(locked, MODE_LOCKED);
  try {
    refused(
      f.runScript([
        {
          ...f.selection(),
          source: { path: path.join(locked, ".mise.toml"), type: "mise.toml" },
        },
      ]),
    );
  } finally {
    chmodSync(locked, MODE_EXECUTABLE);
  }
  f.assertIntact();
});

await test("a missing project mise configuration is refused", (t) => {
  const f = new Fixture(t);
  unlinkSync(f.config);
  refused(f.runScript());
});

await test("malformed selections are refused", async (t) => {
  const f = new Fixture(t);
  const selection = f.selection();
  const cases = [
    { input: "not json", message: undefined },
    { input: "{}", message: "one active Node selection required" },
    { input: "[1]", message: "one active Node selection required" },
    {
      input: [{ ...selection, version: 24.24 }],
      message: "exact installed Node selection required",
    },
    {
      input: [
        { ...selection, requested_version: "v24.24.0", version: "v24.24.0" },
      ],
      message: "exact installed Node selection required",
    },
    {
      input: [{ ...selection, source: "project" }],
      message: "project mise configuration required",
    },
    {
      input: [{ ...selection, source: { path: f.config, type: "env" } }],
      message: "project mise configuration required",
    },
    {
      input: [{ ...selection, source: { path: 7, type: "mise.toml" } }],
      message: "project mise configuration required",
    },
    {
      input: [{ ...selection, install_path: "relative/node" }],
      message: "unexpected Node install path",
    },
  ].map(({ input, message }) => ({
    check: () => {
      refused(f.runScript(input), message);
      f.assertIntact();
    },
    label: JSON.stringify(input),
  }));
  await subtests(t, cases);
});

await test("a mise command that fails is refused", async (t) => {
  const f = new Fixture(t);
  const cases = [
    { bodies: { ls: "exit 4" }, label: "ls" },
    { bodies: { where: "exit 3" }, label: "where" },
  ].map(({ bodies, label }) => ({
    check: () => {
      f.writeMise(bodies);
      refused(f.runScript());
      f.assertIntact();
    },
    label,
  }));
  await subtests(t, cases);
});

await test("mise where must name the selected image", (t) => {
  const f = new Fixture(t);
  f.env.TEST_IMAGE = f.home;
  refused(f.runScript(), "unexpected Node install path");
  f.assertIntact();
});

await test("a mise where that prints nothing is refused", (t) => {
  const f = new Fixture(t);
  f.env.TEST_IMAGE = "";
  refused(f.runScript(), "unexpected Node install path");
  f.assertIntact();
});

await test("an image that is a file is refused", (t) => {
  const f = new Fixture(t);
  renameSync(f.image, `${f.image}.moved`);
  writeFixture(f.image, "not a directory");
  refused(f.runScript(), "unsafe permission repair target");
});

await test("an unsafe mise data directory is refused", (t) => {
  const f = new Fixture(t);
  chmodSync(path.join(f.home, ".local/share/mise"), MODE_GROUP_WRITABLE);
  refused(f.runScript(), "unsafe directory");
  f.assertIntact();
});

await test("the Node binary must be owned, not writable by others, and report the selected version", async (t) => {
  const f = new Fixture(t);
  const node = path.join(f.image, "bin/node");
  /** Puts back the Node binary that the suite ships, so that each case changes only its own property. */
  const reset = () => {
    rmSync(node, { force: true });
    writeFixture(node, "#!/bin/sh\necho v24.24.0\n", MODE_EXECUTABLE);
  };
  const cases = [
    {
      check: () => {
        reset();
        unlinkSync(node);
        symlinkSync("/bin/sh", node);
        refused(f.runScript(), "unsafe Node binary");
      },
      label: "a symlink",
    },
    {
      check: () => {
        reset();
        chmodSync(node, MODE_GROUP_WRITABLE);
        refused(f.runScript(), "unsafe Node binary");
      },
      label: "a group-writable file",
    },
    {
      check: () => {
        reset();
        writeFixture(node, "#!/bin/sh\necho v9.9.9\n", MODE_EXECUTABLE);
        refused(f.runScript(), "unexpected Node version");
      },
      label: "the wrong version",
    },
  ].map(({ check, label }) => ({
    check: () => {
      check();
      f.assertIntact();
    },
    label,
  }));
  await subtests(t, cases);
});

await test("a marker that is a link, holds foreign content, or has another mode is refused", async (t) => {
  const f = new Fixture(t);
  const marker = path.join(f.image, ".ci-npm-retirement-pending");
  const cases = [
    {
      check: () => {
        symlinkSync(f.home, marker);
        refused(f.runScript(), "unsafe marker");
        unlinkSync(marker);
      },
      label: "a link",
    },
    {
      check: () => {
        makeDirectory(marker);
        chmodSync(marker, MODE_PRIVATE);
        writeFixture(path.join(marker, "extra"), "foreign");
        refused(f.runScript(), "unexpected marker contents");
        rmSync(marker, { force: true, recursive: true });
      },
      label: "foreign content",
    },
    {
      check: () => {
        makeDirectory(marker);
        chmodSync(marker, MODE_EXECUTABLE);
        refused(f.runScript(), "unexpected marker contents");
        rmSync(marker, { force: true, recursive: true });
      },
      label: "another mode",
    },
  ].map(({ check, label }) => ({
    check: () => {
      check();
      f.assertIntact();
    },
    label,
  }));
  await subtests(t, cases);
});

await test("a quarantine that is a link, or a second npm tree beside it, is refused", async (t) => {
  const f = new Fixture(t);
  const marker = path.join(f.image, ".ci-npm-retirement-pending");
  const cases = [
    {
      check: () => {
        makeDirectory(marker);
        chmodSync(marker, MODE_PRIVATE);
        symlinkSync(f.home, path.join(marker, "npm"));
        refused(f.runScript(), "unsafe quarantine");
        rmSync(marker, { force: true, recursive: true });
      },
      label: "a link",
    },
    {
      check: () => {
        makeDirectory(marker);
        chmodSync(marker, MODE_PRIVATE);
        makeDirectory(path.join(marker, "npm"));
        refused(f.runScript(), "duplicate npm tree");
        rmSync(marker, { force: true, recursive: true });
      },
      label: "a duplicate tree",
    },
  ].map(({ check, label }) => ({
    check: () => {
      check();
      f.assertIntact();
    },
    label,
  }));
  await subtests(t, cases);
});

await test("an npm package that is a link, or a package that others can write, is refused", async (t) => {
  const f = new Fixture(t);
  const pkg = path.join(f.image, "lib/node_modules/npm");
  const manifest = path.join(pkg, "package.json");
  const cases = [
    {
      check: () => {
        rmSync(pkg, { force: true, recursive: true });
        symlinkSync(f.home, pkg);
        refused(f.runScript(), "unsafe package");
        unlinkSync(pkg);
        makeDirectory(pkg);
        writeFixture(manifest, '{"name":"npm"}');
      },
      label: "a link",
    },
    {
      check: () => {
        writeFixture(manifest, '{"name":"npm"}', MODE_GROUP_WRITABLE_FILE);
        refused(f.runScript(), "unexpected npm package");
        writeFixture(manifest, '{"name":"npm"}');
      },
      label: "a manifest that others can write",
    },
    {
      check: () => {
        chmodSync(pkg, MODE_GROUP_WRITABLE);
        refused(f.runScript(), "unsafe directory");
        chmodSync(pkg, MODE_EXECUTABLE);
      },
      label: "a directory that others can write",
    },
  ].map(({ check, label }) => ({
    check: () => {
      check();
      f.assertIntact();
    },
    label,
  }));
  await subtests(t, cases);
});

await test("a launcher link to another target, or a launcher that is not an npm wrapper, is refused", async (t) => {
  const f = new Fixture(t);
  const npm = path.join(f.image, "bin/npm");
  const npx = path.join(f.image, "bin/npx");
  const bin = path.join(f.image, "bin");
  const cases = [
    {
      check: () => {
        unlinkSync(npm);
        symlinkSync("../lib/node_modules/npm/bin/npx-cli.js", npm);
        refused(f.runScript(), "unexpected launcher link");
        unlinkSync(npm);
        symlinkSync("../lib/node_modules/npm/bin/npm-cli.js", npm);
      },
      label: "a link to another target",
    },
    {
      check: () => {
        unlinkSync(npx);
        writeFixture(npx, WRAPPER_BODY, MODE_EXECUTABLE);
        refused(f.runScript(), "unexpected launcher");
        unlinkSync(npx);
        symlinkSync("../lib/node_modules/npm/bin/npx-cli.js", npx);
      },
      label: "a regular npx",
    },
    {
      check: () => {
        unlinkSync(npm);
        writeFixture(npm, WRAPPER_BODY, MODE_EXECUTABLE);
        linkSync(npm, path.join(f.home, "second-name"));
        refused(f.runScript(), "unexpected launcher");
        unlinkSync(path.join(f.home, "second-name"));
        unlinkSync(npm);
        symlinkSync("../lib/node_modules/npm/bin/npm-cli.js", npm);
      },
      label: "a regular npm with a second name",
    },
    {
      check: () => {
        chmodSync(bin, MODE_GROUP_WRITABLE);
        refused(f.runScript(), "unsafe directory");
        chmodSync(bin, MODE_EXECUTABLE);
      },
      label: "a bin directory that others can write",
    },
  ].map(({ check, label }) => ({
    check: () => {
      check();
      f.assertIntact();
    },
    label,
  }));
  await subtests(t, cases);
});

await test("an unexpected Node major refuses before any removal", async (t) => {
  const f = new Fixture(t);
  const cases = ["22.22.0", "25.0.0", "v24.24.0", "not a version"].map(
    (version) => ({
      check: () => {
        assert.throws(
          () => f.retireInProcess(undefined, undefined, undefined, version),
          { message: "unexpected Node major for recursive removal" },
        );
        f.assertIntact();
        assert.equal(
          present(path.join(f.image, ".ci-npm-retirement-pending")),
          false,
        );
      },
      label: version,
    }),
  );
  await subtests(t, cases);
});

await test("the audited Node major retires the bundled npm at any minor and patch", (t) => {
  const f = new Fixture(t);
  assert.equal(
    f.retireInProcess(undefined, undefined, undefined, "24.0.1"),
    RETIRED,
  );
  f.assertRetired();
});
