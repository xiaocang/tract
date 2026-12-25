const fs = require("fs");

const report = JSON.parse(fs.readFileSync(process.argv[2], "utf8"));
const isBatch = Array.isArray(report.contracts);

if (process.argv[3] === "text") {
  if (isBatch) {
    for (const contract of report.contracts) {
      console.log(`contract ${contract.contract}`);
      if (contract.scope_absent) console.log("  target scope absent from all evidence");
      for (const item of contract.evidence) {
        console.log(`  evidence ${item.path} (matched: ${item.matched})`);
        const rules = item.report?.rules ?? [];
        const missing = item.report?.closure_missing ?? [];
        for (const rule of rules) {
          console.log(`${rule.status} ${rule.id}${rule.reason ? `: ${rule.reason}` : ""}`);
        }
        for (const scope of missing) console.log(`scope ${scope} has no close record`);
        if (missing.length) console.log("hint: check that the evidence producer emits a close record when each scope finishes");
        console.log(`missing_closure: ${missing.length}`);
      }
    }
    process.exit(0);
  }
  for (const evidence of report.evidence) {
    if (report.evidence.length > 1) console.log(`evidence ${evidence.path}`);
    for (const rule of evidence.rules) {
      console.log(`${rule.status} ${rule.id}${rule.reason ? `: ${rule.reason}` : ""}`);
    }
    for (const scope of evidence.missing_closure) console.log(`scope ${scope} has no close record`);
    if (evidence.missing_closure.length) console.log("hint: check that the evidence producer emits a close record when each scope finishes");
    console.log(`missing_closure: ${evidence.missing_closure.length}`);
  }
  process.exit(0);
}

const escape = value => String(value)
  .replaceAll("&", "&amp;")
  .replaceAll("<", "&lt;")
  .replaceAll(">", "&gt;")
  .replace(/[\\`*_{}\[\]()#!|]/g, character => `&#${character.charCodeAt(0)};`)
  .replace(/[\r\n]/g, " ");

let rules = [];
let missing = [];
let absent = [];

if (isBatch) {
  for (const contract of report.contracts) {
    if (contract.scope_absent) absent.push(contract.contract);
    for (const item of contract.evidence) {
      if (!item.matched || !item.report) continue;
      rules.push(...(item.report.rules ?? []));
      for (const scope of item.report.closure_missing ?? []) {
        missing.push({ path: item.path, scope });
      }
    }
  }
} else {
  rules = report.evidence.flatMap(item => item.rules);
  missing = report.evidence.flatMap(item => item.missing_closure.map(scope => ({ path: item.path, scope })));
}

const count = status => rules.filter(rule => rule.status === status).length;
const failures = [...new Set(rules.filter(rule => rule.status === "FAIL").map(rule => rule.id))];

console.log("## Tract check\n");
console.log(`| PASS | FAIL | INSUF | Missing closures |`);
console.log(`| ---: | ---: | ---: | ---: |`);
console.log(`| ${count("PASS")} | ${count("FAIL")} | ${count("INSUF")} | ${missing.length} |\n`);
if (failures.length) console.log(`Failed rules: ${failures.map(escape).join(", ")}\n`);
if (absent.length) {
  console.log("Contracts whose target scope was absent from all evidence:\n");
  for (const contract of absent) console.log(`- ${escape(contract)}`);
  console.log("");
}
if (missing.length) {
  console.log("Scopes missing a close record:\n");
  for (const item of missing) console.log(`- ${escape(item.scope)} (${escape(item.path)})`);
  console.log("\nCheck that the evidence producer emits a close record.\n");
}
