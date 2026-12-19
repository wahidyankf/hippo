// Generate this machine's agent adapters when OpenCode loads this project and when it creates a session here. The script
// bounds its own wait, reports its failure as one warning, and exits 0, so nothing here waits for it.
import { spawn } from "node:child_process";
import { fileURLToPath } from "node:url";

const SUCCESS_STATUS = 0;

const script = fileURLToPath(
  new URL("../../scripts/generate-local-adapters.sh", import.meta.url),
);

interface Events {
  readonly subscribe: (filter: {
    readonly types: readonly string[];
  }) => AsyncIterable<unknown>;
}

interface PluginSetup {
  readonly event: Events;
}

/**
 * Runs the generator and resolves with the warning it reported: its stderr, or why it failed when it wrote none.
 *
 * @returns {Promise<string>}
 */
async function runGenerator(): Promise<string> {
  const warning = await new Promise<string>((resolve) => {
    const child = spawn("bash", [script], {
      stdio: ["ignore", "ignore", "pipe"],
    });
    let stderr = "";
    child.stderr.setEncoding("utf8");
    child.stderr.on("data", (chunk: string) => {
      stderr += chunk;
    });
    child.once("error", (error: unknown) => {
      resolve(
        stderr.trim() ||
          (error instanceof Error ? error.message : String(error)),
      );
    });
    child.once("close", (code: number | null) => {
      resolve(
        stderr.trim() ||
          (code === SUCCESS_STATUS
            ? ""
            : `generator exited with status ${String(code)}`),
      );
    });
  });
  return warning;
}

function reportStopped(error: unknown): void {
  // oxlint-disable-next-line no-console -- the host log is the only place this warning can go.
  console.warn(
    `warning: adapter generation stopped watching: ${String(error)}`,
  );
}

// Background tasks stay referenced here, so every promise they return is handled.
const background: Promise<void>[] = [];

const generateAdapters = {
  id: "generate-adapters",
  setup: async ({ event }: PluginSetup): Promise<void> => {
    let running = false;
    const generate = async (_trigger?: unknown): Promise<void> => {
      if (running) {
        return;
      }
      running = true;
      try {
        const warning = await runGenerator();
        if (warning) {
          // oxlint-disable-next-line no-console -- the host log is the only place a generator warning can go.
          console.warn(warning);
        }
      } finally {
        running = false;
      }
    };
    const generateLogged = async (trigger?: unknown): Promise<void> => {
      try {
        await generate(trigger);
      } catch (error: unknown) {
        reportStopped(error);
      }
    };
    const watchLogged = async (): Promise<void> => {
      try {
        for await (const created of event.subscribe({
          types: ["session.created"],
        })) {
          await generateLogged(created);
        }
      } catch (error: unknown) {
        reportStopped(error);
      }
    };
    // OpenCode can create a project's first session before it loads the project's plugins, so loading generates too.
    background.push(generateLogged(), watchLogged());
  },
};

export default generateAdapters;
