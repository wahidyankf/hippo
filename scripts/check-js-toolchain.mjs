// Checks the mechanical rules of the JavaScript Toolchain Convention over the tracked tree: the pins, the lockfile, the
// CI install commands, the Node.js version sources, the Dockerfile Node image, the disable directives, and the oxlint
// categories and exception classes. The js-toolchain gate runs it at the pull-request surface. It reads tracked files
// only, so a local file that Git does not track can neither pass nor fail it.
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import path from "node:path";

const root = path.resolve(import.meta.dirname, "..");
const PNPM_PIN = /^pnpm@\d+\.\d+\.\d+$/u;
const NODE_PIN = /^node\s*=\s*"(?<version>\d+\.\d+\.\d+)"\s*$/mu;
const MIN_RELEASE_AGE = /^minimumReleaseAge:\s*10080\s*$/mu;
const DIRECTIVE = /(?:oxlint|eslint)-disable/u;
const DIRECTIVE_FORM =
  /(?:oxlint|eslint)-disable-(?:next-)?line\s+[^\s,]+\s+--\s+\S/u;
const CLASS_HEADING = /\/\/\s*\((?:a|b|c|d|e)\)/u;
const OFF_RULE = /"[^"]+":\s*"off"/u;
const CATEGORIES = [
  "correctness",
  "suspicious",
  "pedantic",
  "perf",
  "style",
  "restriction",
  "nursery",
];
const SOURCE = /\.(?:[cm]?[jt]sx?)$/u;
const SUPPRESSION_FILE = /(?:oxlint|eslint)[-.](?:suppressions?|baseline)/u;
const FORMATTER_FILE =
  /^(?:\.prettierrc[^/]*|\.prettierignore|\.eslintrc[^/]*|\.eslintignore|eslint\.config\.[cm]?[jt]s|biome\.jsonc?)$/u;
const FORMATTER_PACKAGE = /^(?:prettier|eslint|@biomejs\/biome)$/u;
const FROM_IMAGE = /^\s*FROM\s+(?<image>\S+)/iu;
const DOCKERFILE = /(?:^|\/)Dockerfile(?:\.[^/]*)?$/u;
const WORKFLOW = /^\.github\/workflows\/.+\.ya?ml$/u;
const HEADING_WINDOW = 60;

/** @type {string[]} */
const failures = [];

/**
 * @param {string} rule
 * @param {string} message
 */
function fail(rule, message) {
  failures.push(`rule ${rule}: ${message}`);
}

/**
 * @returns {string[]}
 */
function tracked() {
  const out = execFileSync("git", ["ls-files", "-z"], {
    cwd: root,
    encoding: "utf8",
  });
  return out.split("\0").filter((name) => name !== "");
}

/**
 * @param {string} name
 * @returns {string}
 */
function read(name) {
  return readFileSync(path.join(root, name), "utf8");
}

/**
 * @param {unknown} value
 * @returns {value is Readonly<Record<string, unknown>>}
 */
function isRecord(value) {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

/**
 * @param {unknown} value
 * @returns {Readonly<Record<string, unknown>>}
 */
function recordOf(value) {
  return isRecord(value) ? value : {};
}

/**
 * @param {string} text
 * @returns {Readonly<Record<string, unknown>>}
 */
function parseRecord(text) {
  /** @type {unknown} */
  const value = JSON.parse(text);
  return recordOf(value);
}

/**
 * @param {readonly string[]} files
 * @param {Readonly<Record<string, unknown>>} pkg
 */
function checkPackage(files, pkg) {
  if (
    typeof pkg.packageManager !== "string" ||
    !PNPM_PIN.test(pkg.packageManager)
  ) {
    fail("1", "package.json packageManager must name one exact pnpm version");
  }
  if (!files.includes("pnpm-lock.yaml")) {
    fail("2", "pnpm-lock.yaml is not tracked");
  }
  for (const other of [
    "package-lock.json",
    "yarn.lock",
    "npm-shrinkwrap.json",
  ]) {
    if (files.includes(other)) {
      fail("2", `${other} is tracked`);
    }
  }
  const workspace = files.includes("pnpm-workspace.yaml")
    ? read("pnpm-workspace.yaml")
    : "";
  if (!MIN_RELEASE_AGE.test(workspace)) {
    fail("3", "pnpm-workspace.yaml must set minimumReleaseAge to 10080");
  }
  if ("volta" in pkg) {
    fail("6", "package.json has a volta field");
  }
  for (const name of [".nvmrc", ".node-version"]) {
    if (files.includes(name)) {
      fail("6", `${name} is tracked`);
    }
  }
  const { lint } = recordOf(pkg.scripts);
  if (
    typeof lint !== "string" ||
    !lint.includes("--type-aware") ||
    !lint.includes("--deny-warnings")
  ) {
    fail("7", "the lint script must pass --type-aware and --deny-warnings");
  }
  for (const name of Object.keys(recordOf(pkg.devDependencies))) {
    if (FORMATTER_PACKAGE.test(name)) {
      fail(
        "9",
        `devDependencies names ${name}, a formatter or linter the convention retires`,
      );
    }
  }
}

/**
 * @param {readonly string[]} files
 * @returns {string | null}
 */
function checkMise(files) {
  if (!files.includes(".mise.toml")) {
    fail("6", ".mise.toml is not tracked");
    return null;
  }
  const match = NODE_PIN.exec(read(".mise.toml"));
  if (!match?.groups?.version) {
    fail("6", ".mise.toml must pin node to one exact version");
    return null;
  }
  return match.groups.version;
}

/**
 * @param {readonly string[]} files
 */
function checkWorkflows(files) {
  for (const name of files.filter((file) => WORKFLOW.test(file))) {
    for (const [index, line] of read(name).split("\n").entries()) {
      const where = `${name}:${index + 1}`;
      if (
        /\bpnpm install\b/u.test(line) &&
        !/--frozen-lockfile\b/u.test(line)
      ) {
        fail("4", `${where} installs without --frozen-lockfile`);
      }
      if (/(?:^|[\s;&|])npm\s+(?:ci|install|i)\b|\byarn\b/u.test(line)) {
        fail("4", `${where} runs npm or yarn`);
      }
      if (/\bnode-version\s*:/u.test(line)) {
        fail("6", `${where} sets a Node.js version outside mise`);
      }
    }
  }
}

/**
 * @param {readonly string[]} files
 * @param {string | null} nodeVersion
 */
function checkDockerfiles(files, nodeVersion) {
  for (const name of files.filter((file) => DOCKERFILE.test(file))) {
    for (const [index, line] of read(name).split("\n").entries()) {
      const image = FROM_IMAGE.exec(line)?.groups?.image;
      if (image === undefined || !image.startsWith("node:")) {
        continue;
      }
      const [reference] = image.split("@");
      if (nodeVersion === null || reference !== `node:${nodeVersion}`) {
        fail(
          "14",
          `${name}:${index + 1} names ${reference}, not the .mise.toml node version`,
        );
      }
    }
  }
}

/**
 * @param {readonly string[]} files
 */
function checkSources(files) {
  for (const name of files) {
    if (SUPPRESSION_FILE.test(name)) {
      fail("8", `${name} is a bulk suppression or baseline file`);
    }
    if (!SOURCE.test(name)) {
      continue;
    }
    for (const [index, line] of read(name).split("\n").entries()) {
      if (DIRECTIVE.test(line) && !DIRECTIVE_FORM.test(line)) {
        fail(
          "8",
          `${name}:${index + 1} is a disable directive without one rule and a reason`,
        );
      }
    }
  }
}

/**
 * @param {readonly string[]} files
 */
function checkOxlintConfig(files) {
  if (!files.includes(".oxlintrc.json")) {
    fail("7", ".oxlintrc.json is not tracked");
    return;
  }
  const lines = read(".oxlintrc.json").split("\n");
  const categories =
    /"categories":\s*\{(?<body>[^}]*)\}/u.exec(lines.join("\n"))?.groups
      ?.body ?? "";
  for (const category of CATEGORIES) {
    if (!new RegExp(`"${category}":\\s*"error"`, "u").test(categories)) {
      fail("7", `the oxlint category ${category} is not error`);
    }
  }
  for (const [index, line] of lines.entries()) {
    if (!OFF_RULE.test(line)) {
      continue;
    }
    const above = lines.slice(Math.max(0, index - HEADING_WINDOW), index);
    if (!above.some((text) => CLASS_HEADING.test(text))) {
      fail(
        "13",
        `.oxlintrc.json:${index + 1} turns a rule off with no exception class heading`,
      );
    }
  }
}

const files = tracked();
checkPackage(files, parseRecord(read("package.json")));
const nodeVersion = checkMise(files);
checkWorkflows(files);
checkDockerfiles(files, nodeVersion);
checkSources(files);
checkOxlintConfig(files);
for (const name of files.filter((file) => FORMATTER_FILE.test(file))) {
  fail("9", `${name} configures a formatter or linter the convention retires`);
}

if (failures.length > 0) {
  for (const failure of failures) {
    process.stderr.write(`${failure}\n`);
  }
  process.exitCode = 1;
} else {
  process.stdout.write(
    `js-toolchain: rules 1-4, 6-9, 13, and 14 hold over ${files.length} tracked files\n`,
  );
}
