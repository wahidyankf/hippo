// Generate this machine's agent adapters when a Pi session starts. The script reports its own failure as one warning
// and exits 0, and a session start never fails because of it.
import { spawn } from "node:child_process";
import { fileURLToPath } from "node:url";

const WARNING_TIMEOUT_MS = 120_000;

const script = fileURLToPath(
  new URL("../../scripts/generate-local-adapters.sh", import.meta.url),
);

/**
 * The part of Pi's session context this extension reads.
 *
 * @typedef {object} SessionContext
 * @property {boolean} hasUI
 * @property {{ notify: (message: string, level: string) => void }} ui
 */

/**
 * The part of Pi's extension API this file calls.
 *
 * @typedef {object} PiApi
 * @property {(name: "session_start", handler: (event: unknown, ctx: SessionContext) => Promise<void>) => void} on
 */

/**
 * Runs the generator and resolves with the warning it wrote to stderr, or "" when it wrote none.
 *
 * @returns {Promise<string>}
 */
function generate() {
  return new Promise((resolve) => {
    const child = spawn("bash", [script], {
      stdio: ["ignore", "ignore", "pipe"],
      timeout: WARNING_TIMEOUT_MS,
    });
    let stderr = "";
    /** @type {(chunk: Buffer) => void} */
    const collect = (chunk) => {
      stderr += chunk.toString();
    };
    child.stderr.on("data", collect);
    child.once("error", () => {
      resolve(stderr.trim());
    });
    child.once("close", () => {
      resolve(stderr.trim());
    });
  });
}

/**
 * @param {PiApi} pi
 * @returns {void}
 */
export default function generateAdapters(pi) {
  pi.on("session_start", async (_event, ctx) => {
    const warning = await generate();
    if (warning && ctx.hasUI) {
      ctx.ui.notify(warning, "warning");
    }
  });
}
