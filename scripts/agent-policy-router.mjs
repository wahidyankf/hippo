// Transport only: each physical destination owns the decision returned by its endpoint.
import { existsSync, readFileSync, realpathSync, statSync } from "node:fs";
import path from "node:path";
import { spawnSync } from "node:child_process";
import { pathToFileURL } from "node:url";

/** @typedef {Record<string, unknown>} Obj */

/**
 * One normalized destination for a tool call. The endpoint of its physical repository decides it.
 *
 * @typedef {object} Call
 * @property {number} version
 * @property {string} tool_name
 * @property {string} native_tool_name
 * @property {string} session_cwd
 * @property {string | undefined} session_root
 * @property {string | undefined} repo_root
 * @property {string | undefined} requested_path
 * @property {string | undefined} target_path
 * @property {string} [transport]
 * @property {string} [target_kind]
 * @property {string} [source_path]
 * @property {Obj} tool_input
 * @property {Obj} [operation_arguments]
 */

const NONE = 0;
const ONE = 1;
const PAIR = 2;
const VERSION_1 = 1;
const VERSION_2 = 2;
const MAX_BATCH = 4096;
const MAX_BUFFER_BYTES = 1_048_576;
const GIT_TIMEOUT_MS = 5000;
const ENDPOINT_TIMEOUT_MS = 10_000;
const STDIN_FD = 0;
const SERENA_NAME = /^mcp__serena__[A-Za-z0-9]+(?:_[A-Za-z0-9]+)*$/u;
const SAFE_ARG = /^[A-Za-z0-9_@%+=:,./-]+$/u;
const SINGLE_QUOTE = /'/gu;
// One literal absolute cd is supported; a second cd anywhere else in the command is refused.
const CD_PREFIX =
  /^\s*cd\s+(?:"(?<dq>\/[^"$`\\]+)"|'(?<sq>\/[^']+)'|(?<bare>\/[-/._\w]+))\s*&&/u;
const CD_LATER = /(?<before>^|[\s;|&()])cd\s+/u;
const LEADING_CD = /^\s*cd\s+/u;
const PATCH_DESTINATION =
  /^\*\*\* (?:(?:Update|Add|Delete) File|Move to): (?<path>.+)$/gmu;
const SHELL_BRACKET = /[*?[{]/u;
const LOCAL_BINDING_TEXT =
  /agent-policy-(?:router|hook)|run-policy-hook\.sh[^\n]*agent-policy/u;
const LOCAL_CLIENT_TEXT = /agent-policy-client\.ts/u;
const POLICY_FILE = ".agents/agent-policy.json";
const DECISIONS = new Set(["deny", "allow", "ask"]);
const HARNESSES = new Set(["claude", "codex", "opencode", "commandcode"]);
const SCOPES = new Set(["global", "external", "local"]);
const EFFECT_KINDS = new Set(["namespace", "dereference"]);
const MEMORY_TOOLS = new Set([
  "read_memory",
  "write_memory",
  "edit_memory",
  "delete_memory",
  "rename_memory",
  "list_memories",
]);
const NAMESPACE_TOOLS = new Set(["delete_memory", "rename_memory"]);
const COMMANDCODE_LOCAL = new Set([
  "shell_command",
  "read_file",
  "read_multiple_files",
  "read_directory",
  "write_file",
  "edit_file",
  "grep",
  "glob",
]);
const BINDINGS = new Map([
  ["claude", [".claude/settings.json"]],
  ["codex", [".codex/hooks.json"]],
  ["opencode", [".opencode/plugins/agent-policy.ts"]],
  ["commandcode", [".commandcode/settings.json"]],
]);
const NAMES = new Map([
  ["exec_command", "Bash"],
  ["shell_command", "Bash"],
  ["bash", "Bash"],
  ["shell", "Bash"],
  ["read_file", "Read"],
  ["read_multiple_files", "Read"],
  ["read_directory", "Read"],
  ["read", "Read"],
  ["write_file", "Write"],
  ["write", "Write"],
  ["edit_file", "Edit"],
  ["edit", "Edit"],
  ["grep", "Grep"],
  ["glob", "Glob"],
  ["multiedit", "MultiEdit"],
  ["apply_patch", "Edit"],
]);

/**
 * @param {string} reason
 * @returns {Obj}
 */
export function denial(reason) {
  return {
    hookSpecificOutput: {
      hookEventName: "PreToolUse",
      permissionDecision: "deny",
      permissionDecisionReason: reason,
    },
  };
}

/**
 * @param {string} text
 * @returns {unknown}
 */
export function parseJson(text) {
  return JSON.parse(text);
}

/**
 * @param {unknown} name
 * @returns {boolean}
 */
export function isSerenaTool(name) {
  // Native server keys preserve double separators; installed Serena names have single-underscore words.
  return typeof name === "string" && SERENA_NAME.test(name);
}

/**
 * @param {string} target
 * @returns {string}
 */
export function physicalPath(target) {
  let parent = path.resolve(target);
  /** @type {string[]} */
  const suffix = [];
  while (!existsSync(parent)) {
    const next = path.dirname(parent);
    if (next === parent) {
      throw new Error("Path cannot be resolved");
    }
    const separator = next.endsWith("/") ? NONE : ONE;
    suffix.unshift(parent.slice(next.length + separator));
    parent = next;
  }
  return path.resolve(realpathSync(parent), ...suffix);
}

/**
 * @param {string} target
 * @returns {string | undefined}
 */
export function repositoryRoot(target) {
  let directory = physicalPath(target);
  while (!existsSync(directory)) {
    directory = path.dirname(directory);
  }
  if (!statSync(directory).isDirectory()) {
    directory = path.dirname(directory);
  }
  const result = spawnSync(
    "git",
    ["-C", directory, "rev-parse", "--show-toplevel"],
    {
      encoding: "utf8",
      timeout: GIT_TIMEOUT_MS,
      stdio: ["ignore", "pipe", "ignore"],
    },
  );
  if (result.status !== NONE || result.stdout === null) {
    return;
  }
  const top = result.stdout.trim();
  return top ? realpathSync(top) : undefined;
}

/**
 * @param {unknown} value
 * @returns {value is Obj}
 */
function isRecordValue(value) {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

/**
 * @param {unknown} value
 * @returns {Obj}
 */
function record(value) {
  if (!isRecordValue(value)) {
    throw new Error("Invalid object");
  }
  return value;
}

/**
 * @param {unknown} arg
 * @returns {string}
 */
function quote(arg) {
  if (typeof arg !== "string") {
    throw new TypeError("Invalid argv");
  }
  return SAFE_ARG.test(arg)
    ? arg
    : `'${arg.replaceAll(SINGLE_QUOTE, String.raw`'\''`)}'`;
}

/**
 * Installed Command Code combines both entry families, including JSON array strings.
 *
 * @param {unknown} entry
 * @returns {unknown[]}
 */
function expandEntry(entry) {
  if (Array.isArray(entry)) {
    return entry;
  }
  if (typeof entry === "string" && entry.trim().startsWith("[")) {
    try {
      const parsed = parseJson(entry);
      if (Array.isArray(parsed)) {
        return parsed;
      }
    } catch {
      // A non-array string remains a native path or glob entry.
    }
  }
  return [entry];
}

/**
 * @param {Obj} input
 * @returns {string[]}
 */
function nativeReadEntries(input) {
  /** @type {string[]} */
  const result = [];
  for (const entry of [
    input.file_path ?? input.path,
    input.paths ?? input.include,
  ]) {
    for (const item of expandEntry(entry)) {
      if (typeof item === "string" && item.trim().length > NONE) {
        result.push(item);
      }
    }
  }
  return result;
}

/**
 * @param {unknown} value
 * @returns {unknown[]}
 */
function pathList(value) {
  if (value === undefined || value === "") {
    return [undefined];
  }
  return Array.isArray(value) ? value : [value];
}

/**
 * @param {Obj} input
 * @param {string} tool
 * @returns {unknown}
 */
function pathValue(input, tool) {
  return (
    input.absolute_path ??
    input.absolutePath ??
    input.file_path ??
    input.filePath ??
    input.paths ??
    input.file_paths ??
    input.files ??
    input.path ??
    input.relative_path ??
    (tool === "Bash" ? undefined : input.directory)
  );
}

/**
 * @param {Obj} source
 * @param {string} startupCwd
 * @returns {string}
 */
function sessionDirectory(source, startupCwd) {
  const sessionInput = source.session_cwd ?? source.cwd ?? startupCwd;
  if (typeof sessionInput !== "string") {
    throw new TypeError("Invalid session directory");
  }
  return physicalPath(sessionInput);
}

/**
 * @param {Obj} input
 * @param {string} tool
 * @param {string} session
 * @returns {string}
 */
function requestedDirectory(input, tool, session) {
  const requested =
    input.cwd ??
    input.workdir ??
    (tool === "Bash" ? input.directory : undefined) ??
    session;
  if (typeof requested !== "string" || !requested) {
    throw new TypeError("Invalid working directory");
  }
  return physicalPath(path.resolve(session, requested));
}

/**
 * Appends argv-style arguments to a shell command, unless the canonical v1 transport already carries them.
 *
 * @param {Obj} source
 * @param {Obj} input
 * @param {string} command
 * @returns {string}
 */
function withArguments(source, input, command) {
  if (input.args === undefined) {
    return command;
  }
  if (!Array.isArray(input.args)) {
    throw new TypeError("Invalid argv");
  }
  const canonical =
    source.version === VERSION_1 &&
    source.tool_name === "Bash" &&
    typeof source.native_tool_name === "string";
  if (input.args.length > NONE && !canonical) {
    return `${command} ${input.args.map((arg) => quote(arg)).join(" ")}`;
  }
  return command;
}

/**
 * The directory a shell command runs in: its one literal absolute cd, or the current working directory.
 *
 * @param {string} command
 * @param {string} cwd
 * @returns {string}
 */
function leadingDirectory(command, cwd) {
  const cd = CD_PREFIX.exec(command);
  if (
    LEADING_CD.test(command) &&
    (!cd || CD_LATER.test(command.slice(cd[NONE].length)))
  ) {
    throw new Error("Unsupported leading directory change");
  }
  if (!cd?.groups) {
    return cwd;
  }
  const target = cd.groups.dq ?? cd.groups.sq ?? cd.groups.bare;
  if (target === undefined) {
    throw new Error("Invalid directory change");
  }
  return physicalPath(target);
}

/**
 * @param {Obj} source
 * @param {Obj} input
 * @param {string} cwd
 * @returns {{ command: string, cwd: string }}
 */
function shellCall(source, input, cwd) {
  const rawCommand = input.command ?? input.cmd;
  if (typeof rawCommand !== "string" || !rawCommand) {
    throw new Error("Missing command");
  }
  const command = withArguments(source, input, rawCommand);
  const directory = leadingDirectory(command, cwd);
  if (!existsSync(directory) || !statSync(directory).isDirectory()) {
    throw new Error("Working directory unavailable");
  }
  return { command, cwd: directory };
}

/**
 * @param {Obj} input
 * @returns {string[]}
 */
function patchDestinations(input) {
  // Codex's native PreToolUse wire payload carries apply_patch text as command.
  const patch = input.patch ?? input.patchText ?? input.input ?? input.command;
  if (typeof patch !== "string") {
    throw new TypeError("Missing patch");
  }
  const destinations = [...patch.matchAll(PATCH_DESTINATION)].map(
    (match) => match.groups?.path ?? "",
  );
  if (destinations.length === NONE) {
    throw new Error("Patch has no destinations");
  }
  return destinations;
}

/**
 * @param {Obj} input
 * @param {string} nativeName
 * @returns {string[] | undefined}
 */
function nativeReadCall(input, nativeName) {
  const nativeRead =
    nativeName === "read_file" &&
    [input.file_path, input.path, input.paths, input.include].some(
      (entry) => entry !== undefined,
    );
  return nativeRead ? nativeReadEntries(input) : undefined;
}

/**
 * @param {Obj} input
 * @param {string} nativeName
 * @param {string} cwd
 * @param {string[] | undefined} entries
 * @returns {string}
 */
function multiRootDirectory(input, nativeName, cwd, entries) {
  const multiRoot = input.target_directory ?? input.targetDirectory;
  const nativeBatch =
    entries !== undefined &&
    (entries.length > ONE || SHELL_BRACKET.test(entries[NONE] ?? ""));
  if (
    (nativeName !== "read_multiple_files" && !nativeBatch) ||
    multiRoot === undefined
  ) {
    return cwd;
  }
  if (typeof multiRoot !== "string") {
    throw new TypeError("Invalid multi-file directory");
  }
  return physicalPath(path.resolve(cwd, multiRoot));
}

/**
 * @param {unknown} value
 * @param {Obj} input
 * @param {string} nativeName
 * @param {string} cwd
 * @returns {unknown}
 */
function withReadDefault(value, input, nativeName, cwd) {
  if (nativeName !== "read_multiple_files") {
    return value;
  }
  const multiRoot = input.target_directory ?? input.targetDirectory;
  return value ?? input.include ?? (multiRoot === undefined ? undefined : cwd);
}

/**
 * @param {unknown} payload
 * @param {string} [startupCwd]
 * @returns {Call[]}
 */
export function normalize(payload, startupCwd = process.cwd()) {
  const source = record(payload);
  const native = source.tool_name ?? source.toolName ?? source.tool;
  if (typeof native !== "string" || !native) {
    throw new Error("Missing tool");
  }
  const parts = native.split(".");
  const nativeName = parts[parts.length - ONE] ?? native;
  const rawInput = source.tool_input ?? source.input ?? source.arguments ?? {};
  /** @type {Obj} */
  const input =
    nativeName === "apply_patch" && typeof rawInput === "string"
      ? { patch: rawInput }
      : record(rawInput);
  const tool = NAMES.get(nativeName) ?? native;
  const session = sessionDirectory(source, startupCwd);
  let cwd = requestedDirectory(input, tool, session);
  /** @type {string | undefined} */
  let shell;
  if (tool === "Bash") {
    const { command, cwd: directory } = shellCall(source, input, cwd);
    shell = command;
    cwd = directory;
  }
  const entries = nativeReadCall(input, nativeName);
  /** @type {unknown} */
  let value = entries ?? pathValue(input, tool);
  cwd = multiRootDirectory(input, nativeName, cwd, entries);
  value = withReadDefault(value, input, nativeName, cwd);
  if (nativeName === "apply_patch") {
    value = patchDestinations(input);
  }
  const paths = pathList(value);
  if (paths.length === NONE) {
    throw new Error("Empty paths");
  }
  return paths.map((item) => {
    if (item !== undefined && typeof item !== "string") {
      throw new TypeError("Invalid path");
    }
    const requested = item === undefined ? undefined : path.resolve(cwd, item);
    const target = requested === undefined ? cwd : physicalPath(requested);
    return {
      version: VERSION_1,
      tool_name: tool,
      native_tool_name: native,
      session_cwd: session,
      session_root: repositoryRoot(session),
      repo_root: repositoryRoot(target),
      requested_path: requested,
      target_path: requested === undefined ? undefined : target,
      tool_input: {
        ...input,
        ...(tool === "Bash" ? { command: shell } : {}),
        workdir: cwd,
        ...(requested === undefined ? {} : { file_path: target }),
      },
    };
  });
}

/**
 * @param {unknown} descriptor
 * @param {string} tool
 * @param {Obj} operationArguments
 * @param {string} session
 * @param {string | undefined} sessionRoot
 * @returns {Call}
 */
function memoryCall(
  descriptor,
  tool,
  operationArguments,
  session,
  sessionRoot,
) {
  const entry = record(descriptor);
  if (Object.keys(entry).toSorted().join(",") !== "kind,path") {
    throw new Error("Invalid memory effect");
  }
  const { kind, path: source } = entry;
  if (
    typeof source !== "string" ||
    !path.isAbsolute(source) ||
    source.includes("\0") ||
    typeof kind !== "string" ||
    !EFFECT_KINDS.has(kind) ||
    (kind === "namespace" && !NAMESPACE_TOOLS.has(tool)) ||
    (tool === "delete_memory" && kind !== "namespace")
  ) {
    throw new Error("Invalid memory effect");
  }
  /** @type {string | undefined} */
  let directory;
  /** @type {string} */
  let target;
  if (kind === "namespace") {
    directory = physicalPath(path.dirname(source));
    target = path.join(directory, path.basename(source));
  } else {
    target = physicalPath(source);
  }
  return {
    version: VERSION_2,
    transport: "serena-memory",
    tool_name: tool,
    native_tool_name: tool,
    session_cwd: session,
    session_root: sessionRoot,
    repo_root: repositoryRoot(directory ?? target),
    target_kind: kind,
    source_path: source,
    requested_path: target,
    target_path: target,
    operation_arguments: operationArguments,
    tool_input: { ...operationArguments, workdir: session, file_path: target },
  };
}

/**
 * @param {unknown} project
 * @param {unknown} tool
 * @param {unknown} args
 * @param {unknown} descriptors
 * @returns {Call[]}
 */
export function normalizeMemoryTargets(project, tool, args, descriptors) {
  if (
    typeof project !== "string" ||
    !path.isAbsolute(project) ||
    typeof tool !== "string" ||
    !MEMORY_TOOLS.has(tool) ||
    !Array.isArray(descriptors) ||
    descriptors.length === NONE ||
    descriptors.length > MAX_BATCH
  ) {
    throw new Error("Invalid memory transport");
  }
  const operationArguments = record(args);
  const session = physicalPath(project);
  const sessionRoot = repositoryRoot(session);
  if (session !== sessionRoot) {
    throw new Error("Invalid memory project");
  }
  return descriptors.map((descriptor) =>
    memoryCall(descriptor, tool, operationArguments, session, sessionRoot),
  );
}

/**
 * @param {Obj} envelope
 * @returns {Call[]}
 */
function memoryEnvelope(envelope) {
  const { invocations } = envelope;
  if (
    envelope.version !== VERSION_2 ||
    envelope.transport !== "serena-memory" ||
    !Array.isArray(invocations) ||
    invocations.length === NONE ||
    invocations.length > MAX_BATCH
  ) {
    throw new Error("Invalid memory envelope");
  }
  return invocations.map((item) => {
    const invocation = record(item);
    if (
      invocation.version !== VERSION_2 ||
      invocation.transport !== "serena-memory" ||
      invocation.native_tool_name !== invocation.tool_name
    ) {
      throw new Error("Invalid memory invocation");
    }
    const [canonical] = normalizeMemoryTargets(
      invocation.session_cwd,
      invocation.tool_name,
      invocation.operation_arguments,
      [{ kind: invocation.target_kind, path: invocation.source_path }],
    );
    if (
      invocation.session_root !== canonical.session_root ||
      invocation.repo_root !== canonical.repo_root ||
      invocation.requested_path !== canonical.requested_path ||
      invocation.target_path !== canonical.target_path
    ) {
      throw new Error("Forged memory destination");
    }
    return canonical;
  });
}

/**
 * @param {unknown} payload
 * @returns {Call[]}
 */
export function normalizeEndpointInvocation(payload) {
  const envelope = record(payload);
  if (envelope.version === VERSION_2 || envelope.transport !== undefined) {
    return memoryEnvelope(envelope);
  }
  const { invocations } = envelope;
  if (envelope.version === VERSION_1 && Array.isArray(invocations)) {
    /** @type {Call[]} */
    const calls = [];
    for (const invocation of invocations) {
      calls.push(...normalize(invocation));
    }
    return calls;
  }
  return normalize(envelope);
}

/**
 * @param {string | undefined} root
 * @param {string | undefined} harness
 * @param {string} nativeTool
 * @returns {boolean}
 */
export function hasLocalBinding(root, harness, nativeTool) {
  if (!root || !existsSync(path.join(root, "scripts/agent-policy-hook.sh"))) {
    return false;
  }
  // Command Code's native shell/file families defer locally; MCP uses the global mod.
  if (harness === "commandcode" && !COMMANDCODE_LOCAL.has(nativeTool)) {
    return false;
  }
  return (BINDINGS.get(harness ?? "") ?? []).some((binding) => {
    try {
      const text = readFileSync(path.join(root, binding), "utf8");
      if (binding.endsWith(".json")) {
        parseJson(text);
      }
      return (
        LOCAL_BINDING_TEXT.test(text) ||
        (harness === "opencode" && LOCAL_CLIENT_TEXT.test(text))
      );
    } catch {
      return false;
    }
  });
}

/**
 * Returns the decision when the endpoint refuses or asks; undefined when it allows.
 *
 * @param {string} text
 * @returns {Obj | undefined}
 */
function decisionOf(text) {
  const decision = record(parseJson(text));
  const output = record(decision.hookSpecificOutput);
  if (
    output.hookEventName !== "PreToolUse" ||
    typeof output.permissionDecision !== "string" ||
    !DECISIONS.has(output.permissionDecision)
  ) {
    throw new Error("Invalid decision");
  }
  return output.permissionDecision === "deny" ||
    output.permissionDecision === "ask"
    ? decision
    : undefined;
}

/**
 * @param {string} root
 * @param {unknown} payload
 * @param {{ harness?: string }} [options]
 * @returns {Obj | undefined}
 */
export function evaluateEndpoint(root, payload, { harness } = {}) {
  const endpoint = path.join(root, "scripts/agent-policy-hook.sh");
  if (!existsSync(endpoint)) {
    return existsSync(path.join(root, POLICY_FILE))
      ? denial("Destination policy endpoint is unavailable; tool refused.")
      : undefined;
  }
  const result = spawnSync(
    "bash",
    [endpoint, ...(harness === undefined ? [] : ["--harness", harness])],
    {
      cwd: root,
      input: JSON.stringify(payload),
      encoding: "utf8",
      timeout: ENDPOINT_TIMEOUT_MS,
      maxBuffer: MAX_BUFFER_BYTES,
      env: { ...process.env, CLAUDE_PROJECT_DIR: root },
      stdio: ["pipe", "pipe", "ignore"],
    },
  );
  if (result.error || result.status !== NONE) {
    return denial("Destination policy endpoint failed; tool refused.");
  }
  if (!result.stdout.trim()) {
    return;
  }
  try {
    return decisionOf(result.stdout);
  } catch {
    return denial(
      "Destination policy returned an invalid decision; tool refused.",
    );
  }
}

/**
 * @param {Call[]} targets
 * @returns {unknown}
 */
function destinationPayload(targets) {
  return targets.length === ONE
    ? targets[NONE]
    : { version: VERSION_1, invocations: targets };
}

/**
 * @param {Call[]} calls
 * @param {{ harness?: string }} [options]
 * @returns {Obj | undefined}
 */
export function evaluateDestinations(calls, { harness } = {}) {
  const memory = calls.some((call) => call.version === VERSION_2);
  if (
    memory &&
    calls.some(
      (call) =>
        call.version !== VERSION_2 || call.transport !== "serena-memory",
    )
  ) {
    return denial("Invalid mixed memory invocation batch; tool refused.");
  }
  /** @type {Map<string, Call[]>} */
  const roots = new Map();
  /** @type {Set<string>} */
  const seen = new Set();
  for (const call of calls) {
    if (!call.repo_root) {
      continue;
    }
    const key = [
      call.repo_root,
      call.target_kind ?? "",
      call.target_path ?? "",
    ].join("\0");
    if (seen.has(key)) {
      continue;
    }
    seen.add(key);
    const bucket = roots.get(call.repo_root) ?? [];
    bucket.push(call);
    roots.set(call.repo_root, bucket);
  }
  // Destinations are checked in order; the first refusal decides the call.
  for (const [root, targets] of roots) {
    const payload = memory
      ? { version: VERSION_2, transport: "serena-memory", invocations: targets }
      : destinationPayload(targets);
    const result = evaluateEndpoint(root, payload, { harness });
    if (result) {
      return result;
    }
  }
}

/**
 * @param {Call} call
 * @param {string} scope
 * @param {string | undefined} owner
 * @param {string | undefined} harness
 * @returns {boolean}
 */
function selectsCall(call, scope, owner, harness) {
  if (!call.repo_root) {
    return false;
  }
  // A native local binding owns only its physical checkout; the global transport handles B.
  if (scope === "local" && call.repo_root !== owner) {
    return false;
  }
  return !(
    scope === "external" &&
    call.repo_root === owner &&
    hasLocalBinding(owner, harness, call.native_tool_name)
  );
}

/**
 * @param {unknown} payload
 * @param {{ scope?: string, harness?: string, startupCwd?: string }} [options]
 * @returns {Obj | undefined}
 */
export function route(
  payload,
  { scope = "global", harness, startupCwd = process.cwd() } = {},
) {
  try {
    if (!SCOPES.has(scope)) {
      throw new Error("Invalid scope");
    }
    if (harness !== undefined && !HARNESSES.has(harness)) {
      throw new Error("Invalid harness");
    }
    const calls = normalize(payload, startupCwd);
    if (harness !== "opencode" && isSerenaTool(calls[NONE].native_tool_name)) {
      return;
    }
    const owner = calls[NONE].session_root;
    const selected = calls.filter((call) =>
      selectsCall(call, scope, owner, harness),
    );
    return evaluateDestinations(selected, { harness });
  } catch {
    return denial(
      "Policy router could not normalize this invocation; tool refused.",
    );
  }
}

/**
 * @param {string[]} args
 * @returns {{ scope?: string, harness?: string, startupCwd?: string }}
 */
function parseOptions(args) {
  /** @type {{ scope?: string, harness?: string, startupCwd?: string }} */
  const options = {};
  for (let i = 0; i < args.length; i += PAIR) {
    const flag = args[i];
    const value = args[i + ONE];
    if (!["--scope", "--harness", "--session-cwd"].includes(flag) || !value) {
      throw new Error("Invalid option");
    }
    if (flag === "--session-cwd") {
      options.startupCwd = value;
    } else if (flag === "--scope") {
      options.scope = value;
    } else {
      options.harness = value;
    }
  }
  return options;
}

function runCli() {
  /** @type {Obj | undefined} */
  let result;
  try {
    const options = parseOptions(process.argv.slice(PAIR));
    result = route(parseJson(readFileSync(STDIN_FD, "utf8")), options);
  } catch {
    result = denial("Policy router received invalid input; tool refused.");
  }
  if (result) {
    process.stdout.write(`${JSON.stringify(result)}\n`);
  }
}

const [, entry] = process.argv;
if (entry && import.meta.url === pathToFileURL(entry).href) {
  runCli();
}
