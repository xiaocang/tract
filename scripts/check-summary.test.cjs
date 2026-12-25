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

test("renders batch verdicts, absent scopes, and matched evidence only", () => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "tract-batch-summary-"));
  try {
    const reportPath = path.join(directory, "report.json");
    fs.writeFileSync(reportPath, JSON.stringify({
      code: 1,
      contracts: [
        {
          contract: "contracts/a.tract.yaml",
          scope_absent: false,
          evidence: [
            {
              path: "evidence/a.jsonl",
              matched: true,
              report: {
                rules: [
                  { id: "ok_rule", status: "PASS" },
                  { id: "broken_rule", status: "FAIL", reason: "violation" },
                ],
                closure_missing: ["scope_b"],
              },
            },
            {
              path: "evidence/other.jsonl",
              matched: false,
              report: {
                rules: [{ id: "ignored_rule", status: "INSUF" }],
              },
            },
          ],
        },
        {
          contract: "contracts/missing.tract.yaml",
          scope_absent: true,
          evidence: [],
        },
      ],
    }));
    const script = path.join(__dirname, "check-summary.cjs");
    const summary = execFileSync(process.execPath, [script, reportPath], { encoding: "utf8" });
    assert.match(summary, /\| 1 \| 1 \| 0 \| 1 \|/);
    assert.match(summary, /broken&#95;rule/);
    assert.match(summary, /contracts\/missing\.tract\.yaml/);
    assert.match(summary, /scope&#95;b/);
    const text = execFileSync(process.execPath, [script, reportPath, "text"], { encoding: "utf8" });
    assert.match(text, /contract contracts\/a\.tract\.yaml/);
    assert.match(text, /FAIL broken_rule: violation/);
    assert.match(text, /target scope absent from all evidence/);
  } finally {
    fs.rmSync(directory, { recursive: true, force: true });
  }
});
