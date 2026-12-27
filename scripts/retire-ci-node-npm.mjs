#!/usr/bin/env node
// Retires the bundled npm from the selected mise-managed CI Node image before the frozen install. This is the Node port
// of the Python helper it replaces: the arguments, exit statuses, messages, refusals, and recovery are the same.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  accessSync,
  chmodSync,
  closeSync,
  constants,
  fchmodSync,
  fstatSync,
  lstatSync,
  mkdirSync,
  openSync,
  readdirSync,
  readFileSync,
  readlinkSync,
  realpathSync,
  renameSync,
  rmdirSync,
  rmSync,
  statSync,
  unlinkSync,
} from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

/** The SHA-256 digests of the launcher wrappers that an earlier install of npm left behind. */
export const WRAPPERS = new Set([
  "b5b9e4ea55578d78472243a8c65cf0d27264a226d4596ea7203379b42a167192",
  "0a6f43cb58b81269aad0d3eff77f68b5d06ea7c241c199a63bee8b0dd337effc",
]);

const SEMVER = /^(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)$/u;
const MARKER_NAME = ".ci-npm-retirement-pending";
const NPM_COMMANDS = ["npm", "npx"];
const RESHIM_TIMEOUT_MS = 60_000;
// The removal below relies on how Node 24 unlinks each entry of a tree without following a link. Only that major removes.
const RECURSIVE_REMOVAL_NODE_MAJOR = 24;
const RETIRED = "bundled npm retired";
const PRIVATE_DIRECTORY = 0o700;
// The permission bits and the file type bits together: 0o10000.
const PERMISSION_LIMIT = 4096;
const ARGUMENTS_START = 2;
const OCTAL_DIGIT = 8;
const WRITE_VALUE = 2;
const GROUP_WRITE = 0o20;
const OTHER_WRITE = 0o2;

/**
 * Stops the run with a refusal. The error's name is empty, so its string form is the bare message.
 * @param {string} message - The reason the run stops.
 * @returns {never}
 */
function refuse(message) {
  const error = new Error(message);
  error.name = "";
  throw error;
}

/**
 * Refuses unless the running Node is the major whose recursive removal leaves links unfollowed.
 * @param {string} version - The running Node version, such as 24.24.0.
 */
function assertRecursiveRemovalNode(version) {
  const major = Number(/^(?<major>\d+)\./u.exec(version)?.groups?.major);
  if (major !== RECURSIVE_REMOVAL_NODE_MAJOR) {
    refuse("unexpected Node major for recursive removal");
  }
}

/**
 * @param {unknown} value - Any value.
 * @returns {value is string} Whether the value is an absolute POSIX path.
 */
const isAbsolute = (value) =>
  typeof value === "string" && value.startsWith("/");

/**
 * @param {unknown} value - Any value.
 * @returns {value is Record<string, unknown>} Whether the value is a JSON object.
 */
const isObject = (value) =>
  value !== null && typeof value === "object" && !Array.isArray(value);

/**
 * @param {Record<string, unknown>} record - A JSON object.
 * @param {string} key - The member to read.
 * @returns {unknown} The member, or undefined when it is absent.
 */
const fieldOf = (record, key) => record[key];

/**
 * @param {string | undefined} value - A variable's value, where an empty string counts as unset.
 * @param {string} fallback - The value to use when the variable is unset.
 * @returns {string} The variable's value, or the fallback.
 */
const orElse = (value, fallback) =>
  value === undefined || value === "" ? fallback : value;

/**
 * @param {unknown} error - A thrown value.
 * @returns {boolean} Whether the error says the path is not there.
 */
function isMissing(error) {
  return error instanceof Error && "code" in error && error.code === "ENOENT";
}

/** @returns {number} The user id, or NaN where the platform has none, which matches no owner. */
const currentUid = () => Number(process.getuid?.());

/**
 * @param {string} target - A path that may be a link.
 * @param {boolean} follow - Whether a final link is followed.
 * @returns {import("node:fs").Stats | null} The status, or null when the path is absent.
 */
function probe(target, follow) {
  try {
    return follow ? statSync(target) : lstatSync(target);
  } catch (error) {
    if (isMissing(error)) {
      return null;
    }
    throw error;
  }
}

/**
 * @param {string} target - A path.
 * @returns {boolean} Whether the path exists, following a link.
 */
const exists = (target) => probe(target, true) !== null;

/**
 * @param {string} target - A path.
 * @returns {boolean} Whether the path exists, without following a final link.
 */
const present = (target) => probe(target, false) !== null;

/**
 * @param {string} target - A path.
 * @returns {boolean} Whether the path is a symbolic link.
 */
const isSymlink = (target) => probe(target, false)?.isSymbolicLink() === true;

/**
 * @param {string} target - A file.
 * @returns {boolean} Whether this user may execute it.
 */
function isExecutable(target) {
  try {
    accessSync(target, constants.X_OK);
    return true;
  } catch {
    return false;
  }
}

/**
 * @param {string} target - A path.
 * @returns {string | null} The real path, or null when it does not exist.
 */
function realpathOrNull(target) {
  try {
    return realpathSync(target);
  } catch (error) {
    if (isMissing(error)) {
      return null;
    }
    throw error;
  }
}

/**
 * Runs a command with the given environment and returns its standard output. Its standard error stays on this one.
 * @param {string} file - The executable.
 * @param {readonly string[]} args - The arguments.
 * @param {NodeJS.ProcessEnv} env - The environment.
 * @returns {string} The standard output.
 */
function output(file, args, env) {
  return execFileSync(file, args, {
    encoding: "utf8",
    env,
    stdio: ["inherit", "pipe", "inherit"],
  });
}

/**
 * @param {number} digit - The permission digit of one class, from zero to seven.
 * @returns {boolean} Whether that class may write.
 */
const hasWrite = (digit) => Math.floor(digit / WRITE_VALUE) % WRITE_VALUE === 1;

/**
 * @param {number} mode - A file mode.
 * @returns {boolean} Whether the group or the other class may write.
 */
function writableByOthers(mode) {
  const permissions = mode % PERMISSION_LIMIT;
  return (
    hasWrite(Math.floor(permissions / OCTAL_DIGIT) % OCTAL_DIGIT) ||
    hasWrite(permissions % OCTAL_DIGIT)
  );
}

/**
 * @param {number} mode - A file mode.
 * @returns {number} The mode with the group and the other write bits cleared.
 */
function withoutGroupOtherWrite(mode) {
  const permissions = mode % PERMISSION_LIMIT;
  const group = Math.floor(permissions / OCTAL_DIGIT) % OCTAL_DIGIT;
  const other = permissions % OCTAL_DIGIT;
  return (
    permissions -
    Number(hasWrite(group)) * GROUP_WRITE -
    Number(hasWrite(other)) * OTHER_WRITE
  );
}

/**
 * @param {string} target - A directory.
 */
function ownedDirectory(target) {
  const info = lstatSync(target);
  if (
    !info.isDirectory() ||
    info.uid !== currentUid() ||
    writableByOthers(info.mode)
  ) {
    refuse("unsafe directory");
  }
}

/**
 * Clears the group and the other write bits of an owned object. The object is checked without following a link, and an
 * object that no one else can write is left alone. Otherwise it is opened without following a link, and the descriptor
 * must report the same object and mode as the check, so the change applies to the object that was checked. The flags
 * occupy distinct bits, so adding them gives the same value as combining them.
 * @param {string} target - The file or directory.
 * @param {boolean} [directory] - Whether the object must be a directory; otherwise a file with one name.
 * @param {(target: string, flags: number) => number} [openTarget] - Opens the target; the real open when omitted.
 */
function repairOwnedMode(target, directory = false, openTarget = openSync) {
  const checked = lstatSync(target);
  const validType = directory ? checked.isDirectory() : checked.isFile();
  if (
    !validType ||
    checked.uid !== currentUid() ||
    (!directory && checked.nlink !== 1)
  ) {
    refuse("unsafe permission repair target");
  }
  if (!writableByOthers(checked.mode)) {
    return;
  }
  const fd = openTarget(
    target,
    constants.O_RDONLY + constants.O_NOFOLLOW + constants.O_NONBLOCK,
  );
  try {
    const info = fstatSync(fd);
    if (
      info.dev !== checked.dev ||
      info.ino !== checked.ino ||
      info.mode !== checked.mode ||
      info.uid !== checked.uid
    ) {
      refuse("permission repair target changed");
    }
    fchmodSync(fd, withoutGroupOtherWrite(checked.mode));
  } finally {
    closeSync(fd);
  }
}

/**
 * @param {string} data - The mise data directory.
 * @param {string} mise - The mise executable.
 * @returns {string[]} The npm and npx shims that link to mise.
 */
function inspectShims(data, mise) {
  const root = path.join(data, "shims");
  if (isSymlink(root)) {
    refuse("unsafe shims directory");
  }
  if (!exists(root)) {
    return [];
  }
  ownedDirectory(root);
  const executable = realpathSync(mise);
  const info = statSync(executable);
  if (
    !info.isFile() ||
    ![0, currentUid()].includes(info.uid) ||
    writableByOthers(info.mode) ||
    !isExecutable(executable)
  ) {
    refuse("unsafe mise executable");
  }
  /** @type {string[]} */
  const found = [];
  for (const name of NPM_COMMANDS) {
    const shim = path.join(root, name);
    if (!present(shim)) {
      continue;
    }
    const link = lstatSync(shim);
    if (
      !link.isSymbolicLink() ||
      link.uid !== currentUid() ||
      realpathSync(shim) !== executable
    ) {
      refuse("unexpected mise shim");
    }
    found.push(shim);
  }
  return found;
}

/**
 * The data directory of mise, resolved as mise resolves it.
 * @param {NodeJS.ProcessEnv} env - The environment.
 * @returns {string} The real data directory.
 */
function dataDirectory(env) {
  const home = env.HOME;
  if (home === undefined) {
    refuse("'HOME'");
  }
  const base = orElse(env.XDG_DATA_HOME, `${home}/.local/share`);
  const rawData = orElse(env.MISE_DATA_DIR, `${base}/mise`);
  if (
    !isAbsolute(home) ||
    !isAbsolute(rawData) ||
    rawData.split("/").includes("..")
  ) {
    refuse("invalid mise data directory");
  }
  return path.join(realpathSync(path.dirname(rawData)), path.basename(rawData));
}

/**
 * The one active Node selection that mise reports for the project.
 * @param {string} mise - The mise executable.
 * @param {NodeJS.ProcessEnv} env - The environment.
 * @param {string} cwd - The project directory.
 * @returns {{ version: string, installPath: string }} The selected version and its install path.
 */
function selectedNode(mise, env, cwd) {
  /** @type {unknown} */
  const listed = JSON.parse(
    output(mise, ["ls", "--current", "--json", "node"], env),
  );
  if (!Array.isArray(listed) || listed.length !== 1) {
    refuse("one active Node selection required");
  }
  /** @type {unknown[]} */
  const items = listed;
  const [record] = items;
  if (!isObject(record)) {
    refuse("one active Node selection required");
  }
  const version = fieldOf(record, "version");
  if (
    typeof version !== "string" ||
    !SEMVER.test(version) ||
    fieldOf(record, "requested_version") !== version ||
    fieldOf(record, "installed") !== true ||
    fieldOf(record, "active") !== true
  ) {
    refuse("exact installed Node selection required");
  }
  const source = fieldOf(record, "source");
  const sourcePath = isObject(source) ? fieldOf(source, "path") : undefined;
  if (
    !isObject(source) ||
    fieldOf(source, "type") !== "mise.toml" ||
    typeof sourcePath !== "string"
  ) {
    refuse("project mise configuration required");
  }
  if (!isAbsolute(sourcePath)) {
    refuse("unexpected Node selection source");
  }
  const project = realpathSync(path.join(cwd, ".mise.toml"));
  if (realpathOrNull(sourcePath) !== project) {
    refuse("unexpected Node selection source");
  }
  const installPath = fieldOf(record, "install_path");
  if (!isAbsolute(installPath)) {
    refuse("unexpected Node install path");
  }
  return { installPath, version };
}

/**
 * @param {string} mise - The mise executable.
 * @param {NodeJS.ProcessEnv} env - The environment.
 * @param {string} installPath - The install path that mise reports.
 * @param {string} expected - The install path that the data directory implies.
 */
function checkWhere(mise, env, installPath, expected) {
  const selected = realpathSync(
    orElse(output(mise, ["where", "node"], env).trim(), "."),
  );
  if (realpathSync(installPath) !== expected || selected !== expected) {
    refuse("unexpected Node install path");
  }
}

/**
 * Every directory from the data directory down to the version's library must be owned and not writable by others.
 * @param {string} data - The mise data directory.
 * @param {string} expected - The version's install directory.
 * @param {string} version - The selected version.
 * @param {(target: string, flags: number) => number} openTarget - Opens a repair target.
 */
function checkOwnedTree(data, expected, version, openTarget) {
  ownedDirectory(data);
  let current = data;
  for (const part of ["installs", "node", version]) {
    current = path.join(current, part);
    if (part === version) {
      repairOwnedMode(current, true, openTarget);
    }
    ownedDirectory(current);
  }
  for (const part of ["bin", "lib", "lib/node_modules"]) {
    ownedDirectory(path.join(expected, part));
  }
}

/**
 * @param {string} expected - The version's install directory.
 * @param {string} version - The selected version.
 * @param {NodeJS.ProcessEnv} env - The environment.
 */
function checkNodeBinary(expected, version, env) {
  const node = path.join(expected, "bin/node");
  const info = lstatSync(node);
  if (
    !info.isFile() ||
    info.uid !== currentUid() ||
    writableByOthers(info.mode)
  ) {
    refuse("unsafe Node binary");
  }
  if (output(node, ["--version"], env).trim() !== `v${version}`) {
    refuse("unexpected Node version");
  }
}

/**
 * @param {string} pkg - The npm package directory.
 */
function checkPackage(pkg) {
  ownedDirectory(pkg);
  const metadata = path.join(pkg, "package.json");
  const info = lstatSync(metadata);
  if (
    !info.isFile() ||
    info.uid !== currentUid() ||
    writableByOthers(info.mode)
  ) {
    refuse("unexpected npm package");
  }
  /** @type {unknown} */
  const manifest = JSON.parse(readFileSync(metadata, "utf8"));
  if (!isObject(manifest) || fieldOf(manifest, "name") !== "npm") {
    refuse("unexpected npm package");
  }
}

/**
 * Checks the marker and the quarantine that an interrupted run leaves, and the package itself.
 * @param {{ pkg: string, marker: string, quarantine: string }} paths - The retirement paths.
 */
function checkRecovery({ pkg, marker, quarantine }) {
  if (isSymlink(marker)) {
    refuse("unsafe marker");
  }
  if (exists(marker)) {
    ownedDirectory(marker);
    if (
      statSync(marker).mode % PERMISSION_LIMIT !== PRIVATE_DIRECTORY ||
      readdirSync(marker).some((name) => name !== "npm")
    ) {
      refuse("unexpected marker contents");
    }
  }
  if (isSymlink(quarantine)) {
    refuse("unsafe quarantine");
  }
  if (exists(quarantine)) {
    ownedDirectory(quarantine);
    if (present(pkg)) {
      refuse("duplicate npm tree");
    }
  }
  if (isSymlink(pkg)) {
    refuse("unsafe package");
  }
  if (exists(pkg)) {
    checkPackage(pkg);
  }
}

/**
 * @param {string} launcher - A regular file in the Node bin directory.
 * @param {string} name - The launcher's command name.
 * @param {ReadonlySet<string>} wrappers - The digests of the launchers that may be retired.
 * @param {(target: string, flags: number) => number} openTarget - Opens a repair target.
 */
function checkWrapper(launcher, name, wrappers, openTarget) {
  const info = lstatSync(launcher);
  if (
    name !== "npm" ||
    !info.isFile() ||
    info.uid !== currentUid() ||
    info.nlink !== 1
  ) {
    refuse("unexpected launcher");
  }
  const digest = createHash("sha256")
    .update(readFileSync(launcher))
    .digest("hex");
  if (!wrappers.has(digest)) {
    refuse("unexpected launcher");
  }
  repairOwnedMode(launcher, false, openTarget);
}

/**
 * The launchers of the version that retirement removes.
 * @param {string} expected - The version's install directory.
 * @param {ReadonlySet<string>} wrappers - The digests of the launchers that may be retired.
 * @param {(target: string, flags: number) => number} openTarget - Opens a repair target.
 * @returns {string[]} The launcher paths found.
 */
function findLaunchers(expected, wrappers, openTarget) {
  /** @type {string[]} */
  const launchers = [];
  for (const name of NPM_COMMANDS) {
    const launcher = path.join(expected, "bin", name);
    if (isSymlink(launcher)) {
      if (
        readlinkSync(launcher) !== `../lib/node_modules/npm/bin/${name}-cli.js`
      ) {
        refuse("unexpected launcher link");
      }
    } else if (exists(launcher)) {
      checkWrapper(launcher, name, wrappers, openTarget);
    } else {
      continue;
    }
    launchers.push(launcher);
  }
  return launchers;
}

/**
 * Moves npm into the marker, removes the launchers and the shims that link to mise, and reshims. The marker is removed
 * last, so an interrupted run leaves it behind for the next run to finish.
 * @param {object} state - The run's paths.
 * @param {string} state.data - The mise data directory.
 * @param {NodeJS.ProcessEnv} state.env - The environment.
 * @param {readonly string[]} state.launchers - The launchers to remove.
 * @param {string} state.marker - The marker directory.
 * @param {string} state.mise - The mise executable.
 * @param {string} state.pkg - The npm package directory.
 * @param {string} state.quarantine - Where the package is moved.
 * @param {(shim: string) => void} state.removeShim - Removes one shim that links to mise.
 * @param {string} state.nodeVersion - The running Node version, which must be the audited major before anything changes.
 */
function removeNpm({
  mise,
  env,
  data,
  pkg,
  marker,
  quarantine,
  launchers,
  nodeVersion,
  removeShim,
}) {
  assertRecursiveRemovalNode(nodeVersion);
  if (!exists(marker)) {
    mkdirSync(marker, { mode: PRIVATE_DIRECTORY });
    // The umask can narrow the mode that mkdir sets, so the mode is set again.
    chmodSync(marker, PRIVATE_DIRECTORY);
  }
  for (const launcher of launchers) {
    unlinkSync(launcher);
  }
  if (exists(pkg)) {
    renameSync(pkg, quarantine);
  }
  // No availability check guards this removal, unlike the original's rmtree check. On POSIX, Node 24's recursive rmSync
  // runs std::filesystem::remove_all, which opens each subdirectory with O_NOFOLLOW relative to its parent and unlinks
  // entries relative to it, so a link is removed rather than followed. That is why the running Node major is checked
  // before anything changes. The quarantine sits in the owner-only marker under owner-checked parents, so other users
  // cannot enter it or rename within it.
  if (exists(quarantine)) {
    rmSync(quarantine, { recursive: true });
  }
  execFileSync(mise, ["reshim"], {
    env,
    stdio: "inherit",
    timeout: RESHIM_TIMEOUT_MS,
  });
  for (const shim of inspectShims(data, mise)) {
    removeShim(shim);
  }
  if (inspectShims(data, mise).length > 0) {
    refuse("mise shims remain");
  }
  rmdirSync(marker);
}

/**
 * Retires the bundled npm and npx of the selected Node image, and clears the shims that link to mise.
 * @param {object} options - The run's inputs.
 * @param {readonly string[]} options.argv - The one absolute mise executable.
 * @param {string} options.cwd - The project directory.
 * @param {NodeJS.ProcessEnv} options.env - The environment.
 * @param {ReadonlySet<string>} [options.wrappers] - The launcher allow-list; the shipped one when omitted.
 * @param {(shim: string) => void} [options.removeShim] - Removes one shim; the real unlink when omitted.
 * @param {(target: string, flags: number) => number} [options.openTarget] - Opens a repair target; the real open
 *   when omitted.
 * @param {string} [options.nodeVersion] - The running Node version; the process's own version when omitted.
 * @returns {string} The success message.
 */
export function retire({
  argv,
  env,
  cwd,
  wrappers = WRAPPERS,
  removeShim = unlinkSync,
  openTarget = openSync,
  nodeVersion = process.versions.node,
}) {
  const [mise, ...extra] = argv;
  if (extra.length > 0 || mise === undefined || !isAbsolute(mise)) {
    refuse("absolute mise executable required");
  }
  const data = dataDirectory(env);
  const { version, installPath } = selectedNode(mise, env, cwd);
  const expected = path.join(data, "installs", "node", version);
  checkWhere(mise, env, installPath, expected);
  checkOwnedTree(data, expected, version, openTarget);
  checkNodeBinary(expected, version, env);
  const pkg = path.join(expected, "lib/node_modules/npm");
  const marker = path.join(expected, MARKER_NAME);
  const quarantine = path.join(marker, "npm");
  checkRecovery({ marker, pkg, quarantine });
  const shims = inspectShims(data, mise);
  const launchers = findLaunchers(expected, wrappers, openTarget);
  if (
    launchers.length > 0 ||
    exists(pkg) ||
    exists(marker) ||
    shims.length > 0
  ) {
    removeNpm({
      data,
      env,
      launchers,
      marker,
      mise,
      nodeVersion,
      pkg,
      quarantine,
      removeShim,
    });
  }
  return RETIRED;
}

if (pathToFileURL(String(process.argv[1])).href === import.meta.url) {
  try {
    const argv = process.argv.slice(ARGUMENTS_START);
    process.stdout.write(
      `${retire({ argv, cwd: process.cwd(), env: process.env })}\n`,
    );
  } catch (error) {
    process.stderr.write(`npm retirement refused: ${String(error)}\n`);
    process.exitCode = 1;
  }
}
