# Minimal evidence collectors

Each collector is a single-file, standard-library-only starting point. Copy the file into your project and set `TRACT_EVIDENCE` to a JSONL path before starting the test process. The process truncates that file once, writes one `meta` record, and then records scopes, source locations and closes. When the variable is unset, calls execute without writing evidence.

| Language | Copy this file | Runtime |
| --- | --- | --- |
| Go | [`go/tract.go`](go/tract.go) | Go 1.23+ |
| Python | [`python/tract.py`](python/tract.py) | Python 3.9+ |
| TypeScript | [`typescript/tract.ts`](typescript/tract.ts) | Node.js 22+ (`process.getBuiltinModule`) |
| C# | [`csharp/Tract.cs`](csharp/Tract.cs) | .NET 6+ |
| Lua | [`lua/tract.lua`](lua/tract.lua) | Lua 5.3+ |

## Use it from a test

Set `TRACT_EVIDENCE` before the test process starts. Each snippet below records one scope and closes it automatically.

**Go**
```go
func TestOrder(t *testing.T) {
  tract.Scope("order.process", func(emit tract.Emit) {
    emit("order.saved", map[string]any{"id": 42})
  })
}
```

**Python**
```python
def test_order():
    with tract.scope("order.process") as emit:
        order_id = save_order()
        emit("order.saved", {"id": order_id})
    assert order_id
```

**TypeScript**
```ts
async function testOrder() {
  await tract.scope("order.process", emit => {
    emit("order.saved", { id: 42 });
  });
}
```

**C#**
```csharp
void TestOrder() {
  Tract.Scope("order.process", emit => {
    emit("order.saved", new { id = 42 });
  });
}
```

For asynchronous C# code, use `await Tract.RunAsync("order.process", async emit => { ... })`.
`Scope` and `AsyncScope` accept synchronous delegates; an `async void` delegate cannot be
awaited and is rejected when evidence is enabled. `RunAsync` also has an overload that supplies
`spawn` for explicitly tracked child work. An exception is rethrown unchanged after an incomplete
close; `close.err` contains the exception type, without its message or stack trace.

**Lua**
```lua
local function test_order()
  tract.scope("order.process", function(emit)
    emit("order.saved", { id = 42 })
  end)
end
```

Then run `tract check contract.tract.yaml "$TRACT_EVIDENCE"`.

## Launch work that outlives the callback

Every collector also offers an async scope: `AsyncScope` (Go, C#), `async_scope` (Python, Lua) and
`asyncScope` (TypeScript). It hands the callback a `spawn` function next to `emit`. `spawn(name)`
records a `kind: "spawn"` event and returns a handle: `handle.id` is the launch record,
`handle.emit(event, data)` writes work whose `parent_id` is that launch, and `handle.finish()`
releases the outstanding-work slot. The close reports how many launches are unfinished, so a scope
that leaves one open is written with `complete: false` and a non-zero `pending_async`.

**Go**
```go
tract.AsyncScope("order.process", func(emit tract.Emit, spawn tract.Spawn) {
  work := spawn("order.receipt")
  go func() {
    defer work.Finish()
    work.Emit("order.receipt.sent", map[string]any{"channel": "email"})
  }()
})
```

**Python**
```python
with tract.async_scope("order.process") as (emit, spawn):
    work = spawn("order.receipt")
    with ThreadPoolExecutor() as pool:
        pool.submit(notify, work)  # notify calls work.emit(...) then work.finish()
```

A contract proves that link with `async_from`:

```yaml
spec: tract/0.1
scope: order.process
invariants:
  - id: receipt_lineage
    async_from: order.receipt
    target: order.receipt.sent
```

The scope passes only when it closes reliably, so an unfinished launch yields `INSUF` rather than a
false `PASS`. [`async.tract.yaml`](smoke/async.tract.yaml) and
[`async-unfinished.tract.yaml`](smoke/async-unfinished.tract.yaml) are the two cases every language
smoke test covers.

The examples intentionally keep event data caller supplied. Avoid placing secrets or personal data in evidence. Source file paths are made relative to the process working directory and use POSIX separators; source lines may be zero where runtime symbols are unavailable. Each collector counts launched work: a scope closed while a launch is unfinished records `complete: false` with the outstanding count instead of claiming a reliable close. Event data must be an object (or absent); a payload the collector cannot record, such as a non-finite number or an unserializable value, leaves the scope closed but incomplete, so a check reports `INSUF` instead of proving absence.

The CI smoke workflow runs these collectors from Go's test package, [pytest](https://github.com/pytest-dev/pytest), [Vitest](https://github.com/vitest-dev/vitest), [xUnit](https://github.com/xunit/xunit) and [Busted](https://github.com/lunarmodules/busted), then checks the generated evidence with tract. Third-party test-runner versions are pinned in the workflow and smoke project. This covers common test-runner call stacks without cloning full application repositories in every PR build.

## Source locations

Every collector writes `src.file`, `src.func` and `src.line` from the call stack, and the value
should name the checkout, not the build machine:

- **Relative POSIX paths.** C# resolves the checkout from `TRACT_SOURCE_ROOT`, or by walking up
  from the current directory to `.git`. The source file must exist inside that root. Missing sources or links resolving outside the root are not written: an invalid scope source suppresses its scope,
  while an invalid event source leaves its scope incomplete. Other collectors may use different
  source-root conventions until they are upgraded to the emitter specification.
- **The method, not the state machine.** An `async` method shows up as `<Outer>d__12.MoveNext`;
  the collector reports `Outer`, which is what a reader recognizes and what survives the compiler
  renumbering. A bare `d__12.MoveNext` names nothing findable, so it is left as it is.
- **One event per observation.** `Snapshot(emit, name, fields...)` writes every field of one
  observation as a single record. Splitting fields across records makes the next reader rebuild what
  happened from timestamps.

The Python collector discovers the checkout from the scope's call site. Set
`TRACT_SOURCE_ROOT` to override this when running outside a Git checkout. A
scope whose source cannot be resolved is omitted. An unresolved source within a
recorded scope drops that observation and closes the scope as incomplete. A
business exception escapes unchanged. The close records its type without
reading its message.

## Limits worth knowing

- One session per process: the collector truncates the file at startup, so give each test process its own `TRACT_EVIDENCE` path.
- Event data must be a map that JSON can represent. Sequences, scalars, non-finite numbers and values the runtime cannot serialize are rejected, and the scope closes incomplete, so a check reports `INSUF` rather than proving absence from evidence that was never recorded.
- Source locations come from the runtime's call stack. Release builds or minified stacks may not provide usable symbols. The C# collector omits an unlocatable scope, or drops an unlocatable event and marks its scope incomplete.
- `spawn` counts work only while the scope is open. A handle finished after the close cannot rewrite the record, and a launch the callback never reports through `spawn` is invisible to the ledger.
- C# accepts JSON-shaped values in string-keyed maps, arrays, and plain public properties. Values requiring implicit conversion (such as dates, enums, or binary arrays), public fields, and custom JSON property mappings are rejected instead of silently rewritten or omitted.
- Nothing is redacted here. Pass only the fields your contract needs.

For the Go reference emitter, `TRACT_SRC_ROOT` remains supported as a legacy alias when `TRACT_SOURCE_ROOT` is unset.
