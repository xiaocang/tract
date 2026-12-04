// Minimal Node.js stdlib-only tract-evidence/0.1 collector; copy into your project.
// process.getBuiltinModule keeps this file working under both CommonJS and ESM.
declare const process: {
  env: Record<string, string | undefined>;
  cwd(): string;
  getBuiltinModule(id: string): any;
};
const fs = process.getBuiltinModule("fs");
const path = process.getBuiltinModule("path");
const randomUUID: () => string = process.getBuiltinModule("crypto").randomUUID;

const file = process.env.TRACT_EVIDENCE || "";
const run = file ? randomUUID() : "";
let seq = 0;
if (file) {
  fs.writeFileSync(file, "", { mode: 0o600 }); // truncate stale evidence once
  fs.appendFileSync(file, JSON.stringify({ type:"meta", spec:"tract-evidence/0.1", run_id:run, sdk:"tract-typescript/0.1", ts:Date.now() }) + "\n");
}
// Recover the first external caller frame and normalize its path for JSONL.
function src(depth = 2) {
  const stack = new Error().stack?.split("\n")[depth + 1]?.trim() || "";
  const open = stack.lastIndexOf(" (");
  const func = open >= 0 ? stack.slice(0, open).replace(/^at /, "") : "";
  const loc = (open >= 0 ? stack.slice(open + 2, -1) : stack.replace(/^at /, "")).replace(/^file:\/\//, "");
  const m = loc.match(/^(.*):(\d+):(\d+)$/);
  if (!m) return {};
  const f = path.relative(process.cwd(), m[1]).split(path.sep).join("/");
  return { file:f, line:Number(m[2]), func };
}
// Copy the payload once, refusing values JSON would rewrite (NaN, holes, toJSON),
// so the recorded value is exactly the value that was checked.
function snapshot(value: unknown): unknown {
  const kind = typeof value;
  if (kind === "number") { if (!Number.isFinite(value)) throw new TypeError("non-finite number in event data"); return value; }
  if (kind === "undefined" || kind === "function" || kind === "symbol" || kind === "bigint") throw new TypeError(`unsupported ${kind} in event data`);
  if (value === null || kind !== "object") return value;
  if (typeof (value as { toJSON?: unknown }).toJSON === "function") throw new TypeError("toJSON in event data would replace the recorded value");
  if (Array.isArray(value)) return value.map((_, i) => snapshot(value[i])); // holes included
  const copy: Record<string, unknown> = Object.create(null); // own __proto__ stays data
  for (const [key, inner] of Object.entries(value as Record<string, unknown>)) copy[key] = snapshot(inner);
  return copy;
}

// Records are newline-delimited JSON objects, one per write.
function write(v: object) {
  if (!file) return;
  fs.appendFileSync(file, JSON.stringify(v) + "\n");
}
function id() {
  seq += 1;
  return `${run}-${seq}`;
}

/** One recorded launch: emit() records work that names it as the parent. */
export interface Spawned {
  readonly id: string;
  emit(name: string, data?: Record<string, unknown> | null): void;
  finish(): void;
}

export type Emit = (name: string, data?: Record<string, unknown> | null) => void;

const inert = (): Spawned => ({ id: "", emit: () => {}, finish: () => {} });

/**
 * Record a scope that may launch work finishing after the body returns.
 * The close reports the work still outstanding, so a scope that leaves a spawn
 * unfinished is never written as a reliable close.
 */
function scopeImpl<T>(name: string, fn: (emit: Emit, spawn: (name: string) => Spawned) => T): T {
  if (!file) {
    return fn(() => {}, inert);
  }
  const root = id(), trace = run;
  let n = 1, broken = false, closed = false, pending = 0;
  write({ type:"event", id:root, trace_id:trace, scope_id:root, seq:n, name, kind:"scope", src:src(3) });
  const record = (event: string, data: Record<string, unknown> | null | undefined, parent?: string) => {
    try {
      if (data != null && (typeof data !== "object" || Array.isArray(data))) throw new TypeError("event data must be an object or null");
      const copy = data == null ? data : snapshot(data);
      const line: Record<string, unknown> = { type:"event", id:id(), trace_id:trace, scope_id:root, seq:++n, name:event, kind:"emit", data:copy, src:src(3) };
      if (parent !== undefined) line.parent_id = parent;
      write(line);
    } catch (e) { broken = true; throw e; }
  };
  const emit: Emit = (event, data) => { if (!closed) record(event, data); };
  const spawn = (spawnName: string): Spawned => {
    if (closed) return inert();
    const launch = id();
    try {
      write({ type:"event", id:launch, trace_id:trace, scope_id:root, seq:++n, name:spawnName, kind:"spawn", src:src(2) });
    } catch (e) { broken = true; throw e; }
    pending += 1;
    let finished = false;
    return {
      id: launch,
      emit: (event, data) => { if (!closed) record(event, data, launch); },
      finish: () => { if (finished || closed) return; finished = true; pending -= 1; },
    };
  };
  const close = (complete: boolean) => {
    if (closed) return;
    closed = true;
    write({ type:"close", trace_id:trace, scope_id:root, complete: complete && !broken && pending === 0, pending_async: pending });
  };
  try {
    const result = fn(emit, spawn);
    if (result && typeof (result as any).then === "function") {
      return Promise.resolve(result).then(
        value => { close(true); return value; },
        error => { close(false); throw error; }
      ) as T;
    }
    close(true);
    return result;
  } catch (e) { close(false); throw e; }
}

export function asyncScope<T>(name: string, fn: (emit: Emit, spawn: (name: string) => Spawned) => T): T {
  return scopeImpl(name, fn);
}

/** Record a synchronous or promise-returning scope; close it on every exit. */
export function scope<T>(name: string, fn: (emit: Emit) => T): T {
  return scopeImpl(name, emit => fn(emit));
}
