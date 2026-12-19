// Pi's binding to the repository policy endpoint, which refuses protected paths and compute without a HIPPO boundary.
// Every model tool call is checked; a call the endpoint cannot answer for is refused.
import { spawn } from "node:child_process";
import { homedir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const ENDPOINT_TIMEOUT_MS = 30_000;
const HOME_PREFIX_LENGTH = 2;
const SUCCESS_STATUS = 0;
const NONE = 0;
const REFUSED = "Repository policy could not answer; tool refused.";

const endpoint = fileURLToPath(
  new URL("../../scripts/agent-policy-hook.sh", import.meta.url),
);

/**
 * @param {unknown} value
 * @returns {value is Record<string, unknown>}
 */
function isRecord(value) {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

/**
 * The part of Pi's tool-call event this extension reads.
 *
 * @typedef {object} ToolCallEvent
 * @property {string} toolName
 * @property {Record<string, unknown>} input
 */

/**
 * The part of Pi's extension API this file calls.
 *
 * @typedef {object} PiApi
 * @property {(name: "tool_call", handler: (event: ToolCallEvent, ctx: { cwd: string }) => Promise<{ block: true, reason: string } | undefined>) => void} on
 */

// opened rewrites a path as Pi's tools do before they open it, so the endpoint judges the same file.
/**
 * @param {string} target
 * @returns {string}
 */
function opened(target) {
  const plain = target.replaceAll(/\p{Zs}/gu, " ").replace(/^@/u, "");
  if (plain === "~" || plain.startsWith("~/")) {
    return path.join(homedir(), plain.slice(HOME_PREFIX_LENGTH));
  }
  return plain.startsWith("file://") ? fileURLToPath(plain) : plain;
}

// The arguments that Pi's own tools declare. A call to one of them that carries any other argument is refused, so the
// policy judges the same call that Pi runs.
/** @type {ReadonlyMap<string, readonly string[]>} */
const declared = new Map([
  ["read", ["path", "offset", "limit"]],
  ["write", ["path", "content"]],
  ["edit", ["path", "edits"]],
  ["bash", ["command", "timeout"]],
  ["powershell", ["command", "timeout"]],
  [
    "grep",
    ["pattern", "path", "glob", "ignoreCase", "literal", "context", "limit"],
  ],
  ["find", ["pattern", "path", "limit"]],
  ["ls", ["path", "limit"]],
]);

// refusal is why the extension itself refuses a call, or "". grep runs only without an including glob; a glob that
// starts with ! only excludes.
/**
 * @param {string} tool
 * @param {Record<string, unknown>} input
 * @returns {string}
 */
function refusal(tool, input) {
  const known = declared.get(tool);
  const extra = known
    ? Object.keys(input).filter((name) => !known.includes(name))
    : [];
  if (extra.length > NONE) {
    return (
      `Repository policy refuses arguments that Pi's ${tool} tool does not declare: ${extra.join(", ")}. ` +
      "Remove them."
    );
  }
  const { glob } = input;
  const excludes =
    glob === undefined ||
    (typeof glob === "string" && (glob === "" || glob.startsWith("!")));
  return tool === "grep" && !excludes
    ? "Repository secret policy runs grep only without an including glob. " +
        "Narrow the search with path instead; a glob that starts with ! may exclude."
    : "";
}

/**
 * Reads the endpoint's answer: "" when the call may run, otherwise the reason it is refused.
 *
 * @param {number | null} code
 * @param {string} output
 * @returns {string}
 */
function decide(code, output) {
  if (code !== SUCCESS_STATUS) {
    return REFUSED;
  }
  if (!output.trim()) {
    return "";
  }
  try {
    /** @type {unknown} */
    const parsed = JSON.parse(output);
    const decision = isRecord(parsed) ? parsed.hookSpecificOutput : undefined;
    if (!isRecord(decision)) {
      return REFUSED;
    }
    if (decision.permissionDecision === "allow") {
      return "";
    }
    return typeof decision.permissionDecisionReason === "string" &&
      decision.permissionDecisionReason !== ""
      ? decision.permissionDecisionReason
      : REFUSED;
  } catch {
    return REFUSED;
  }
}

// ask resolves with why the endpoint refuses the call, or "" when it may run.
/**
 * @param {string} cwd
 * @param {string} tool
 * @param {Record<string, unknown>} input
 * @returns {Promise<string>}
 */
function ask(cwd, tool, input) {
  return new Promise((resolve) => {
    const child = spawn("/bin/bash", [endpoint], {
      stdio: ["pipe", "pipe", "ignore"],
      timeout: ENDPOINT_TIMEOUT_MS,
    });
    let output = "";
    /** @type {(chunk: string) => void} */
    const collect = (chunk) => {
      output += chunk;
    };
    child.stdout.setEncoding("utf8");
    child.stdout.on("data", collect);
    child.stdin.on("error", () => {
      resolve(REFUSED);
    });
    child.once("error", () => {
      resolve(REFUSED);
    });
    child.once("close", (code) => {
      resolve(decide(code, output));
    });
    child.stdin.end(
      JSON.stringify({ cwd, tool_name: tool, tool_input: input }),
    );
  });
}

/**
 * @param {PiApi} pi
 * @returns {void}
 */
export default function agentPolicy(pi) {
  pi.on("tool_call", async (event, ctx) => {
    const refused = refusal(event.toolName, event.input);
    if (refused) {
      return { block: true, reason: refused };
    }
    const input = { ...event.input };
    if (typeof input.path === "string") {
      input.path = opened(input.path);
    }
    const tool = event.toolName === "powershell" ? "bash" : event.toolName;
    const reason = await ask(ctx.cwd, tool, input);
    /** @type {{ block: true, reason: string } | undefined} */
    let verdict;
    if (reason) {
      verdict = { block: true, reason };
    }
    return verdict;
  });
}
