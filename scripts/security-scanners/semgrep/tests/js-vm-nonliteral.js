import vm from "node:vm";

// ruleid: js-vm-nonliteral
vm.runInNewContext(code, sandbox);

// ruleid: js-vm-nonliteral
vm.runInThisContext(code);

// ok: js-vm-nonliteral
vm.runInNewContext("1 + 1", sandbox);

// ok: js-vm-nonliteral
JSON.stringify(sandbox);

// ruleid: js-vm-nonliteral
vm.runInNewContext("1" + code);

// ruleid: js-vm-nonliteral
new vm.Script("1" + code);

// ok: js-vm-nonliteral
new vm.Script("1 + 1");
