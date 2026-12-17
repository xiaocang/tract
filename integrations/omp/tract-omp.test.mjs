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

async function fixture(t, { draft = false, nested = false } = {}) {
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
  if (!draft) write(spec, contract);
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
  async function verify(mode, signal) {
    const params = mode ? { cmd: cmd(mode) } : {};
    const result = await tools.tract_verify.execute("call", params, signal, undefined, ctx);
    const report = JSON.parse(result.content[0].text);
    assert.equal(!!result.isError, report.status !== "pass");
    return report;
  }
  const edit = () => commands["tract-edit"].handler("", ctx);
  const review = async args => {
    await commands["tract-redteam"].handler(args, ctx);
    return notes.at(-1);
  };
  return { spec, write, git, path, verify, blocked, edit, review, started: () => fs.existsSync(path("started")) };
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
