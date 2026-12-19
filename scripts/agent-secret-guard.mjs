// This repository endpoint owns secret classification. Global transports never import this module.
import { readFileSync, existsSync, realpathSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const DIRECTORY_SUFFIX = "/**";
const NONE = 0;
const STDIN_FD = 0;
const TOKEN = /\*\*\/|\*\*|\*|\?|[.+^${}()|[\]\\]/gu;
const TOKEN_TRANSLATIONS = new Map([
  ["**/", "(?:.*/)?"],
  ["**", ".*"],
  ["*", "[^/]*"],
  ["?", "[^/]"],
]);

/**
 * @param {unknown} value
 * @returns {value is Record<string, unknown>}
 */
function isRecord(value) {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

/**
 * @param {unknown} value
 * @returns {value is string[]}
 */
function stringArray(value) {
  return (
    Array.isArray(value) && value.every((item) => typeof item === "string")
  );
}

/**
 * @param {string} reason
 * @returns {{ hookSpecificOutput: { hookEventName: string, permissionDecision: string, permissionDecisionReason: string } }}
 */
function deny(reason) {
  return {
    hookSpecificOutput: {
      hookEventName: "PreToolUse",
      permissionDecision: "deny",
      permissionDecisionReason: reason,
    },
  };
}

/**
 * Translates one glob token into its regular-expression source, escaping any other special character.
 *
 * @param {string} token
 * @returns {string}
 */
function translate(token) {
  return TOKEN_TRANSLATIONS.get(token) ?? `\\${token}`;
}

/**
 * Compiles one protected-path glob into an anchored, case-insensitive regular expression.
 *
 * @param {string} glob
 * @returns {RegExp}
 */
function pattern(glob) {
  const directory = glob.endsWith(DIRECTORY_SUFFIX);
  const body = directory ? glob.slice(NONE, -DIRECTORY_SUFFIX.length) : glob;
  const source = body.replaceAll(TOKEN, (token) => translate(token));
  return new RegExp(`^${source}${directory ? "(?:/.*)?" : ""}$`, "iu");
}

/**
 * Resolves a path through its nearest existing ancestor, so a file that does not exist yet is judged by where it lands.
 *
 * @param {string} target
 * @returns {string}
 */
function physical(target) {
  let parent = target;
  while (!existsSync(parent)) {
    const next = path.dirname(parent);
    if (next === parent) {
      return target;
    }
    parent = next;
  }
  return path.resolve(realpathSync(parent), path.relative(parent, target));
}

/**
 * Decides whether a tool call touches a protected path or a secret, and returns the refusal, or undefined when it may run.
 *
 * @param {unknown} payload
 * @param {unknown} policy
 * @param {string} root
 * @param {string} [effectKind]
 * @returns {object | undefined}
 */
export function decide(payload, policy, root, effectKind = "dereference") {
  if (!["namespace", "dereference"].includes(effectKind)) {
    return deny("Invalid repository effect kind; tool refused.");
  }
  if (
    !isRecord(payload) ||
    !isRecord(payload.tool_input) ||
    typeof payload.tool_name !== "string"
  ) {
    return deny("Invalid repository policy invocation; tool refused.");
  }
  if (
    !isRecord(policy) ||
    !stringArray(policy.protected_paths) ||
    !stringArray(policy.allowed_paths)
  ) {
    return deny("Repository secret policy is invalid; tool refused.");
  }
  const protectedPaths = policy.protected_paths;
  const allowedPaths = policy.allowed_paths;
  const protectedPatterns = protectedPaths.map((glob) => pattern(glob));
  const subtreePatterns = protectedPaths
    .filter((glob) => glob.endsWith(DIRECTORY_SUFFIX))
    .map((glob) => pattern(glob));
  const filePatterns = protectedPaths
    .filter((glob) => !glob.endsWith(DIRECTORY_SUFFIX))
    .map((glob) => pattern(glob));
  const allowedPatterns = allowedPaths.map((glob) => pattern(glob));
  const input = payload.tool_input;
  /**
   * @param {string} target
   * @returns {boolean}
   */
  const blocked = (target) => {
    const base = input.workdir ?? root;
    if (typeof base !== "string") {
      throw new TypeError("Invalid working directory");
    }
    const absolute = path.resolve(base, target);
    // Only the endpoint may supply validated internal namespace effects. Raw native/CLI calls dereference.
    const effect =
      effectKind === "namespace"
        ? path.resolve(
            physical(path.dirname(absolute)),
            path.basename(absolute),
          )
        : physical(absolute);
    const candidates = [
      target,
      path.relative(root, absolute),
      path.relative(root, effect),
    ];
    return candidates.some(
      (candidate) =>
        subtreePatterns.some((glob) => glob.test(candidate)) ||
        (filePatterns.some((glob) => glob.test(candidate)) &&
          !allowedPatterns.some((glob) => glob.test(candidate))),
    );
  };
  if (input.include_ignored_files === true && protectedPatterns.length > NONE) {
    return deny(
      "Repository secret policy refuses searches that include ignored files.",
    );
  }
  for (const target of [
    payload.requested_path,
    payload.target_path,
    input.file_path,
    input.path,
    input.relative_path,
  ]) {
    if (typeof target === "string" && blocked(target)) {
      return deny("Repository secret policy refuses this protected path.");
    }
  }
  if (payload.tool_name === "Bash") {
    if (typeof input.command !== "string") {
      return deny("Invalid shell invocation; tool refused.");
    }
    // Metadata reveals filenames only. Chaining, redirection or substitution ends this carve-out.
    if (
      /^\s*(?:rtk\s+)?(?:\/[-\w/.]+\/)?git\s+(?:check-ignore|ls-files|status)\b[^\n;&|<>`$()]*$/u.test(
        input.command,
      )
    ) {
      return;
    }
    // Bounded literal reference guard, including quoted snippets and assignments. It is not a shell AST.
    const text = input.command.replaceAll(/["']/gu, "");
    const tokens = text
      .split(/[\s;|&()=<>`,]+/u)
      .filter((token) => token !== "");
    if (tokens.some((token) => blocked(token))) {
      return deny(
        "Repository secret policy refuses shell references to protected paths.",
      );
    }
  }
}

const [, entry] = process.argv;
if (entry && import.meta.url === pathToFileURL(entry).href) {
  /** @type {object | undefined} */
  let result;
  try {
    const root = realpathSync(path.resolve(path.dirname(entry), ".."));
    result = decide(
      JSON.parse(readFileSync(STDIN_FD, "utf8")),
      JSON.parse(
        readFileSync(path.resolve(root, ".agents/agent-policy.json"), "utf8"),
      ),
      root,
    );
  } catch {
    result = deny(
      "Repository secret policy could not be loaded; tool refused.",
    );
  }
  if (result) {
    process.stdout.write(`${JSON.stringify(result)}\n`);
  }
}
