// Unit tests for internal/graph/script.js.
//
// The file is a browser IIFE embedded verbatim with //go:embed, so it touches
// document the moment it loads. The shim below provides the smallest document
// that lets the top-level initialisation finish, plus a deterministic
// getComputedTextLength so the truncation branch is driven by a width we
// control rather than by a font we do not have.
//
// Everything here runs against the real file. No logic is copied.

const assert = require("node:assert/strict");
const path = require("node:path");
const test = require("node:test");

const GLYPH = 7; // what fit() assumes for a character
const WIDE = 21; // what a test uses to say "this glyph is wider"

// The real element measures itself and its tspan children, because
// getComputedTextLength returns the width of the laid-out subtree. setParts
// writes into tspans, so a shim that tracked only textContent would measure an
// empty string and never reach a truncation.
function makeElement() {
  let own = "";
  const children = [];
  const el = {
    get textContent() {
      return own + children.map((child) => child.textContent).join("");
    },
    set textContent(value) {
      own = String(value ?? "");
      children.length = 0;
    },
    dataset: {},
    style: {},
    className: "",
    get children() {
      return children;
    },
    appendChild(child) {
      children.push(child);
      return child;
    },
    append(...nodes) {
      children.push(...nodes);
    },
    prepend(child) {
      children.unshift(child);
    },
    replaceChildren() {
      own = "";
      children.length = 0;
    },
    remove() {},
    setAttribute() {},
    removeAttribute() {},
    getAttribute(name) {
      return name === "viewBox" ? "0 0 1000 600" : "0";
    },
    addEventListener() {},
    querySelector() {
      return null;
    },
    querySelectorAll() {
      return [];
    },
    classList: { add() {}, remove() {}, toggle() {}, contains: () => false },
    getBoundingClientRect: () => ({ width: 1000, height: 600, top: 0, left: 0 }),
  };
  Object.defineProperty(el, "getComputedTextLength", {
    value() {
      let width = 0;
      for (const character of String(el.textContent || "")) {
        width += /[\u4e00-\u9fff]/.test(character) ? WIDE : GLYPH;
      }
      return width;
    },
  });
  return el;
}

globalThis.document = {
  documentElement: makeElement(),
  getElementById(id) {
    const el = makeElement();
    if (id === "graph-data") el.textContent = '{"files":[]}';
    if (id === "footer") el.dataset = { top: "0", bottom: "100" };
    return el;
  },
  createElementNS: () => makeElement(),
  createElement: () => makeElement(),
  querySelector: () => null,
  querySelectorAll: () => [],
  addEventListener() {},
};
globalThis.window = {};
globalThis.Event = class {
  constructor(type) {
    this.type = type;
  }
};
globalThis.MouseEvent = globalThis.Event;

const js = require(path.join(__dirname, "script.js"));

// --- pure string and structure helpers -------------------------------------

test("fit truncates to the width it is given and marks the cut", () => {
  // 50px holds floor((50-8)/7) = 6 glyphs, so a 10-glyph input keeps 5 plus an
  // ellipsis and stays inside the budget.
  assert.equal(js.fit("abcdefghij", 50), "abcde\u2026");
  assert.equal(js.fit("abc", 100), "abc");
});

test("fit gives up on a frame too narrow to hold two glyphs", () => {
  assert.equal(js.fit("abcdef", 20), "");
  // floor((21-8)/7) = 1, below the two-glyph floor.
  assert.equal(js.fit("ab", 21), "");
  // floor((22-8)/7) = 2: two glyphs now fit, so 'ab' survives whole and 'abc'
  // loses its last character.
  assert.equal(js.fit("ab", 22), "ab");
  assert.equal(js.fit("abc", 22), "a\u2026");
});

test("fit counts characters, not bytes, so an emoji is not split", () => {
  const input = "\u{1F600}".repeat(8);
  assert.equal(js.fit(input, 50), "\u{1F600}".repeat(5) + "\u2026");
});

test("name appends the ordinal only when one is set", () => {
  assert.equal(js.name({ name: "cart.open" }), "cart.open");
  assert.equal(js.name({ name: "cart.open", ordinal: 3 }), "cart.open #3");
  assert.equal(js.name({}), "(unnamed event)");
});

test("nameSeed is pinned, not merely well-formed", () => {
  // A changed FNV prime or offset basis still yields four decimals, so these
  // values are asserted exactly; a format check alone would let it drift.
  assert.equal(js.nameSeed(""), "0.6261");
  assert.equal(js.nameSeed("cart.open"), "0.2479");
  assert.equal(js.nameSeed("payment.attempt"), "0.1750");
  assert.equal(js.nameSeed("cart.open"), "0.2479", "must be deterministic");
  assert.notEqual(js.nameSeed("a"), js.nameSeed("b"));
});

test("signatureText shows the overflow count only when there is one", () => {
  assert.equal(js.signatureText("f@a.go:1", 0), "f@a.go:1");
  assert.equal(js.signatureText("f@a.go:1", 2), "f@a.go:1 (+2)");
});

test("stackLabelParts prefers file:line, falls back to line, then to the name", () => {
  assert.deepEqual(js.stackLabelParts({ location: { func: "F", file: "a.go" } }, 12), ["F", "@", "a.go:12"]);
  assert.deepEqual(js.stackLabelParts({ location: { func: "F", file: "a.go" } }, 0), ["F", "@", "a.go"]);
  assert.deepEqual(js.stackLabelParts({ location: { func: "F" } }, 9), ["F", " \u00b7 ", "line 9"]);
  assert.deepEqual(js.stackLabelParts({ location: {}, name: "ev" }, 0), ["ev", "", ""]);
});

test("stackLabel joins the parts into one label", () => {
  assert.equal(js.stackLabel({ location: { func: "F", file: "a.go" } }, 12), "F@a.go:12");
  assert.equal(js.stackLabel({ location: {}, name: "ev" }, 0), "ev");
});

test("commonStackLine keeps a line only when every sample agrees", () => {
  assert.equal(js.commonStackLine([{ line: 5 }, { line: 5 }]), 5);
  assert.equal(js.commonStackLine([{ line: 5 }, { line: 6 }]), "");
  assert.equal(js.commonStackLine([{ line: 0 }, { line: 0 }]), "");
  assert.equal(js.commonStackLine([]), "");
});

test("baseName and shortFile drop the directory", () => {
  assert.equal(js.baseName("svc/cart.go"), "cart.go");
  assert.equal(js.baseName("cart.go"), "cart.go");
  assert.equal(js.shortFile("svc/cart.go", 22), "cart.go:22");
  assert.equal(js.shortFile("svc/cart.go", 0), "cart.go");
  assert.equal(js.shortFile("", 0), "");
});

test("sourceSummary lists the file before the function", () => {
  assert.equal(js.sourceSummary({ file: "svc/cart.go", line: 22, func: "Cart.Open" }), "cart.go:22 Cart.Open");
  assert.equal(js.sourceSummary({ func: "Cart.Open" }), "Cart.Open");
  assert.equal(js.sourceSummary(null), "");
});

test("sourceText lowercases everything it searches, stack included", () => {
  assert.equal(js.sourceText(null), "");
  assert.equal(js.sourceText({ func: "Cart.Open", file: "Svc/Cart.go", line: 22 }), "cart.open svc/cart.go 22");
  assert.equal(
    js.sourceText({ func: "Inner", file: "a.go", stack: [{ func: "Outer", file: "B.go" }] }),
    "inner a.go  outer b.go",
  );
});

test("indexStrings collects nested strings so search can reach them", () => {
  const terms = [];
  js.indexStrings({ a: "One", b: ["Two", { c: "Three" }], d: 4 }, terms);
  assert.deepEqual(terms, ["one", "two", "three"]);
  const strings = [];
  js.indexStrings("Plain", strings);
  assert.deepEqual(strings, ["plain"]);
});

test("pretty re-indents JSON without changing its value", () => {
  const input = '{"a":1,"b":[1,2],"c":{"d":"x"}}';
  const output = js.pretty(input);
  assert.deepEqual(JSON.parse(output), JSON.parse(input));
  assert.ok(output.split("\n").length > 1, "must actually add line breaks");
});

test("pretty leaves braces inside strings alone", () => {
  const input = '{"a":"}{\\"[]"}';
  assert.deepEqual(JSON.parse(js.pretty(input)), JSON.parse(input));
});

test("record picks the event a reference points at", () => {
  const scope = { events: [{ json: "first" }, { json: "second" }], close: "end", root: 1 };
  assert.equal(js.record(scope, 0).json, "first");
  assert.equal(js.record(scope, 1).json, "second");
  assert.equal(js.record(scope, 5), null);
  assert.equal(js.record({ events: [], close: "end" }, -1).json, "end");
  assert.equal(js.record({ events: [{ json: "root" }], root: 0 }, -1).json, "root");
  assert.equal(js.record({ events: [] }, -1), null);
});

test("isCodeFrame keys on the synthetic call marker, not on kind", () => {
  assert.equal(js.isCodeFrame({ synthetic: "call" }), true);
  assert.equal(js.isCodeFrame({ kind: "emit" }), false);
  assert.equal(js.isCodeFrame({ synthetic: "other" }), false);
});

test("visible rejects a missing scope and follows hide-PASS", () => {
  const file = { scopes: {} };
  assert.equal(js.visible(file, null), false);
  assert.equal(js.visible(file, { verdict: "PASS" }), true);
});

// The ruleFilter and verdict branches of visible() read module-scope bindings
// that only the controls write, so they cannot be driven from outside. They are
// covered by the browser walkthrough in the acceptance step instead; claiming
// them here would be the fake coverage this whole task exists to avoid.

// --- truncation, driven through the stubbed getComputedTextLength ----------

test("fitLabel leaves a label alone when it already fits", () => {
  const text = makeElement();
  js.fitLabel(text, "ab", 100, "");
  assert.equal(text.textContent, "ab");
});

test("fitLabel shortens in the middle of the room it was given", () => {
  const text = makeElement();
  // 101px holds floor((101-8)/7) = 13 glyphs, so a 20-glyph value is cut and
  // the kept prefix plus the ellipsis still fits.
  js.fitLabel(text, "a".repeat(20), 101, "");
  assert.ok(text.textContent.endsWith("\u2026"));
  assert.ok(text.getComputedTextLength() <= 101 - 8);
});

test("fitLabel keeps the tail when asked to", () => {
  const text = makeElement();
  js.fitLabel(text, "prefix--tail", 50, "", false, true);
  assert.ok(text.textContent.startsWith("\u2026"), "tail mode keeps the end");
  assert.ok(text.textContent.endsWith("tail"));
});

test("fitLabel drops an atomic label it cannot fit instead of truncating it", () => {
  const text = makeElement();
  js.fitLabel(text, "a".repeat(40), 50, "", true);
  assert.equal(text.textContent, "");
});

test("fitLabel gives up when one glyph plus the ellipsis is already too wide", () => {
  const text = makeElement();
  js.fitLabel(text, "a".repeat(40), 16, "");
  assert.equal(text.textContent, "");
});

test("truncatePart keeps a prefix when the budget allows one", () => {
  // 30 narrow glyphs need 210px; a 225px budget leaves 217px after the inset.
  const part = { value: "x".repeat(30), className: "sig" };
  const trimmed = js.truncatePart(makeElement(), [], part, 225);
  assert.ok(trimmed, "a usable budget keeps a prefix");
  assert.ok(trimmed.value.endsWith("\u2026"));
  assert.equal(trimmed.className, part.className);
});

test("truncatePart returns null when not even one glyph fits", () => {
  assert.equal(js.truncatePart(makeElement(), [], { value: "x".repeat(30) }, 20), null);
  assert.equal(js.truncatePart(makeElement(), [], { value: "x".repeat(30) }, 8), null);
});

test("truncatePart always appends the ellipsis, even when the value fits", () => {
  // Unreachable in the browser: the helper is only called once a label is
  // already known to be too wide. Recorded because a future caller that reached
  // it directly would get back a longer value than it passed in.
  const part = { value: "x".repeat(10) };
  assert.equal(js.truncatePart(makeElement(), [], part, 400).value, part.value + "\u2026");
});

test("truncatePart counts a wide glyph as wider than a narrow one", () => {
  const narrow = js.truncatePart(makeElement(), [], { value: "a".repeat(40) }, 200);
  const wide = js.truncatePart(makeElement(), [], { value: "\u4e2d".repeat(40) }, 200);
  assert.ok(narrow && wide, "both budgets are wide enough to keep a prefix");
  assert.ok(narrow.value.length > wide.value.length, "the same width keeps fewer wide glyphs");
});

test("applyFrameLabel keeps every part that fits and cuts the first that does not", () => {
  const text = makeElement();
  const width = 300;
  js.applyFrameLabel(text, [{ value: "ab" }, { value: "c".repeat(40) }], width);
  assert.ok(text.getComputedTextLength() <= width - 8, "must respect the budget");
  assert.ok(String(text.textContent).includes("\u2026"), "the oversized part is shortened");
  assert.ok(String(text.textContent).includes("ab"), "the part that fitted survives");
});

test("applyFrameLabel stops after the first part it had to cut", () => {
  const text = makeElement();
  js.applyFrameLabel(
    text,
    [
      { prefix: "", value: "aa" },
      { prefix: " \u00b7 ", value: "b".repeat(60) },
      { prefix: " \u00b7 ", value: "C".repeat(60) },
    ],
    200,
  );
  const shown = String(text.textContent);
  assert.ok(!shown.includes("C"), "parts after the cut are not rendered");
  assert.ok(!shown.includes("undefined"), "the label stays a set of whole parts");
});

test("applyFrameLabel keeps all parts when the whole label fits", () => {
  const text = makeElement();
  js.applyFrameLabel(text, [{ value: "ab" }, { value: "cd" }], 200);
  assert.ok(!String(text.textContent).includes("\u2026"));
});

test("the module exports the surface these tests drive", () => {
  for (const name of ["fit", "fitLabel", "truncatePart", "applyFrameLabel", "pretty", "sourceText"]) {
    assert.equal(typeof js[name], "function", `${name} must be exported`);
  }
});
