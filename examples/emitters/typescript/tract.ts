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

/** Record a synchronous or promise-returning scope; close it on every exit. */
export function scope<T>(name: string, fn: (emit: (name: string, data?: Record<string, unknown> | null) => void) => T): T {
  if (!file) {
    return fn(() => {});
  }
  const root = id(), trace = run;
  let n = 1, broken = false;
  write({ type:"event", id:root, trace_id:trace, scope_id:root, seq:n, name, kind:"scope", src:src(2) });
  const emit = (event: string, data?: Record<string, unknown> | null) => {
    try {
      if (data != null && (typeof data !== "object" || Array.isArray(data))) throw new TypeError("event data must be an object or null");
      const copy = data == null ? data : snapshot(data);
      write({ type:"event", id:id(), trace_id:trace, scope_id:root, seq:++n, name:event, kind:"emit", data:copy, src:src(2) });
    } catch (e) { broken = true; throw e; }
  };
  try {
    const result = fn(emit);
    if (result && typeof (result as any).then === "function") {
      return Promise.resolve(result).then(
        value => { write({ type:"close", trace_id:trace, scope_id:root, complete:!broken, pending_async:0 }); return value; },
        error => { write({ type:"close", trace_id:trace, scope_id:root, complete:false, pending_async:0 }); throw error; }
      ) as T;
    }
    write({ type:"close", trace_id:trace, scope_id:root, complete:!broken, pending_async:0 });
    return result;
  } catch (e) { write({ type:"close", trace_id:trace, scope_id:root, complete:false, pending_async:0 }); throw e; }
}
