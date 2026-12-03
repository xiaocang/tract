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
// Reject values JSON would silently rewrite, such as NaN becoming null.
function assertJson(value: unknown): void {
  const kind = typeof value;
  if (kind === "number" && !Number.isFinite(value)) throw new TypeError("non-finite number in event data");
  if (kind === "undefined" || kind === "function" || kind === "symbol") throw new TypeError(`unsupported ${kind} in event data`);
  const hook = (value as { toJSON?: unknown } | null)?.toJSON;
  if (typeof hook === "function") throw new TypeError("toJSON in event data would replace the recorded value");
  if (Array.isArray(value)) {
    for (let i = 0; i < value.length; i++) assertJson(value[i]); // holes included
  } else if (value && kind === "object") {
    for (const inner of Object.values(value as Record<string, unknown>)) assertJson(inner);
  }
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
      if (data != null) assertJson(data);
      write({ type:"event", id:id(), trace_id:trace, scope_id:root, seq:++n, name:event, kind:"emit", data, src:src(2) });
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
