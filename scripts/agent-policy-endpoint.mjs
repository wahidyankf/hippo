// A standalone native endpoint normalizes raw input and enforces only its own physical checkout.
import { existsSync, readFileSync, realpathSync } from "node:fs";
import path from "node:path";
import { spawnSync } from "node:child_process";
import {
  denial,
  normalizeEndpointInvocation,
  isSerenaTool,
  parseJson,
} from "./agent-policy-router.mjs";
import { decide } from "./agent-secret-guard.mjs";

const HARNESSES = ["claude", "codex", "opencode", "commandcode", "muse"];
const NONE = 0;
const ONE = 1;
const PAIR = 2;
const VERSION_2 = 2;
const HOOK_TIMEOUT_MS = 10_000;
const MAX_BUFFER_BYTES = 1_048_576;
const STDIN_FD = 0;
const POLICY_FILE = ".agents/agent-policy.json";
const HIPPO_LOCK = "hippo.lock";

/**
 * The compute guard's own answer, when it has one; undefined lets the next call run its checks.
 *
 * @param {string} root
 * @param {Record<string, unknown>} call
 * @returns {unknown}
 */
function computeGuard(root, call) {
  const native = path.join(root, ".claude/hooks/require-hippo-boundary.sh");
  const delegate = existsSync(native)
    ? native
    : path.join(root, "scripts/agent-hippo-guard.sh");
  if (!existsSync(delegate)) {
    return denial("Repository compute guard is unavailable; tool refused.");
  }
  const child = spawnSync("/bin/bash", [delegate], {
    cwd: root,
    input: JSON.stringify(call),
    encoding: "utf8",
    timeout: HOOK_TIMEOUT_MS,
    maxBuffer: MAX_BUFFER_BYTES,
    env: { ...process.env, CLAUDE_PROJECT_DIR: root },
    stdio: ["pipe", "pipe", "ignore"],
  });
  if (child.error || child.status !== NONE) {
    return denial("Repository compute guard failed; tool refused.");
  }
  return child.stdout.trim() ? parseJson(child.stdout) : null;
}

/**
 * @param {string} root
 * @param {string | undefined} harness
 * @param {unknown} payload
 * @returns {unknown}
 */
function evaluate(root, harness, payload) {
  const calls = normalizeEndpointInvocation(payload);
  if (calls.length === NONE) {
    throw new Error("Empty invocation batch");
  }
  // The proxy already owns semantic preflight, including non-namespace tool names.
  if (harness !== "opencode" && isSerenaTool(calls[NONE].native_tool_name)) {
    return null;
  }
  const policy = parseJson(readFileSync(path.join(root, POLICY_FILE), "utf8"));
  /** @type {Set<string>} */
  const seen = new Set();
  for (const call of calls) {
    if (call.repo_root !== root) {
      continue;
    }
    const key = [
      call.target_kind ?? "dereference",
      call.target_path ?? "",
    ].join(":");
    if (seen.has(key)) {
      continue;
    }
    seen.add(key);
    // Namespace authority comes only from the strict internal decoder, never original tool_input flags.
    const result = decide(
      call,
      policy,
      root,
      call.version === VERSION_2 ? call.target_kind : "dereference",
    );
    if (result) {
      return result;
    }
    if (call.tool_name !== "Bash" || !existsSync(path.join(root, HIPPO_LOCK))) {
      continue;
    }
    const guarded = computeGuard(root, call);
    if (guarded) {
      return guarded;
    }
  }
  return null;
}

const root = realpathSync(path.resolve(path.dirname(process.argv[ONE]), ".."));
/** @type {unknown} */
let result;
try {
  // Harness authority is an adapter/router CLI argument, never a caller's tool_input or payload field.
  const args = process.argv.slice(PAIR);
  /** @type {string | undefined} */
  let harness;
  if (args.length > NONE) {
    if (
      args.length !== PAIR ||
      args[NONE] !== "--harness" ||
      !HARNESSES.includes(args[ONE])
    ) {
      throw new Error("Invalid harness");
    }
    harness = args[ONE];
  }
  result = evaluate(root, harness, parseJson(readFileSync(STDIN_FD, "utf8")));
} catch {
  result = denial(
    "Repository policy could not normalize or evaluate this invocation; tool refused.",
  );
}
if (result) {
  process.stdout.write(`${JSON.stringify(result)}\n`);
}
