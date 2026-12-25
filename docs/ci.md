# CI and linting


This repository ships a composite action at its root, so a workflow can use it
by tag (the moving major tag `@v1` or an exact release such as `@v1.0.0`).

**The prebuilt binary path needs a pinned release tag.** The action downloads and
verifies a published release archive only when the ref is an exact `vX.Y.Z`
release. The moving `@v1` tag, branch refs, and local action paths always build
from source: they need Go on the runner, they are slower, and the resulting
binary reports `dev` as its version. Releases published before download support
landed have no download path at all, so pinning one of them still builds from
source.

```yaml
- uses: xiaocang/tract@v1
  with:
    contract: path/to/contract.tract.yaml
    evidence: path/to/evidence.jsonl
    require-scenario-coverage: 'true'
```

Use a Tract ref that includes scenario coverage with this input. Start with the
[test-backed contract example](patterns.md#test-backed-contracts).

Optional inputs mirror the CLI flags:

| Input | Passed as | Use |
| --- | --- | --- |
| `dialect-dir` | `--dialect-dir` | Load or override dialects from your repository. |
| `svg` | `--svg` | Write the report SVG, for example to upload as a build artifact. |
| `format` | `--format` | Choose `text` (default) or `json` for the action log. |
| `expect-exit-code` | | Require a particular check exit code, from `0` to `3`. |
| `expect-stderr` | | Require a single-line, literal, case-sensitive substring in the check's standard error. |
| `src-hygiene` | `--src-hygiene` | Gate the evidence before any verdict; `portable` or `strict`. |
| `require-scenario-coverage` | `--require-scenario-coverage` | Require the scenario declaration. Use `'true'` for new test-backed contracts. Defaults to `'false'`. |

```yaml
- uses: xiaocang/tract@v1
  with:
    contract: contracts/service.tract.yaml
    evidence: evidence/run.jsonl
    dialect-dir: contracts/dialects
    svg: ${{ runner.temp }}/report.svg
- uses: actions/upload-artifact@v4
  with:
    name: tract-report
    path: ${{ runner.temp }}/report.svg
```

For exact `vX.Y.Z` release refs such as `@v1.0.0`, the action attempts to download the
corresponding release archive, verifies its checksum and checks the binary's
reported version. A missing archive falls back to building from the action
checkout. Moving tags such as `@v1`, branches, and local actions also build
from source. A checksum or version mismatch fails the step. The `runner-path`
output is `download` or `build`. Checksums and reported versions do not prove
that a movable tag still points to the commit used to build the archive.

The action runs `tract check` in the caller workspace. Relative input paths therefore resolve against the calling
repository, not the action. The step fails with the CLI's exit code: 1 for a
failed verdict, 2 for insufficient evidence, 3 for invalid input.

The action exposes `exit-code` and `verdict` outputs. To check that a negative
control fails for the intended reason, set `expect-exit-code`:

```yaml
- id: negative-control
  uses: xiaocang/tract@v1
  with:
    contract: contracts/service.tract.yaml
    evidence: evidence/expected-failure.jsonl
    expect-exit-code: '1'
- run: echo "${{ steps.negative-control.outputs.verdict }}"
```

The step succeeds only when the actual code matches the expectation. The
verdict is `PASS`, `FAIL`, `INSUF`, or `ERROR` for codes 0, 1, 2, or other
codes respectively. Outputs describe the check itself; failures before the
check starts do not produce them.

Use `expect-stderr` with an expected error code to check the reason too. It
matches literal text, not a regular expression; newline and carriage return
characters are rejected. A mismatch fails the step even
when the exit code matches. Without `expect-exit-code`, the original exit code
still determines whether the step succeeds.

```yaml
- uses: xiaocang/tract@v1
  with:
    contract: missing-contract.yaml
    evidence: examples/hello/pass.jsonl
    expect-exit-code: '3'
    expect-stderr: 'contract missing-contract.yaml'
```

For a completed check, the action also writes rule verdict counts, failed rule
IDs, and missing close records to the GitHub step summary, including on failure
or insufficient evidence. Invalid inputs report an error in the log. Select
`format: json` for the structured report in the action log; see
[CLI and CI](spec.md#6-cli-and-ci).
The default text log is rendered from that same structured report, so it may
differ slightly from the CLI's human-readable layout.

Behavior contracts get a deterministic lint before any evidence exists:

```yaml
- uses: xiaocang/tract/lint@v1
  with:
    contracts: 'contracts/*.behavior.yaml'
    strict: true   # also fail on warnings
```

Executable contracts and their dialects can also be validated without evidence:

```sh
tract check --dry-run contracts/service.tract.yaml --dialect-dir contracts/dialects
```

This loads and desugars the contract and validates it with the same parser as
`tract check`; it does not evaluate rules or produce a verdict.
Add `--explain` to list the contract's static dependencies, or combine it with
`--format json` to receive the dependency model as JSON. A normal
`tract check contract.tract.yaml evidence.jsonl --explain` also marks dependencies
observed during that run. `static` means the run did not record a read; it does
not prove that the dependency was irrelevant. Observed paths and event names are
reported without business values; `--show-values` explicitly enables values in
diagnostics. An unresolved path or an ambiguity remains visible in the output.
JSON verdicts also contain structured `diagnostics` with a reason code and
available location fields; consumers should use these fields rather than parse
the human-readable reason.

For multi-contract checks or behavior coverage, invoke the CLI directly. The
root composite action above accepts one contract and one evidence path per
step; its inputs do not expose batch checking or coverage:

```sh
tract check --contract examples/order.tract.yaml \
  --evidence examples/order-all.jsonl --format json
tract coverage --behavior examples/order.behavior.yaml \
  --contract examples/order.tract.yaml --evidence examples/order-all.jsonl \
  --format json
```

Repeat the input flags for multiple files. Batch checking rejects duplicate
`(run_id, scope_id)` identities across evidence files. Coverage exits `2` for
unbound, unexercised or insufficient behaviors, so CI should handle that result
explicitly. These examples use repository fixtures; replace their paths in your
own workflow. See [behavior coverage](spec.md#behavior-coverage) for states,
metrics, and input errors.

`tract lint` applies a fixed rule set. Errors: no uppercase RFC 2119 keyword,
a vague term such as `properly` or `适当`, an `applies_to` field, a missing or
duplicate rule id. Warnings: lowercase `must`/`should`, no trigger condition,
implementation leakage such as a function name or `Redis`, more than two `MUST`
clauses, or more than 50 words. It never calls a model, so the same input always
produces the same output.

The same command also checks the `behavior_ref` links an executable contract
uses to point at the behavior rules it implements:

```yaml
- uses: xiaocang/tract/lint@v1
  with:
    contracts: 'contracts/orders.tract.yaml'
```

A contract that does not use the field is unaffected: `tract lint` keeps its
current behavior byte for byte. A contract that does use it is a reference site,
and every entry must resolve. A missing file (`behavior-ref-file`), a missing
rule id (`behavior-ref-missing`) and a behavior contract that will not parse
(`behavior-ref-unreadable`) are reported separately, and all bad entries are
reported in one run.

[`prompts/behavior-review.md`](../prompts/behavior-review.md) is the advisory
counterpart for a coding agent: loophole hunting and a five-dimension rubric.
Keep it out of CI; only the deterministic lint gates a merge.

Evidence can also be gated before any verdict is computed, so a collector cannot
ship machine-specific paths or silently drop the call site:

```sh
tract check contracts/service.tract.yaml evidence/*.jsonl --src-hygiene strict
```

The action exposes the same gate as the `src-hygiene` input, so a job only needs
`src-hygiene: strict` instead of a hand-written path check.

| Mode | `src.file` path rule | Every `emit` needs `src` |
| --- | --- | --- |
| `off` (default) | not checked | not checked |
| `portable` | any non-empty `src.file` must be a repository-relative POSIX path | not checked |
| `strict` | same as `portable` | `src.file` and `src.func` must be non-empty |

A path is rejected when it starts with `/`, matches a Windows drive prefix,
contains a backslash, carries a `.` or `..` segment, or has surrounding
whitespace. The rules are string-only on purpose: `filepath.IsAbs` answers
differently on each platform, and evidence has to be judged the same everywhere.
`src.line` is not required in either mode, because the protocol allows a
collector without debug symbols to omit it.

Hygiene is an input gate, not a verdict. A violation exits `3`, lists every
offending record with its JSONL line, and prints no verdict and writes no SVG, so
a path leak can never be mistaken for a business `FAIL` or an `INSUF`. It also
stays language-neutral: rules such as a C# `d__12.MoveNext` state-machine name or
a repository-private path prefix belong in the collector's own tests, not here.

## Tract checks itself

[`examples/self-check`](../examples/self-check) is a living contract over tract's
own `check`, `graph` and `lint` commands. The `check` and `graph` contracts use
the external `tract-self` dialect, so CI passes
`dialect-dir: examples/self-check/dialects` for them; the `lint` contract is
plain kernel and needs no dialect. The three
contracts run in the `action` job against the evidence in
`examples/self-check/evidence`, which is generated and not committed, and the `schema` job validates every
`examples/**/*.tract.yaml` against `schema/tract-0.1.schema.json`.

The evidence comes from the real call sites in `internal/cli` (an unexported
stage observer that production leaves nil), not from a log written after the
process ends. `TestSelfCheckSamples` records a fresh session and verifies every
contract against it. A plain `go test ./...` keeps that evidence in a temp
directory; the `action` job sets `TRACT_WRITE_SELF_CHECK_EVIDENCE=1` so it lands
in `examples/self-check/evidence`. To produce it locally, run:

```text
TRACT_WRITE_SELF_CHECK_EVIDENCE=1 go test ./internal/cli -run TestSelfCheckSamples -count=1
```
