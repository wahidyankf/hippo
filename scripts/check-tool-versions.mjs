#!/usr/bin/env node
// Checks that the python3, jq, and uv commands report the versions that .mise.toml pins. The gate runs from the
// repository root. A missing pin, a missing tool, a failing version command, or any mismatch fails the gate, and every
// problem found is reported.
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";

/**
 * The checked tools: the mise pin that names each one, the command and argument that report its version, and the
 * pattern that reads the version from that report.
 * @type {readonly { args: readonly string[], command: string, pin: string, report: RegExp }[]}
 */
const TOOLS = [
  {
    args: ["--version"],
    command: "python3",
    pin: "python",
    report: /^Python (?<version>\S+)$/u,
  },
  {
    args: ["--version"],
    command: "jq",
    pin: "jq",
    report: /^jq-(?<version>\S+)$/u,
  },
  {
    args: ["--version"],
    command: "uv",
    pin: "uv",
    report: /^uv (?<version>\S+)/u,
  },
];

const TABLE = /^\[(?<table>[^\]]+)\]\s*(?:#.*)?$/u;
const PIN = /^(?<name>[A-Za-z0-9_-]+)\s*=\s*"(?<version>[^"]*)"\s*(?:#.*)?$/u;

/**
 * A problem with the pins, reported as its message alone: the error's name is empty.
 * @param {string} message - The problem.
 * @returns {Error} The error to throw.
 */
function pinProblem(message) {
  const error = new Error(message);
  error.name = "";
  return error;
}

/**
 * Reads the exact pins of the [tools] table. Other tables and the top-level keys are not tools.
 * @param {string} text - The contents of .mise.toml.
 * @returns {Map<string, string>} The pin of each tool.
 */
function readPins(text) {
  /** @type {Map<string, string>} */
  const pins = new Map();
  let inTools = false;
  for (const [index, raw] of text.split("\n").entries()) {
    const line = raw.trim();
    if (line === "" || line.startsWith("#")) {
      continue;
    }
    const table = TABLE.exec(line);
    if (table !== null) {
      inTools = String(table[1]) === "tools";
      continue;
    }
    if (!inTools) {
      continue;
    }
    const pin = PIN.exec(line);
    if (pin === null) {
      throw pinProblem(`.mise.toml:${index + 1} is not an exact tool pin`);
    }
    const name = String(pin[1]);
    if (pins.has(name)) {
      throw pinProblem(`.mise.toml pins ${name} twice`);
    }
    pins.set(name, String(pin[2]));
  }
  return pins;
}

/**
 * @param {readonly string[]} problems - The problems to report.
 * @returns {number} The exit status.
 */
function fail(problems) {
  for (const problem of problems) {
    process.stderr.write(`tool-versions: ${problem}\n`);
  }
  return 1;
}

/** @returns {number} The exit status. */
function main() {
  let text;
  try {
    text = readFileSync(".mise.toml", "utf8");
  } catch {
    return fail(["cannot read .mise.toml"]);
  }
  let pins;
  try {
    pins = readPins(text);
  } catch (error) {
    return fail([String(error)]);
  }
  /** @type {string[]} */
  const problems = [];
  /** @type {string[]} */
  const matched = [];
  for (const tool of TOOLS) {
    const version = pins.get(tool.pin);
    if (version === undefined) {
      problems.push(`.mise.toml does not pin ${tool.pin}`);
      continue;
    }
    const result = spawnSync(tool.command, tool.args, {
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
    });
    if (result.error !== undefined) {
      problems.push(`${tool.command} is not available on PATH`);
      continue;
    }
    if (result.status !== 0) {
      problems.push(`${tool.command} --version exited ${result.status}`);
      continue;
    }
    const report = result.stdout.trim();
    const reported = tool.report.exec(report);
    if (reported === null) {
      problems.push(
        `${tool.command} --version printed an unrecognised version: ${report}`,
      );
      continue;
    }
    const found = String(reported.groups?.version);
    if (found !== version) {
      problems.push(
        `${tool.command} reports ${found}, but .mise.toml pins ${tool.pin} ${version}`,
      );
      continue;
    }
    matched.push(`${tool.pin} ${version}`);
  }
  if (problems.length > 0) {
    return fail(problems);
  }
  process.stdout.write(
    `tool versions match .mise.toml: ${matched.join(", ")}\n`,
  );
  return 0;
}

process.exitCode = main();
