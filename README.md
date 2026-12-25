# tract

**Verify runtime business rules against language-independent YAML contracts.**

tract checks recorded execution evidence from your existing tests against behavioral rules that must hold across refactors and AI-assisted changes—in CI or locally.

```text
Existing tests (+ generic recorder) ──▶ evidence.jsonl ──▶ tract check ──▶ PASS  (0)
                                                                       ├──▶ FAIL  (1) ──▶ fix the behavior
                                                                       └──▶ INSUF (2) ──▶ gather more evidence
```

Unlike normal assertions that only pass or fail, **`INSUF`** tells you when the evidence is missing or incomplete (for example, a branch was never exercised or a scope never closed), instead of letting a gap silently pass.

## When to use tract

### Good fit

- **Cross-step business rules & side effects** — ordering (`precedes`), prohibitions (`forbids`, e.g., *a cache hit must never call upstream*), retry limits, value preservation across steps (`preserve`), and preventing error/secret leaks.
- **Refactor-safe & coding-agent guardrails** — contracts check runtime events rather than class or function names, so internal refactors don't break contracts while broken rules (`FAIL`) and missing test cases (`INSUF`) are caught automatically.
- **Any language or stack** — tract only reads JSON Lines evidence. Use a starter emitter (Go, Python, TypeScript, C#, Lua), an OpenTelemetry adapter, or a log converter.

### Keep in native unit tests

- **Input/output fixture tables & exact equality** (`expected == actual`) — native test runners (`go test`, Jest, pytest, xUnit) already handle table-driven assertions better.
- **Pure function unit tests** — if a single function's return value is all you need to check, write a unit test.
- **Pre-computed verdicts** — don't emit `passed: true` from your test; emit raw boundary facts and let the YAML contract decide.

See [Contract authoring patterns](docs/patterns.md#boundaries-and-anti-patterns) for concrete examples.

## How it works (3 steps)

### 1. Wrap your existing tests with a generic recorder

You don't need to write separate tract-only tests. Wrap your existing test suite (via test-runner hooks, a shared test harness, boundary middleware/test doubles, or an OpenTelemetry/log adapter) with a thin generic recorder that writes raw boundary events to `$TRACT_EVIDENCE` when set, and stays a no-op otherwise.

```ts
// Shared test harness / hook wrapping existing tests (not a standalone tract test)
export function withOrderRecorder(run: () => Promise<void>) {
  return tract.scope("order.process", async emit => {
    onCatalogLookup(item => emit("order.line", { sku: item.sku, catalog_found: item.found }));
    onPaymentAttempt(res => emit("payment.attempt", { status: res.status }));
    onOrderRejected(err => emit("order.rejected", { reason: err.code }));
    await run();
  });
}
```

Single-file, zero-dependency starter emitters for **Go, Python, TypeScript, C#, and Lua** are in [`examples/emitters`](examples/emitters/README.md) to help you build that recorder.

### 2. Write a YAML contract

Describe the behavioral rules that must hold for that scope (excerpt from [`examples/order.tract.yaml`](examples/order.tract.yaml)):

```yaml
spec: tract/0.1
scope: order.process
rules:
  - id: reject_unknown_item
    when: "any(order.line, !it.data.catalog_found)"
    requires: [order.rejected]
    forbids: [payment.attempt]
invariants:
  - id: retry_transient_charge_once
    when: "any(payment.attempt, it.data.status == 503)"
    assert: "!any(payment.attempt, it.data.status == 503 && followed_by(payment.attempt, 2))"
  - id: hide_provider_errors
    when: "any(payment.attempt, it.err != null)"
    assert: "!any(payment.attempt, it.err != null && it.err.message != '' && contains(field(order.response, body), it.err.message))"
```

### 3. Run in GitHub Actions (or locally)

#### GitHub Actions

Run your tests to produce `evidence.jsonl`, then check it with `xiaocang/tract`:

```yaml
- name: Run tests and record evidence
  env:
    TRACT_EVIDENCE: evidence.jsonl
  run: npm test # or go test, pytest, dotnet test, etc.

- name: Check behavior contracts
  uses: xiaocang/tract@v1.3.3
  with:
    contract: contracts/*.tract.yaml # single path or glob pattern
    evidence: evidence.jsonl         # single path or glob pattern (e.g. evidence/*.jsonl)
    svg-dir: ${{ runner.temp }}/tract-reports # optional visual reports (use `svg` for a single contract)
```

> **Tip:** Pin an exact release tag (e.g., `@v1.3.3`) to download the verified prebuilt binary. Moving tags like `@v1` build from source and require Go on the runner.

Each run automatically writes a verdict summary (pass/fail/insuf counts, failed rule IDs, and unclosed scopes) to the **GitHub Actions Step Summary**.

**Action inputs**

| Input | Required | Description |
| --- | --- | --- |
| `contract` | Yes | Path or glob pattern (e.g., `contracts/*.tract.yaml`) for `.tract.yaml` contract(s). Recursive `**` needs bash 4+ (not the macOS system bash). |
| `evidence` | Yes | Path or glob pattern (e.g., `evidence/*.jsonl`) for recorded `.jsonl` evidence file(s). |
| `svg` | No | Output path for an interactive SVG report when checking a single contract and evidence file. |
| `svg-dir` | No | Output directory for per-pair SVG reports and `manifest.json` when checking multiple contracts/evidence files. |
| `dialect-dir` | No | Directory of reusable dialect YAML files. |
| `format` | No | Log output format: `text` (default) or `json`. |
| `src-hygiene` | No | Gate evidence source paths before checking: `portable` or `strict`. |
| `expect-exit-code` | No | Expect a specific exit code (`0`–`3`), useful for negative-control tests. |

**Action outputs:** `verdict` (`PASS`, `FAIL`, `INSUF`, or `ERROR`) and `exit-code` (`0`, `1`, `2`, or `3`). See [CI & contract linting](docs/ci.md) for all options (`expect-stderr`, `runner-path`, and `xiaocang/tract/lint`).

#### Local CLI

Install with Go 1.23+ (or download a prebuilt binary from [Releases](https://github.com/xiaocang/tract/releases)):

```sh
go install github.com/xiaocang/tract/cmd/tract@latest
```

```sh
tract check contracts/order.tract.yaml evidence.jsonl
tract check contracts/order.tract.yaml evidence.jsonl --svg report.svg
tract check contracts/order.tract.yaml evidence.jsonl --explain   # inspect rule dependencies
tract coverage --behavior contracts/order.behavior.yaml \
  --contract contracts/order.tract.yaml --evidence evidence.jsonl # measure behavior coverage
```

## Visual reports

Pass `--svg report.svg` (or the `svg` action input) to generate a standalone interactive SVG showing execution traces and rule verdicts (`PASS`, `FAIL`, `INSUF`)—open it in a browser to search, zoom, and inspect events.

![Illustrative view of tract evidence and verdicts](examples/hello/graph-preview.svg)

## Documentation

- [Contract authoring patterns](docs/patterns.md) — boundaries, anti-patterns, and event modeling
- [Recording evidence from tests](examples/emitters/README.md) — copy-pasteable emitters for Go, Python, TypeScript, C#, and Lua
- [CI actions and contract linting](docs/ci.md) — full action reference, negative controls, and dry-run validation
- [Copy-ready coding agent workflow](prompts/agent-workflow.md) — using tract with coding agents
- [Contract specification](docs/spec.md) — full YAML syntax, expressions, dialects, and coverage
- [Evidence JSONL protocol](docs/evidence-protocol.md) — wire format for custom producers
- [Contributing](CONTRIBUTING.md) · [MIT License](LICENSE)

> **Status:** Early proof of concept (`tract/0.1` and `tract-evidence/0.1`). Formats and behavior may evolve.
