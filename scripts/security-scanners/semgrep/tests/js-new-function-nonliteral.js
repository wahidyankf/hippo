// ruleid: js-new-function-nonliteral
const body = new Function(source);

// ruleid: js-new-function-nonliteral
const pair = new Function("a", source);

// ok: js-new-function-nonliteral
const literal = new Function("a", "return a");

// ok: js-new-function-nonliteral
const plain = () => 1;

// ruleid: js-new-function-nonliteral
const sum = new Function("return " + x);

// ruleid: js-new-function-nonliteral
const withParams = new Function(params, "return 1");

// ok: js-new-function-nonliteral
const adder = new Function("a", "b", "return a + b");
