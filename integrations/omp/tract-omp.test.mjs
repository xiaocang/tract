import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import * as fs from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";

const { default: extension } = await import(new URL("./tract-omp.ts", import.meta.url));
const hello = new URL("../../examples/hello/", import.meta.url);
const contractText = fs.readFileSync(new URL("hello.tract.yaml", hello), "utf8");

function fakeChecker(path) {
  fs.writeFileSync(path, `#!/usr/bin/env node
const fs = require("node:fs");
const a = process.argv.slice(2);
if (a[0] === "lint") process.exit(process.env.FAKE_LINT_FAIL ? 1 : 0);
if (a[0] === "refs") {
  const path = require("node:path");
  const refs = [];
  for (const contract of a.slice(1)) {
    let inRefs = false;
    for (const line of fs.readFileSync(contract, "utf8").split(/\\r?\\n/)) {
      if (/^behavior_ref:\\s*$/.test(line)) { inRefs = true; continue; }
      if (!inRefs) continue;
      if (/^\\S/.test(line)) { inRefs = false; continue; }
      const m = line.match(/^\\s+-\\s+(.+?)\\s*$/);
      if (!m) continue;
      const raw = m[1].replace(/^["']|["']$/g, "");
      const cut = raw.indexOf("#");
      refs.push({ contract, raw, path: path.resolve(path.dirname(contract), raw.slice(0, cut).trim()), rule: raw.slice(cut + 1).trim() });
    }
  }
  process.stdout.write(JSON.stringify({ schema: "tract-refs/0.1", references: refs }));
  process.exit(0);
}
if (a[0] === "check" && a.includes("--dry-run")) process.exit(process.env.FAKE_DRY_FAIL ? 1 : 0);
if (a[0] !== "check") process.exit(3);
const values = flag => a.flatMap((v, i) => v === flag ? [a[i + 1]] : []);
const contracts = values("--contract"), evidence = values("--evidence");
let code = 0;
const docs = contracts.map(contract => {
  const pairs = evidence.map(path => {
  const text = fs.readFileSync(path, "utf8");
  if (text.includes("broken JSON")) { process.stderr.write("malformed evidence\\n"); process.exit(3); }
  const fail = text.includes("exit.one"), insuf = !text.includes('"type":"close"');
  const status = fail ? "FAIL" : insuf ? "INSUF" : "PASS", pairCode = fail ? 1 : insuf ? 2 : 0;
  code = Math.max(code, pairCode);
  return { path, matched: true, report: { scope: "tract.run", code: pairCode, events: 3, scopes: 1,
    closure_missing: insuf ? ["hello_run"] : [],
    rules: [{ id: "pass_exits_zero", kind: "requires", status, reason: status === "PASS" ? undefined : "exit.zero missing" }]
  }};
  });
  return { contract, scope_absent: false, evidence: pairs };
});
process.stdout.write(JSON.stringify({ code, contracts: docs })); process.exit(code);
`, { mode: 0o755 });
}

async function fixture(t, { draft = false } = {}) {
  const tmp = fs.mkdtempSync(join(tmpdir(), "tract-mode-")), root = join(tmp, "repo");
  const path = name => join(root, name);
  const write = (name, text) => { fs.mkdirSync(join(path(name), ".."), { recursive: true }); fs.writeFileSync(path(name), text); };
  const git = (...args) => execFileSync("git", ["-c", "user.name=test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false", ...args], { cwd: root, stdio: "pipe" });
  const saved = process.env;
  process.env = { ...saved, TMPDIR: tmp, TEMP: tmp, XDG_STATE_HOME: join(tmp, "state"), TRACT_SESSION_ID: "test-session" };
  for (const key of Object.keys(process.env)) if (key.startsWith("TRACT_") || key.startsWith("FAKE_")) delete process.env[key];
  fs.mkdirSync(path("contracts"), { recursive: true }); fs.mkdirSync(path("dialects"), { recursive: true }); fs.mkdirSync(path("src"), { recursive: true });
  write("src/a.go", "package demo\n");
  const spec = "contracts/reload.tract.yaml";
  if (!draft) write(spec, contractText);
  for (const file of ["pass.jsonl", "fail.jsonl", "insuf.jsonl"]) fs.copyFileSync(new URL(file, hello), path(file));
  write("record.cjs", `const fs=require("node:fs"); const mode=process.argv[2],out=process.env.TRACT_EVIDENCE; fs.writeFileSync("started",mode); if(mode==="empty")process.exit(0); if(mode==="hang"){fs.appendFileSync("contracts/reload.tract.yaml","# drift\\n"); setInterval(()=>{},1000);} fs.copyFileSync((mode==="fail"||mode==="insuf"?mode:"pass")+".jsonl",out); if(mode==="invalid")fs.appendFileSync(out,"broken JSON"); if(mode==="add")fs.copyFileSync("contracts/reload.tract.yaml","contracts/new.tract.yaml"); if(mode==="delete")fs.unlinkSync("contracts/reload.tract.yaml"); if(mode==="modify")fs.appendFileSync("contracts/reload.tract.yaml","# changed\\n"); if(mode==="crash")process.exit(7);`);
  fakeChecker(path("fake-tract")); git("init", "-q"); git("add", "."); git("commit", "-qm", "fixture");
  process.env.TRACT_BIN = path("fake-tract"); process.env.TRACT_RUN_CMD = "node record.cjs pass";
  const handlers = {}, commands = {}, tools = {}, notes = [], ctx = { cwd: root, ui: { notify(text, level) { notes.push({ text, level }); } } };
  const zod = new Proxy({}, { get: () => () => zod });
  extension({ zod, on(name, handler) { handlers[name] = handler; }, registerCommand(name, command) { commands[name] = command; }, registerTool(tool) { tools[tool.name] = tool; } });
  await handlers.session_start({}, ctx);
  const off = () => commands["tract-start-implementation"].handler("", ctx), on = () => commands["tract-approve-contract-change"].handler("", ctx);
  const requestOn = async () => {
    const r = await tools.tract_request_contract_change.execute("call", { trigger_basis: "RULE-1 failed", attribution: "The contract omitted the intended branch", proposed_scope: "contracts/reload.tract.yaml rules" }, undefined, undefined, ctx);
    return JSON.parse(r.content[0].text);
  };
  if (!draft) await off();
  async function blockedAt(cwd, input, toolName = "edit") {
    const event = { toolName, input: typeof input === "string" ? { path: input } : input };
    return (await handlers.tool_call(event, { ...ctx, cwd }))?.block ?? false;
  }
  async function blocked(input, toolName = "edit") { return blockedAt(ctx.cwd, input, toolName); }
  async function verify(mode, signal) { const r = await tools.tract_verify.execute("call", mode ? { cmd: `node record.cjs ${mode}` } : {}, signal, undefined, ctx); const report = JSON.parse(r.content[0].text); assert.equal(!!r.isError, report.status !== "pass" && report.status !== "request_pending"); return report; }
  t.after(() => { process.env = saved; fs.rmSync(tmp, { recursive: true, force: true }); });
  return { root, path, spec, stateRoot: join(tmp, "state"), write, notes, commands, off, on, requestOn, blockedAt, blocked, verify, started: () => fs.existsSync(path("started")) };
}

test("starts in TRACT_ON, limits writes, and refuses verify without a seal", async t => {
  const f = await fixture(t, { draft: true });
  assert.equal((await f.verify()).status, "FAIL_CLOSE");
  assert.equal(await f.blocked("src/a.go"), true);
  assert.equal(await f.blocked(f.spec), false);
  f.write(f.spec, contractText);
  await f.off();
  assert.equal(await f.blocked("src/a.go"), false);
  assert.equal(await f.blocked(f.spec), true);
  assert.equal((await f.verify()).status, "pass");
});

test("a plain YAML named by behavior_ref is protected and fails closed when changed", async t => {
  const f = await fixture(t, { draft: true });
  const referenced = "contracts/shared.yaml";
  const behaviorText = "spec: tract-behavior/0.1\nkind: behavior\ndomain: demo\nrules:\n  - id: pass_exits_zero\n    description: The run MUST exit with zero.\n";
  f.write(referenced, behaviorText);
  f.write("contracts/unreferenced.yaml", behaviorText);
  f.write(f.spec, contractText + "behavior_ref:\n  - shared.yaml#pass_exits_zero\n");
  // TRACT_ON: the referenced plain YAML is contract paper, an unreferenced YAML is not.
  assert.equal(await f.blocked(referenced), false);
  assert.equal(await f.blocked("contracts/unreferenced.yaml"), true);
  await f.off();
  assert.equal(await f.blocked(referenced), true);
  const sealed = f.notes.filter(note => note.text.includes("Sealed manifest")).at(-1);
  const seal = JSON.parse(sealed.text.slice(sealed.text.indexOf("{")));
  assert.equal(seal.protected_files, 2);
  // A change to the referenced plain YAML is protected-surface drift.
  f.write(referenced, behaviorText + "# changed after seal\n");
  const report = await f.verify();
  assert.equal(report.status, "FAIL_CLOSE");
  assert.ok(report.changed_protected_files.includes(referenced));
});

test("deleting a behavior_ref plain YAML after seal is FAIL_CLOSE and stays guarded", async t => {
  const f = await fixture(t, { draft: true });
  const referenced = "contracts/shared.yaml";
  const behaviorText = "spec: tract-behavior/0.1\nkind: behavior\ndomain: demo\nrules:\n  - id: pass_exits_zero\n    description: The run MUST exit with zero.\n";
  f.write(referenced, behaviorText);
  f.write(f.spec, contractText + "behavior_ref:\n  - shared.yaml#pass_exits_zero\n");
  await f.off();
  fs.unlinkSync(f.path(referenced));
  assert.equal(await f.blocked(referenced), true);
  const report = await f.verify();
  assert.equal(report.status, "FAIL_CLOSE");
  assert.ok(report.removed.includes(referenced));
  // Re-creating the path is also refused while the contract still references it.
  f.write(referenced, behaviorText);
  assert.equal(await f.blocked(referenced), true);
});

test("sealing refuses a behavior_ref target that is missing", async t => {
  const f = await fixture(t, { draft: true });
  f.write(f.spec, contractText + "behavior_ref:\n  - missing.yaml#pass_exits_zero\n");
  await f.off();
  assert.match(f.notes.at(-1).text, /Seal failed.*missing\.yaml|Seal failed.*behavior_ref/);
  assert.equal((await f.verify()).status, "FAIL_CLOSE");
});

test("a behavior_ref target outside the contract directory is protected too", async t => {
  const f = await fixture(t, { draft: true });
  const external = "shared/rules.yaml";
  const behaviorText = "spec: tract-behavior/0.1\nkind: behavior\ndomain: demo\nrules:\n  - id: pass_exits_zero\n    description: The run MUST exit with zero.\n";
  f.write(external, behaviorText);
  f.write(f.spec, contractText + "behavior_ref:\n  - ../shared/rules.yaml#pass_exits_zero\n");
  assert.equal(await f.blocked(external), false);
  await f.off();
  assert.equal(await f.blocked(external), true);
  f.write(external, behaviorText + "# changed after seal\n");
  const report = await f.verify();
  assert.equal(report.status, "FAIL_CLOSE");
  assert.ok(report.changed_protected_files.includes(external));
});

test("accepts the macOS /private path alias on the protected surface", async t => {
  const f = await fixture(t, { draft: true });
  if (process.platform !== "darwin" || !f.root.startsWith("/private/")) {
    t.skip("macOS /private alias is unavailable");
    return;
  }
  const aliasRoot = f.root.slice("/private".length);
  assert.equal(await f.blockedAt(aliasRoot, f.spec), false);
  f.write(f.spec, contractText);
  await f.off();
  assert.equal(await f.blockedAt(aliasRoot, f.spec), true);
  await f.requestOn(); await f.on();
  assert.equal(await f.blockedAt(aliasRoot, f.spec), false);
});

test("seal runs preflight and exposes a manifest", async t => {
  const f = await fixture(t);
  assert.match(f.notes.at(-1).text, /TRACT_OFF/);
  assert.match(f.notes.at(-1).text, /manifest_sha256/);
  assert.equal((await f.verify()).mode, "TRACT_OFF");
});

test("preflight failure leaves the session in TRACT_ON", async t => {
  const f = await fixture(t, { draft: true });
  f.write(f.spec, contractText); process.env.FAKE_DRY_FAIL = "1";
  await f.off();
  assert.match(f.notes.at(-1).text, /Seal failed/);
  assert.equal((await f.verify()).status, "FAIL_CLOSE");
});

test("post-seal edits fail closed and require an approved rework request", async t => {
  const f = await fixture(t);
  assert.equal((await f.requestOn()).status, "request_pending");
  await f.on();
  assert.equal(await f.blocked(f.spec), false);
  f.write(f.spec, contractText + "# changed\n");
  await f.off();
  await f.commands["tract-status"].handler("", { cwd: f.root, ui: { notify: (text, level) => f.notes.push({ text, level }) } });
  assert.match(f.notes.at(-1).text, /rework_count/);
  assert.equal((await f.verify()).status, "pass");
});

for (const mode of ["add", "modify", "delete"]) {
  test(`protected surface drift after workload is FAIL_CLOSE: ${mode}`, async t => {
    const f = await fixture(t);
    const r = await f.verify(mode);
    assert.equal(r.status, "FAIL_CLOSE");
    assert.ok(r.evidence_dir && fs.existsSync(r.evidence_dir));
  });
}

test("workload and Tract failures are routed with retained evidence", async t => {
  const f = await fixture(t);
  const fail = await f.verify("fail");
  assert.equal(fail.tract_exit_code, 1); assert.equal(fail.gate, "tract_check");
  assert.ok(fs.existsSync(join(fail.evidence_dir, "run.jsonl")));
  const insuf = await f.verify("insuf"); assert.equal(insuf.tract_exit_code, 2);
  process.env.TRACT_RUN_CMD = "node record.cjs fail && exit 7";
  const workload = await f.verify();
  assert.equal(workload.gate, "workload"); assert.equal(workload.workload_exit_code, 7); assert.ok(workload.tract_summary);
});

test("invalid and empty evidence are retained as errors", async t => {
  const f = await fixture(t);
  const invalid = await f.verify("invalid");
  assert.equal(invalid.gate, "tract_check"); assert.equal(invalid.tract_exit_code, 3);
  assert.ok(fs.existsSync(join(invalid.evidence_dir, "run.jsonl")));
  const empty = await f.verify("empty");
  assert.equal(empty.gate, "tract_evidence"); assert.ok(fs.existsSync(empty.evidence_dir));
});

test("red-team is available only in TRACT_ON", async t => {
  const f = await fixture(t);
  const ui = { notify: (text, level) => f.notes.push({ text, level }) };
  await f.commands["tract-redteam"].handler(f.spec, { cwd: f.root, ui });
  assert.match(f.notes.at(-1).text, /TRACT_ON/);
  await f.requestOn(); await f.on();
  await f.commands["tract-redteam"].handler(f.spec, { cwd: f.root, ui });
  assert.match(f.notes.at(-1).text, /Prompt only|Review/);
});

test("a fresh extension instance restores the external session ledger", async t => {
  const f = await fixture(t), handlers = {}, tools = {};
  const zod = new Proxy({}, { get: () => () => zod });
  extension({ zod, on(name, handler) { handlers[name] = handler; }, registerCommand() {}, registerTool(tool) { tools[tool.name] = tool; } });
  const ctx = { cwd: f.root, ui: { notify() {} } };
  await handlers.session_start({}, ctx);
  const r = await tools.tract_verify.execute("call", { cmd: "node record.cjs pass" }, undefined, undefined, ctx);
  assert.equal(JSON.parse(r.content[0].text).status, "pass");
});

test("a resumed session fails closed immediately when the workspace drifted", async t => {
  const f = await fixture(t);
  await f.off();
  f.write(f.spec, contractText + "# changed after seal\n");
  const handlers = {}, commands = {}, tools = {}, notes = [];
  const zod = new Proxy({}, { get: () => () => zod });
  extension({ zod, on(name, handler) { handlers[name] = handler; }, registerCommand(name, command) { commands[name] = command; }, registerTool(tool) { tools[tool.name] = tool; } });
  const ctx = { cwd: f.root, ui: { notify(text, level) { notes.push({ text, level }); } } };
  await handlers.session_start({}, ctx);
  assert.match(notes.at(-1).text, /Restored session manifest differs/);
  const blocked = await handlers.tool_call({ toolName: "edit", input: { path: "src/a.go" } }, ctx);
  assert.equal(blocked.block, true);
  const report = JSON.parse((await tools.tract_verify.execute("call", { cmd: "node record.cjs pass" }, undefined, undefined, ctx)).content[0].text);
  assert.equal(report.status, "FAIL_CLOSE");
});

function ledgerFiles(root) {
  const found = [];
  const walk = dir => {
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      const path = join(dir, entry.name);
      if (entry.isDirectory()) walk(path);
      else if (entry.isFile() && entry.name.endsWith(".jsonl")) found.push(path);
    }
  };
  if (fs.existsSync(root)) walk(root);
  return found;
}

test("ledger records seal, verify and rework events outside the repository", async t => {
  const f = await fixture(t);
  assert.equal((await f.verify()).status, "pass");
  await f.requestOn(); await f.on(); await f.off();
  const files = ledgerFiles(f.stateRoot);
  assert.equal(files.length, 1);
  assert.equal(fs.realpathSync(files[0]).startsWith(fs.realpathSync(f.root) + "/"), false);
  const entries = fs.readFileSync(files[0], "utf8").trim().split("\n").map(line => JSON.parse(line));
  assert.deepEqual(entries.map(entry => entry.type), ["seal", "verify", "rework", "seal"]);
  assert.ok(entries.every((entry, i) => entry.seq === i + 1 && typeof entry.prev_entry_sha256 === "string"));
});

test("a restart after rework keeps the previous seal as the next diff baseline", async t => {
  const f = await fixture(t);
  await f.requestOn(); await f.on();
  f.write(f.spec, contractText + "# first rework\n");
  const restart = async () => {
    const handlers = {}, commands = {}, tools = {}, notes = [];
    const zod = new Proxy({}, { get: () => () => zod });
    extension({ zod, on(name, handler) { handlers[name] = handler; }, registerCommand(name, command) { commands[name] = command; }, registerTool(tool) { tools[tool.name] = tool; } });
    const ctx = { cwd: f.root, ui: { notify(text, level) { notes.push({ text, level }); } } };
    await handlers.session_start({}, ctx);
    return { commands, tools, notes, ctx };
  };
  const sealPayload = notes => {
    const line = notes.filter(note => note.text.includes("Sealed manifest")).at(-1);
    return JSON.parse(line.text.slice(line.text.indexOf("{")));
  };
  // Restart while in TRACT_ON after an approved rework, then reseal.
  const second = await restart();
  assert.match(second.notes.at(-1).text, /Restored TRACT_ON/);
  await second.commands["tract-start-implementation"].handler("", second.ctx);
  const first = sealPayload(second.notes);
  assert.equal(first.protected_change_count, 1);
  assert.deepEqual(first.contract_diff_since_previous_seal.changed, [f.spec]);
  assert.deepEqual(first.contract_diff_since_previous_seal.added, []);
  // Restart again over [seal, rework, seal], approve another rework, and reseal.
  const third = await restart();
  assert.match(third.notes.at(-1).text, /Restored TRACT_OFF/);
  const request = JSON.parse((await third.tools.tract_request_contract_change.execute("call", { trigger_basis: "RULE-1 failed", attribution: "The contract omitted the intended branch", proposed_scope: "contracts/reload.tract.yaml rules" }, undefined, undefined, third.ctx)).content[0].text);
  assert.equal(request.status, "request_pending");
  await third.commands["tract-approve-contract-change"].handler("", third.ctx);
  f.write(f.spec, contractText + "# second rework\n");
  await third.commands["tract-start-implementation"].handler("", third.ctx);
  const secondSeal = sealPayload(third.notes);
  // The counter accumulates across seals restored from the ledger, and the
  // second rework must still be measured against its immediate previous seal.
  assert.equal(secondSeal.protected_change_count, 2);
  assert.deepEqual(secondSeal.contract_diff_since_previous_seal.changed, [f.spec]);
  assert.deepEqual(secondSeal.contract_diff_since_previous_seal.added, []);
  assert.deepEqual(secondSeal.contract_diff_since_previous_seal.removed, []);
});

test("corrupt or hash-broken ledgers fail closed on restart", async t => {
  const f = await fixture(t);
  const ledger = () => ledgerFiles(f.stateRoot)[0];
  await f.off();
  fs.appendFileSync(ledger(), "{broken\n");
  const handlers = {}, tools = {};
  const zod = new Proxy({}, { get: () => () => zod });
  extension({ zod, on(name, handler) { handlers[name] = handler; }, registerCommand() {}, registerTool(tool) { tools[tool.name] = tool; } });
  const ctx = { cwd: f.root, ui: { notify() {} } };
  await handlers.session_start({}, ctx);
  const report = JSON.parse((await tools.tract_verify.execute("call", { cmd: "node record.cjs pass" }, undefined, undefined, ctx)).content[0].text);
  assert.equal(report.status, "FAIL_CLOSE");
});

test("a broken ledger hash chain fails closed", async t => {
  const f = await fixture(t);
  await f.off();
  const ledger = ledgerFiles(f.stateRoot)[0];
  const lines = fs.readFileSync(ledger, "utf8").trim().split("\n");
  lines.push(JSON.stringify({ type: "verify", seq: 2, prev_entry_sha256: "0".repeat(64) }));
  fs.writeFileSync(ledger, lines.join("\n") + "\n");
  const handlers = {}, tools = {};
  const zod = new Proxy({}, { get: () => () => zod });
  extension({ zod, on(name, handler) { handlers[name] = handler; }, registerCommand() {}, registerTool(tool) { tools[tool.name] = tool; } });
  const ctx = { cwd: f.root, ui: { notify() {} } };
  await handlers.session_start({}, ctx);
  const report = JSON.parse((await tools.tract_verify.execute("call", { cmd: "node record.cjs pass" }, undefined, undefined, ctx)).content[0].text);
  assert.equal(report.status, "FAIL_CLOSE");
});

test("approval fails closed when the workspace changed after sealing", async t => {
  const f = await fixture(t);
  f.write(f.spec, contractText + "# changed\n");
  assert.equal((await f.requestOn()).status, "request_pending");
  await f.on();
  assert.match(f.notes.at(-1).text, /workspace differs from the active seal/);
  assert.equal((await f.verify()).status, "FAIL_CLOSE");
});

test("the ledger path is protected and non-protected symlinks remain writable", async t => {
  const f = await fixture(t);
  await f.off();
  const ledger = ledgerFiles(f.stateRoot)[0];
  assert.equal(await f.blocked(ledger), true);
  fs.writeFileSync(f.path("outside.txt"), "outside\n");
  fs.symlinkSync("../outside.txt", f.path("src/link.txt"));
  assert.equal(await f.blocked("src/link.txt"), false);
});

test("the session ledger is never writable, including in TRACT_ON", async t => {
  const f = await fixture(t);
  await f.off();
  const ledger = ledgerFiles(f.stateRoot)[0];
  assert.equal(await f.blocked(ledger), true);
  // The canonical macOS /private alias of the ledger is blocked too.
  const aliased = join(fs.realpathSync(f.stateRoot), ledger.slice(f.stateRoot.length + 1));
  assert.equal(await f.blocked(aliased), true);
  // After an approved rework the contract is writable again, the ledger is not.
  await f.requestOn(); await f.on();
  assert.equal(await f.blocked(f.spec), false);
  assert.equal(await f.blocked(ledger), true);
  assert.equal(await f.blocked(aliased), true);
  // Truncating or appending through a write tool is refused as well.
  assert.equal(await f.blocked({ path: ledger, content: "forged\n" }, "write"), true);
});

test("drift from a timed-out workload still fails closed", { skip: process.platform === "win32" }, async t => {
  const f = await fixture(t);
  process.env.TRACT_TIMEOUT_MS = "2000";
  const report = await f.verify("hang");
  assert.equal(report.status, "FAIL_CLOSE");
  assert.ok(report.changed_protected_files.includes(f.spec));
});

test("drift from a cancelled workload still fails closed", { skip: process.platform === "win32" }, async t => {
  const f = await fixture(t);
  const controller = new AbortController();
  const running = f.verify("hang", controller.signal);
  const deadline = Date.now() + 10000;
  while (!fs.readFileSync(f.path(f.spec), "utf8").includes("# drift") && Date.now() < deadline) {
    await new Promise(resolve => setTimeout(resolve, 20));
  }
  assert.ok(fs.readFileSync(f.path(f.spec), "utf8").includes("# drift"));
  controller.abort();
  const report = await running;
  assert.equal(report.status, "FAIL_CLOSE");
  assert.ok(report.changed_protected_files.includes(f.spec));
});

test("old command aliases are not registered", async t => {
  const f = await fixture(t);
  assert.equal(f.commands["tract-off"], undefined);
  assert.equal(f.commands["tract-on"], undefined);
  assert.equal(f.commands["tract-edit"], undefined);
  assert.ok(f.commands["tract-start-implementation"]);
  assert.ok(f.commands["tract-seal"]);
  assert.ok(f.commands["tract-approve-contract-change"]);
});

test("a protected-surface symlink introduced by the workload fails closed", { skip: process.platform === "win32" }, async t => {
  const f = await fixture(t);
  fs.writeFileSync(f.path("outside.yaml"), "name: outside\n");
  // The recorder creates the link after emitting evidence.
  f.write("record.cjs", `const fs=require("node:fs"); fs.copyFileSync("pass.jsonl", process.env.TRACT_EVIDENCE); fs.symlinkSync("../outside.yaml", "contracts/evil.tract.yaml");`);
  const report = await f.verify("pass");
  assert.equal(report.status, "FAIL_CLOSE");
  assert.equal(report.gate, "FAIL_CLOSE");
  assert.ok(fs.existsSync(report.evidence_dir));
});
