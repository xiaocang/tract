const fs = require("fs");

const report = JSON.parse(fs.readFileSync(process.argv[2], "utf8"));
if (process.argv[3] === "text") {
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
const rules = report.evidence.flatMap(item => item.rules);
const count = status => rules.filter(rule => rule.status === status).length;
const failures = [...new Set(rules.filter(rule => rule.status === "FAIL").map(rule => rule.id))];
const missing = report.evidence.flatMap(item => item.missing_closure.map(scope => ({ path: item.path, scope })));

console.log("## Tract check\n");
console.log(`| PASS | FAIL | INSUF | Missing closures |`);
console.log(`| ---: | ---: | ---: | ---: |`);
console.log(`| ${count("PASS")} | ${count("FAIL")} | ${count("INSUF")} | ${missing.length} |\n`);
if (failures.length) console.log(`Failed rules: ${failures.map(escape).join(", ")}\n`);
if (missing.length) {
  console.log("Scopes missing a close record:\n");
  for (const item of missing) console.log(`- ${escape(item.scope)} (${escape(item.path)})`);
  console.log("\nCheck that the evidence producer emits a close record.\n");
}
