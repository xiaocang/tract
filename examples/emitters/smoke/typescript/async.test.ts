import { readFileSync } from "node:fs";
import { expect, it } from "vitest";
import { asyncScope, scope } from "../../typescript/tract";

type Record = { [key: string]: any };

function readEvidence(): Record[] {
  const path = process.env.TRACT_EVIDENCE;
  if (!path) throw new Error("TRACT_EVIDENCE is not set");
  return readFileSync(path, "utf8").split("\n").filter(Boolean).map(line => JSON.parse(line));
}

function scopeRoot(records: Record[], name: string): Record {
  const root = records.find(r => r.type === "event" && r.kind === "scope" && r.name === name);
  if (!root) throw new Error(`no scope root named ${name}`);
  return root;
}

function scopeClose(records: Record[], rootId: string): Record {
  const close = records.find(r => r.type === "close" && r.scope_id === rootId);
  if (!close) throw new Error(`no close for scope ${rootId}`);
  return close;
}

function byName(records: Record[], scopeId: string, name: string): Record {
  const found = records.find(r => r.type === "event" && r.scope_id === scopeId && r.name === name);
  if (!found) throw new Error(`no event ${name} in scope ${scopeId}`);
  return found;
}

it("marks a caught spawn write failure incomplete", () => {
  asyncScope("async.spawn.failure", (_emit, spawn) => {
    expect(() => spawn(1n as any)).toThrow();
  });
  const records = readEvidence();
  const close = scopeClose(records, scopeRoot(records, "async.spawn.failure").id);
  expect(close.complete).toBe(false);
  expect(close.pending_async).toBe(0);
});

it("records application call sites for both scope entry points", () => {
  scope("source.sync", emit => emit("source.sync.emit"));
  asyncScope("source.async", (emit, spawn) => {
    emit("source.async.emit");
    const work = spawn("source.spawn");
    work.emit("source.spawn.emit");
    work.finish();
  });
  const records = readEvidence();
  for (const name of ["source.sync", "source.sync.emit", "source.async", "source.async.emit", "source.spawn", "source.spawn.emit"]) {
    const event = records.find(r => r.type === "event" && r.name === name);
    expect(event?.src.file).toBe("examples/emitters/smoke/typescript/async.test.ts");
    expect(event?.src.line).toBeGreaterThan(0);
  }
});

it("links a spawn to its work and closes reliably when the work finishes", () => {
  asyncScope("async.finished", (emit, spawn) => {
    emit("async.request", { ok: true });
    const work = spawn("async.work");
    expect(work.id).not.toBe("");
    work.emit("async.work.done", { ok: true });
    work.finish();
  });

  const records = readEvidence();
  const root = scopeRoot(records, "async.finished");
  const launch = byName(records, root.id, "async.work");
  expect(launch.kind).toBe("spawn");
  expect(byName(records, root.id, "async.work.done").parent_id).toBe(launch.id);
  const close = scopeClose(records, root.id);
  expect(close.complete).toBe(true);
  expect(close.pending_async).toBe(0);
});

it("does not report a reliable close while work is still outstanding", () => {
  asyncScope("async.orphan", (_emit, spawn) => {
    const work = spawn("async.work");
    work.emit("async.work.done", { ok: true });
    // no finish(): the work is still outstanding when the scope ends
  });

  const records = readEvidence();
  const root = scopeRoot(records, "async.orphan");
  const close = scopeClose(records, root.id);
  expect(close.complete).toBe(false);
  expect(close.pending_async).toBe(1);
});

it("accepts a late finish without writing after the close", () => {
  let work: any;
  asyncScope("async.late-finish", (_emit, spawn) => { work = spawn("async.work"); });
  const before = readEvidence().length;

  work.finish();
  work.finish();

  expect(readEvidence().length).toBe(before);
});
