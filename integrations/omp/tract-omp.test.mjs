// Node 24, Git, and a real tract binary (TRACT_BIN or PATH). Only OMP is stubbed.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import * as fs from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { test } from "node:test";
import { setTimeout as wait } from "node:timers/promises";

const { default: extension } = await import(new URL("./tract-omp.ts", import.meta.url));
const hello = new URL("../../examples/hello/", import.meta.url);
const contract = fs.readFileSync(new URL("hello.tract.yaml", hello), "utf8");
const bin = process.env.TRACT_BIN || "tract";
const cmd = mode => "node record.cjs " + mode;

async function fixture(t, { draft = false, nested = false, coverage = false } = {}) {
  const tmp = fs.mkdtempSync(join(tmpdir(), "tract omp "));
  const root = join(tmp, "repo");
  const path = name => join(root, name);
  const write = (name, text) => fs.writeFileSync(path(name), text);
  const git = (...args) => execFileSync("git", ["-c", "user.name=test", "-c", "user.email=test@example.org",
    "-c", "commit.gpgsign=false", ...args], { cwd: root, stdio: "pipe" });
  const saved = process.env;
  process.env = { ...saved, TMPDIR: tmp, TEMP: tmp, TMP: tmp };
  t.after(() => {
    process.env = saved;
    fs.rmSync(tmp, { recursive: true, force: true });
  });
  for (const key of Object.keys(process.env)) if (key.startsWith("TRACT_")) delete process.env[key];
  process.env.TRACT_BIN = /[\\/]/.test(bin) ? resolve(bin) : bin;
  process.env.TRACT_RUN_CMD = cmd("pass");

  const dir = nested ? ".tract/contracts" : "contracts";
  const spec = dir + "/reload.yaml";
  fs.mkdirSync(path(dir), { recursive: true });
  fs.mkdirSync(path("src"));
  write("src/a.go", "package demo\n");
  if (!draft) write(spec, coverage ? contract + `
behavior_ref:
  - ../selected.behavior.yaml#rule
  - ../../external/link/behavior.yaml#rule
` : contract);
  if (coverage) {
    const body = "spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: rule\n    description: The system MUST respond.\n";
    write("selected.behavior.yaml", body);
    fs.mkdirSync(join(tmp, "external", "first"), { recursive: true });
    fs.mkdirSync(join(tmp, "external", "second"), { recursive: true });
    fs.writeFileSync(join(tmp, "external", "first", "behavior.yaml"), body);
    fs.writeFileSync(join(tmp, "external", "second", "behavior.yaml"), body);
    fs.symlinkSync("first", join(tmp, "external", "link"));
    process.env.TRACT_COVERAGE_INPUTS_BIN = process.env.TEST_COVERAGE_HELPER;
  }
  for (const file of ["pass.jsonl", "fail.jsonl", "insuf.jsonl"]) {
    fs.copyFileSync(new URL(file, hello), path(file));
  }
  write("record.cjs", `
    const fs = require("node:fs");
    const mode = process.argv[2], out = process.env.TRACT_EVIDENCE;
    fs.writeFileSync("started", mode);
    if (mode === "empty") process.exit(0);
    fs.copyFileSync((["fail", "insuf"].includes(mode) ? mode : "pass") + ".jsonl", out);
    if (mode === "invalid") fs.appendFileSync(out, "broken JSON");
    if (mode === "add") fs.copyFileSync("contracts/reload.yaml", "contracts/new.yaml");
    if (mode === "delete") fs.unlinkSync("contracts/reload.yaml");
    if (mode === "modify") fs.appendFileSync("contracts/reload.yaml", "# changed");
    if (mode === "crash") process.exit(7);
    if (mode === "sleep") setTimeout(() => process.exit(8), 30000);
  `);
  git("init", "-q");
  git("add", ".");
  git("commit", "-qm", "fixture");

  const handlers = {}, commands = {}, tools = {};
  const notes = [];
  const ctx = { cwd: nested ? path("src") : root, ui: { notify(text, level) { notes.push({ text, level }); } } };
  const zod = new Proxy({}, { get: () => () => zod });
  extension({
    zod,
    on(name, handler) { handlers[name] = handler; },
    registerCommand(name, command) { commands[name] = command; },
    registerTool(tool) { tools[tool.name] = tool; },
  });
  await handlers.session_start({}, ctx);
  async function blocked(input, toolName = "edit") {
    const event = { toolName, input: typeof input === "string" ? { path: input } : input };
    return (await handlers.tool_call(event, ctx))?.block ?? false;
  }
  async function verify(mode, signal, extra = {}) {
    const params = { ...(mode ? { cmd: cmd(mode) } : {}), ...extra };
    const result = await tools.tract_verify.execute("call", params, signal, undefined, ctx);
    const report = JSON.parse(result.content[0].text);
    assert.equal(!!result.isError, report.status !== "pass");
    return report;
  }
  const edit = () => commands["tract-edit"].handler("", ctx);
  const status = async () => { await commands["tract-status"].handler("", ctx); return notes.at(-1); };
  const review = async args => {
    await commands["tract-redteam"].handler(args, ctx);
    return notes.at(-1);
  };
  return { spec, write, git, path, tmp, verify, blocked, edit, status, review, started: () => fs.existsSync(path("started")) };
}

test("locks existing contracts, nested edits and rename destinations", async t => {
  const { blocked, spec } = await fixture(t);
  assert.ok(await blocked(spec, "write"));
  assert.ok(await blocked({ paths: ["src/a.go", spec] }));
  assert.ok(await blocked({ edits: [{ path: "src/a.go", rename: spec }] }));
  assert.equal(await blocked("src/a.go"), false);
});

test("blocks edits via a symlink to contracts", { skip: process.platform === "win32" }, async t => {
  const f = await fixture(t);
  fs.symlinkSync(f.path("contracts"), f.path("alias"));
  assert.ok(await f.blocked("alias/reload.yaml"));
});

test("uses the Git root and falls back to .tract/contracts", async t => {
  const f = await fixture(t, { nested: true });
  assert.ok(await f.blocked("../" + f.spec));
  assert.equal((await f.verify()).status, "pass");
});

for (const mode of ["pass", "empty"]) {
  test("freezes drafts on first verification even if it fails: " + mode, async t => {
    const f = await fixture(t, { draft: true });
    assert.equal(await f.blocked(f.spec, "write"), false);
    f.write(f.spec, contract);
    assert.equal(await f.blocked(f.spec), false);
    const first = await f.verify(mode);
    assert.equal(first.status, mode === "pass" ? "pass" : "fail");
    assert.deepEqual(first.newly_added_contracts, [f.spec]);
    assert.ok(await f.blocked(f.spec));
    assert.deepEqual((await f.verify()).newly_added_contracts, []);
  });
}

test("external changes block execution until reviewed and re-locked", async t => {
  const f = await fixture(t);
  f.write(f.spec, contract + "# changed\n");
  assert.equal((await f.verify()).gate, "tract_guard");
  await f.edit();
  assert.equal(await f.blocked(f.spec), false);
  assert.equal((await f.verify()).status, "blocked");
  assert.equal(f.started(), false);
  await f.edit();
  assert.ok(await f.blocked(f.spec));
  assert.equal((await f.verify()).status, "pass");
});

for (const [mode, gate] of Object.entries({
  add: "tract_guard", modify: "tract_guard", delete: "tract_guard",
  crash: "workload", empty: "tract_evidence", invalid: "tract_check",
})) {
  test("rejects workload outcome: " + mode, async t => {
    const f = await fixture(t);
    const report = await f.verify(mode);
    assert.ok(f.started());
    assert.notEqual(report.status, "pass");
    assert.equal(report.gate, gate);
  });
}

test("a repository manifest never chooses a workload automatically", async t => {
  const f = await fixture(t);
  f.write("go.mod", "module example.com/project\n");
  f.write("package.json", JSON.stringify({ scripts: { test: "node record.cjs pass" } }));
  delete process.env.TRACT_RUN_CMD;
  const report = await f.verify();
  assert.equal(report.gate, "tract_config");
  assert.match(report.message, /Choose a project/);
  assert.equal(f.started(), false);
});

test("cmd overrides TRACT_RUN_CMD and preserves FAIL and INSUF diagnostics", async t => {
  const f = await fixture(t);
  process.env.TRACT_RUN_CMD = cmd("insuf");
  assert.equal((await f.verify("pass")).status, "pass");
  const fail = await f.verify("fail");
  assert.equal(fail.tract_exit_code, 1);
  assert.equal(fail.violations[0].rule_id, "pass_exits_zero");
  assert.equal(fail.violations[0].code, "EVENT_ABSENT");
  const insuf = await f.verify();
  assert.equal(insuf.tract_exit_code, 2);
  assert.equal(insuf.missing_closure.length, 1);
});

test("each run starts with a fresh evidence directory", async t => {
  const f = await fixture(t);
  assert.equal((await f.verify()).status, "pass");
  const result = await f.verify("empty");
  assert.equal(result.gate, "tract_evidence");
});

test("a failed workload keeps its fresh diagnostic", async t => {
  const f = await fixture(t);
  process.env.TRACT_RUN_CMD = cmd("fail") + " && exit 7";
  const r = await f.verify();
  assert.equal(r.workload_exit_code, 7);
  assert.equal(r.gate, "workload");
  assert.equal(r.failure_class, "workload_failed");
  assert.equal(r.tract_failure_class, "contract_violation");
  assert.match(r.message, /Inspect workload_tail/);
  assert.equal(r.tract_exit_code, 1);
  assert.equal(r.evidence_files, 1);
  assert.equal(r.violations[0].code, "EVENT_ABSENT");
  assert.ok(fs.existsSync(join(r.evidence_dir, "run.jsonl")));
});

test("checks every fresh shard and never loses a failure to a passing shard", async t => {
  const f = await fixture(t);
  f.write("shards.cjs", `
    const fs = require("node:fs"), path = require("node:path");
    for (const file of ["fail.jsonl", "pass.jsonl"])
      fs.copyFileSync(file, path.join(process.env.TRACT_EVIDENCE_DIR, file));
  `);
  process.env.TRACT_RUN_CMD = "node shards.cjs";
  const r = await f.verify();
  assert.equal(r.tract_exit_code, 1);
  assert.equal(r.evidence_files, 2);
  assert.equal(r.matched_pairs, 2);
  assert.equal(r.violations[0].shard, "fail.jsonl");
});

test("the workload can prepare the configured checker before verification", async t => {
  const f = await fixture(t);
  const source = /[\\/]/.test(bin) ? resolve(bin) : execFileSync(process.platform === "win32" ? "where.exe" : "which", [bin], { encoding: "utf8" }).trim().split(/\r?\n/)[0];
  const selected = f.path(process.platform === "win32" ? "checker.exe" : "checker");
  process.env.TRACT_BIN = selected;
  fs.writeFileSync(f.path("prepare.cjs"), `
    const fs = require("node:fs");
    fs.copyFileSync(${JSON.stringify(source)}, ${JSON.stringify(selected)});
    fs.chmodSync(${JSON.stringify(selected)}, 0o755);
  `);
  process.env.TRACT_RUN_CMD = "node prepare.cjs && " + cmd("pass");
  assert.equal(fs.existsSync(selected), false);
  const report = await f.verify();
  assert.equal(report.status, "pass");
  assert.equal(report.checker, selected);
});

test("missing scopes do not borrow a trace from another contract", async t => {
  const f = await fixture(t);
  f.write("contracts/other.yaml", contract.replace("tract.run", "other.run"));
  const r = await f.verify();
  assert.equal(r.tract_exit_code, 2);
  assert.deepEqual(r.scopes_absent_for, ["contracts/other.yaml"]);
  assert.deepEqual(r.violations, []);
});

test("excerpt uses scope-local sequence order and does not expose payloads", async t => {
  const f = await fixture(t);
  const rows = fs.readFileSync(f.path("fail.jsonl"), "utf8").trim().split("\n").map(JSON.parse);
  const [meta, root, verdict, exit, close] = rows;
  verdict.data.extra = "private-payload";
  verdict.src = { file: "service.go", line: 24 };
  exit.seq = 8;
  f.write("fail.jsonl", [meta, root, exit, verdict, close].map(r => JSON.stringify(r)).join("\n") + "\n");
  const r = await f.verify("fail");
  const seq = r.violations[0].scope_excerpt.sequence;
  assert.deepEqual(seq.map(e => e.seq), [1, 2, 8]);
  assert.equal(seq[1].src.line, 24);
  assert.ok(!JSON.stringify(r).includes("private-payload"));
});

test("review is opt-in and limited to contract YAML", async t => {
  const f = await fixture(t);
  f.write("outside.yaml", contract);
  assert.equal((await f.review("outside.yaml")).level, "error");
  const note = await f.review(f.spec + " Keep the exit code");
  assert.match(note.text, /Prompt only/);
  const prompt = fs.readFileSync(note.text.split("File: ")[1], "utf8");
  assert.match(prompt, /Keep the exit code/);
  assert.match(prompt, /pass_exits_zero/);
  process.env.TRACT_REDTEAM_CMD = 'node -e "process.stdin.pipe(process.stdout)"';
  const response = await f.review(f.spec + " Keep the exit code");
  assert.equal(response.level, "info");
  assert.match(response.text, /pass_exits_zero/);
});

test("a running verification excludes edits and other runs, then cancellation releases it",
  { skip: process.platform === "win32", timeout: 15000 }, async t => {
    const f = await fixture(t);
    const controller = new AbortController();
    const pending = f.verify("sleep", controller.signal);
    try {
      for (let i = 0; i < 250 && !f.started(); i++) await wait(20);
      assert.ok(f.started());
      assert.equal((await f.verify()).status, "blocked");
      await f.edit();
      assert.ok(await f.blocked(f.spec));
    } finally {
      controller.abort();
      assert.notEqual((await pending).status, "pass");
    }
    assert.equal((await f.verify()).status, "pass");
  });


test("retains recordings after invalid evidence and workload failure", async t => {
  const f = await fixture(t);
  const invalid = await f.verify("invalid");
  assert.equal(invalid.gate, "tract_check");
  assert.equal(invalid.tract_exit_code, 3);
  assert.match(fs.readFileSync(join(invalid.evidence_dir, "run.jsonl"), "utf8"), /broken JSON/);
  process.env.TRACT_RUN_CMD = cmd("pass") + " && exit 7";
  const failed = await f.verify();
  assert.equal(failed.gate, "workload");
  assert.equal(failed.workload_exit_code, 7);
  assert.ok(fs.existsSync(join(failed.evidence_dir, "run.jsonl")));
});


test("prioritizes workload failure while retaining insufficient evidence", async t => {
  const f = await fixture(t);
  process.env.TRACT_RUN_CMD = cmd("insuf") + " && echo 'actual test failure' >&2 && exit 7";
  const r = await f.verify();
  assert.equal(r.gate, "workload");
  assert.equal(r.failure_class, "workload_failed");
  assert.equal(r.tract_exit_code, 2);
  assert.equal(r.tract_failure_class, "insufficient_evidence");
  assert.match(r.workload_tail, /actual test failure/);
  assert.match(r.message, /Inspect workload_tail/);
  assert.match(r.message, /actual test failure/);
  assert.equal(r.missing_closure.length, 1);
});

test("retains missing evidence as secondary to workload failure", async t => {
  const f = await fixture(t);
  process.env.TRACT_RUN_CMD = cmd("empty") + " && echo 'tests failed' >&2 && exit 7";
  const r = await f.verify();
  assert.equal(r.gate, "workload");
  assert.equal(r.failure_class, "workload_failed");
  assert.equal(r.secondary.gate, "tract_evidence");
  assert.equal(r.secondary.failure_class, "workload_failed_before_evidence");
  assert.match(r.workload_tail, /tests failed/);
});

test("guard violation remains primary when workload also fails", async t => {
  const f = await fixture(t);
  process.env.TRACT_RUN_CMD = cmd("modify") + " && exit 7";
  const r = await f.verify();
  assert.equal(r.status, "blocked");
  assert.equal(r.gate, "tract_guard");
  assert.equal(r.workload_exit_code, 7);
  assert.ok(r.changed_or_removed.includes(f.spec));
});

const coverageOpts = { behaviors: ["selected.behavior.yaml"] };

test("coverage validates selected and root-external referenced behavior with real CLI", { skip: process.platform === "win32" }, async t => {
  const f = await fixture(t, { coverage: true });
  const r = await f.verify(undefined, undefined, coverageOpts);
  assert.equal(r.status, "pass", JSON.stringify(r));
  assert.equal(r.coverage_exit_code, 0);
  assert.equal(r.coverage.counts.VERIFIED, 1);
  assert.equal(r.coverage.excluded_references.length, 1);
  assert.ok(r.coverage_behavior_inputs.some(p => p.includes("external/link/behavior.yaml")));
  assert.ok(await f.blocked("selected.behavior.yaml"));
  assert.ok(await f.blocked(join(f.tmp, "external", "link")));
});

for (const mutation of ["change", "replace", "recreate", "redirect"]) {
  test("coverage blocks root-external behavior drift during workload: " + mutation, { skip: process.platform === "win32" }, async t => {
    const f = await fixture(t, { coverage: true });
    const ext = join(f.tmp, "external"), target = join(ext, "first", "behavior.yaml"), link = join(ext, "link");
    f.write("mutate.cjs", `
      const fs = require("node:fs");
      const target = ${JSON.stringify(target)}, link = ${JSON.stringify(link)};
      const how = ${JSON.stringify(mutation)};
      if (how === "change") fs.appendFileSync(target, "# changed\\n");
      if (how === "replace") { fs.copyFileSync(target, target + ".new"); fs.renameSync(target + ".new", target); }
      if (how === "recreate") { const bytes = fs.readFileSync(target); fs.unlinkSync(target); fs.writeFileSync(target, bytes); }
      if (how === "redirect") { fs.unlinkSync(link); fs.symlinkSync("second", link); }
    `);
    process.env.TRACT_RUN_CMD = cmd("pass") + " && node mutate.cjs";
    const r = await f.verify(undefined, undefined, coverageOpts);
    assert.equal(r.status, "blocked", JSON.stringify(r));
    assert.equal(r.gate, "tract_guard");
    assert.equal(r.coverage_exit_code, undefined);
  });
}

test("coverage detects behavior replacement during the coverage subprocess", { skip: process.platform === "win32" }, async t => {
  const f = await fixture(t, { coverage: true });
  const target = join(f.tmp, "external", "first", "behavior.yaml");
  f.write("checker.cjs", `
    const cp = require("node:child_process"), fs = require("node:fs");
    const args = process.argv.slice(2);
    const r = cp.spawnSync(${JSON.stringify(resolve(bin))}, args, { encoding: "utf8" });
    process.stdout.write(r.stdout || ""); process.stderr.write(r.stderr || "");
    if (args[0] === "coverage") { fs.copyFileSync(${JSON.stringify(target)}, ${JSON.stringify(target + ".new")}); fs.renameSync(${JSON.stringify(target + ".new")}, ${JSON.stringify(target)}); }
    process.exit(r.status ?? 3);
  `);
  f.write("checker", '#!/bin/sh\nexec node "$(dirname "$0")/checker.cjs" "$@"\n');
  fs.chmodSync(f.path("checker"), 0o755);
  process.env.TRACT_BIN = f.path("checker");
  const r = await f.verify(undefined, undefined, coverageOpts);
  assert.equal(r.status, "blocked", JSON.stringify(r));
  assert.equal(r.gate, "tract_guard");
});

test("coverage input parsing failure blocks the workload", { skip: process.platform === "win32" }, async t => {
  const f = await fixture(t, { coverage: true });
  fs.unlinkSync(join(f.tmp, "external", "first", "behavior.yaml"));
  const r = await f.verify(undefined, undefined, coverageOpts);
  assert.notEqual(r.status, "pass");
  assert.equal(r.gate, "tract_config");
  assert.equal(f.started(), false);
});

test("coverage blocks persistent behavior drift before the next workload", { skip: process.platform === "win32" }, async t => {
  const f = await fixture(t, { coverage: true });
  assert.equal((await f.verify(undefined, undefined, coverageOpts)).status, "pass");
  fs.unlinkSync(f.path("started"));
  fs.appendFileSync(f.path("selected.behavior.yaml"), "# drift\n");
  const r = await f.verify(undefined, undefined, coverageOpts);
  assert.equal(r.gate, "tract_guard");
  assert.equal(f.started(), false);
});

test("coverage observes every link when a link target contains ..", { skip: process.platform === "win32" }, async t => {
  const f = await fixture(t, { coverage: true });
  const ext = join(f.tmp, "external"), link = join(ext, "link"), hop = join(ext, "hop");
  fs.mkdirSync(join(ext, "first", "sub"));
  fs.mkdirSync(join(ext, "first", "other"));
  fs.symlinkSync("first/sub", hop);
  fs.unlinkSync(link);
  fs.symlinkSync("hop/..", link);
  f.write("redirect-hop.cjs", `
    const fs = require("node:fs");
    fs.unlinkSync(${JSON.stringify(hop)});
    fs.symlinkSync("first/other", ${JSON.stringify(hop)});
  `);
  process.env.TRACT_RUN_CMD = cmd("pass") + " && node redirect-hop.cjs";
  const r = await f.verify(undefined, undefined, coverageOpts);
  assert.equal(r.gate, "tract_guard", JSON.stringify(r));
  assert.equal(r.coverage_exit_code, undefined);
});

test("coverage blocks explicit behavior mutation during workload", { skip: process.platform === "win32" }, async t => {
  const f = await fixture(t, { coverage: true });
  process.env.TRACT_RUN_CMD = cmd("pass") + " && printf '# changed\\n' >> selected.behavior.yaml";
  const r = await f.verify(undefined, undefined, coverageOpts);
  assert.equal(r.gate, "tract_guard", JSON.stringify(r));
  assert.equal(r.coverage_exit_code, undefined);
});

test("coverage without a usable helper blocks before workload", { skip: process.platform === "win32" }, async t => {
  const f = await fixture(t, { coverage: true });
  delete process.env.TRACT_COVERAGE_INPUTS_BIN;
  const r = await f.verify(undefined, undefined, coverageOpts);
  assert.equal(r.gate, "tract_config");
  assert.equal(f.started(), false);
});

test("coverage detects behavior drift even if the workload is cancelled", { skip: process.platform === "win32", timeout: 15000 }, async t => {
  const f = await fixture(t, { coverage: true });
  const controller = new AbortController();
  const pending = f.verify("sleep", controller.signal, coverageOpts);
  try {
    for (let i = 0; i < 250 && !f.started(); i++) await wait(20);
    assert.ok(f.started());
    fs.appendFileSync(f.path("selected.behavior.yaml"), "# changed\n");
  } finally {
    controller.abort();
  }
  const r = await pending;
  assert.equal(r.status, "blocked", JSON.stringify(r));
  assert.equal(r.gate, "tract_guard");
});

for (const mutation of ["change", "delete", "redirect"]) {
  test("status reports protected behavior drift and verify still blocks: " + mutation, { skip: process.platform === "win32" }, async t => {
    const f = await fixture(t, { coverage: true });
    assert.equal((await f.verify(undefined, undefined, coverageOpts)).status, "pass");
    const clean = await f.status();
    assert.equal(clean.level, "info");
    assert.match(clean.text, /^\[tract\] LOCKED\n/);
    assert.deepEqual(JSON.parse(clean.text.split("\n").slice(1).join("\n")).changed_or_removed, []);
    if (mutation === "change") fs.appendFileSync(f.path("selected.behavior.yaml"), "# drift\n");
    if (mutation === "delete") fs.unlinkSync(f.path("selected.behavior.yaml"));
    if (mutation === "redirect") {
      const link = join(f.tmp, "external", "link");
      fs.unlinkSync(link);
      fs.symlinkSync("second", link);
    }
    const status = await f.status();
    assert.equal(status.level, "error");
    assert.match(status.text, /^\[tract\] DRIFT\n/);
    const drift = JSON.parse(status.text.split("\n").slice(1).join("\n")).changed_or_removed;
    const expected = mutation === "redirect" ? "../external/link/behavior.yaml" : "selected.behavior.yaml";
    assert.ok(drift.includes(expected), JSON.stringify(drift));
    const r = await f.verify(undefined, undefined, coverageOpts);
    assert.equal(r.gate, "tract_guard");
    assert.ok(r.changed_or_removed.includes(expected));
  });
}


test("reviewed behavior deletion can close editing but missing references block coverage", { skip: process.platform === "win32" }, async t => {
  const f = await fixture(t, { coverage: true });
  assert.equal((await f.verify(undefined, undefined, coverageOpts)).status, "pass");
  await f.edit();
  fs.unlinkSync(f.path("selected.behavior.yaml"));
  await f.edit();
  const status = await f.status();
  assert.match(status.text, /^\[tract\] LOCKED\n/);
  const report = JSON.parse(status.text.split("\n").slice(1).join("\n"));
  assert.ok(!report.behavior_inputs.includes("selected.behavior.yaml"));
  assert.equal((await f.verify()).status, "pass");
  fs.unlinkSync(f.path("started"));
  // A valid replacement denominator does not excuse the stale contract ref.
  const r = await f.verify(undefined, undefined, { behaviors: ["../external/first/behavior.yaml"] });
  assert.notEqual(r.status, "pass");
  assert.equal(r.gate, "tract_config");
  assert.equal(f.started(), false);
});

test("reviewed behavior rename is rediscovered and locked for coverage", { skip: process.platform === "win32" }, async t => {
  const f = await fixture(t, { coverage: true });
  assert.equal((await f.verify(undefined, undefined, coverageOpts)).status, "pass");
  await f.edit();
  fs.renameSync(f.path("selected.behavior.yaml"), f.path("replacement.behavior.yaml"));
  f.write(f.spec, fs.readFileSync(f.path(f.spec), "utf8").replace("selected.behavior.yaml", "replacement.behavior.yaml"));
  await f.edit();
  assert.match((await f.status()).text, /^\[tract\] LOCKED\n/);
  const r = await f.verify(undefined, undefined, { behaviors: ["replacement.behavior.yaml"] });
  assert.equal(r.status, "pass", JSON.stringify(r));
  assert.ok(await f.blocked("replacement.behavior.yaml"));
});

test("unreadable behavior snapshot does not silently retire a path", { skip: process.platform === "win32" }, async t => {
  const f = await fixture(t, { coverage: true });
  assert.equal((await f.verify(undefined, undefined, coverageOpts)).status, "pass");
  await f.edit();
  fs.unlinkSync(f.path("selected.behavior.yaml"));
  fs.mkdirSync(f.path("selected.behavior.yaml"));
  await f.edit();
  assert.match((await f.status()).text, /^\[tract\] OPEN\n/);
  assert.equal((await f.verify()).gate, "tract_guard");
});


test("reviewed broken link remains locked and editing stays open", { skip: process.platform === "win32" }, async t => {
  const f = await fixture(t, { coverage: true });
  assert.equal((await f.verify(undefined, undefined, coverageOpts)).status, "pass");
  await f.edit();
  const link = join(f.tmp, "external", "link");
  fs.unlinkSync(link);
  fs.symlinkSync("missing-target", link);
  await f.edit();
  assert.match((await f.status()).text, /^\[tract\] OPEN\n/);
  assert.equal((await f.verify()).gate, "tract_guard");
});

test("reviewed unreadable input remains locked and editing stays open", { skip: process.platform === "win32" || process.getuid?.() === 0 }, async t => {
  const f = await fixture(t, { coverage: true });
  assert.equal((await f.verify(undefined, undefined, coverageOpts)).status, "pass");
  await f.edit();
  fs.chmodSync(f.path("selected.behavior.yaml"), 0);
  try {
    await f.edit();
    assert.match((await f.status()).text, /^\[tract\] OPEN\n/);
    assert.equal((await f.verify()).gate, "tract_guard");
  } finally { fs.chmodSync(f.path("selected.behavior.yaml"), 0o600); }
});
