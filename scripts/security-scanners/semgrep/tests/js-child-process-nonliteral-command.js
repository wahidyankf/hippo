import { exec, execSync } from "node:child_process";
import * as cp from "node:child_process";

// ruleid: js-child-process-nonliteral-command
exec(command);

// ruleid: js-child-process-nonliteral-command
cp.execSync(`git log ${ref}`);

// ok: js-child-process-nonliteral-command
execSync("git status");

// ok: js-child-process-nonliteral-command
const hits = pattern.exec(text);

// ruleid: js-child-process-nonliteral-command
exec("git " + ref);

// ruleid: js-child-process-nonliteral-command
execSync("git " + ref);

// ok: js-child-process-nonliteral-command
exec("git status");

// ok: js-child-process-nonliteral-command
exec('echo "quoted"');
