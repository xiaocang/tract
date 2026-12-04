const assert = require("node:assert/strict");
const { execFileSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");

test("renders verdicts and escapes untrusted summary content", () => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "tract-summary-"));
  try {
    const reportPath = path.join(directory, "report.json");
    fs.writeFileSync(reportPath, JSON.stringify({
      evidence: [{
        path: "evidence.jsonl",
        missing_closure: ["scope_a"],
        rules: [
          { id: "pass", status: "PASS" },
          { id: "<bad>|rule", status: "FAIL", reason: "failed" },
          { id: "insuf", status: "INSUF" },
        ],
      }],
    }));
    const script = path.join(__dirname, "check-summary.cjs");
    const summary = execFileSync(process.execPath, [script, reportPath], { encoding: "utf8" });
    assert.match(summary, /\| 1 \| 1 \| 1 \| 1 \|/);
    assert.match(summary, /&lt;bad&gt;&#124;rule/);
    assert.match(summary, /scope&#95;a/);
    const text = execFileSync(process.execPath, [script, reportPath, "text"], { encoding: "utf8" });
    assert.match(text, /FAIL <bad>\|rule: failed/);
    assert.match(text, /missing_closure: 1/);
  } finally {
    fs.rmSync(directory, { recursive: true, force: true });
  }
});
