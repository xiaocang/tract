# tract

tract is a language-independent tool that checks recorded behavior against
YAML contracts, helping coding agents catch broken business rules and identify
where they need more evidence.

```text
Existing tests ──▶ evidence.jsonl ──▶ tract check ──▶ PASS  (0)
                                                  ├──▶ FAIL  (1) ──▶ fix the behavior
                                                  └──▶ INSUF (2) ──▶ gather more evidence
```

`INSUF` means the evidence cannot establish a verdict. A test may need another
case, or the recording may need a missing event or close record.

## What tract is not

| Misconception | What tract does |
| --- | --- |
| A replacement for unit tests | Tests provide inputs, mocks, and execution. tract checks the recorded behavior against rules that should remain true across changes. |
| A check tied to class or function names | Contracts describe events and their relationships. Internal refactoring can leave a contract unchanged when the recorded behavior stays compatible. |
| A specific instrumentation tool | tract reads `tract-evidence/0.1` records. An SDK, an OpenTelemetry adapter, or a log converter can produce them; tract does not collect evidence itself. |

> **Early proof of concept:** tract implements part of `tract/0.1` and
> `tract-evidence/0.1`. The complete protocol has not yet been validated, and
> the formats and behavior may change.

## Quick start

Install Go 1.23 or later and install the CLI:

```sh
go install github.com/xiaocang/tract/cmd/tract@latest
```

Run `tract -version` to print the version embedded in a release binary.
Locally built binaries, including those installed with `go install`, report `dev`.

To run the included examples, clone the repository and build a local binary:

```sh
git clone https://github.com/xiaocang/tract.git
cd tract
go build -o tract ./cmd/tract
```

Run these three examples without changing any application code. The contract
checks one tract behavior: a run reporting `PASS` must exit with code 0.
Each sample provides different evidence:

![Illustrative view of the Hello World evidence and verdicts](examples/hello/graph-preview.svg)

This illustration shows the sample recordings. Each row is a separate recording;
missing blocks are annotations rather than recorded events.

Generate an SVG from one or more evidence files:

```sh
./tract graph examples/hello/pass.jsonl examples/hello/fail.jsonl examples/hello/insuf.jsonl -o graph.svg
./tract check examples/hello/hello.tract.yaml examples/hello/fail.jsonl --svg report.svg
```

Each file has its own icicle graph. Read from a scope root down its recorded
parent chains. Each scope contributes one unit of width, divided equally among
siblings before frames with the same name and kind are merged. Blank space
below a frame shows the share of paths that ended there. Dashed amber outlines
identify frames that include an incomplete scope.
In check graphs, hue shows the most severe visible scope verdict. The shade
gets stronger as the fraction of scopes with that verdict grows. A deep red
frame with white text marks an observed forbidden event. Unrated branches
use stable blue-gray shades derived from the event name.

Open an SVG in a browser for interactive event and stack views. Search with
`/`, reset with `Esc`, and select a frame to zoom into it. See
[dialects and sugar](docs/spec.md#33-dialects-and-sugar) for contract helpers.

```text
$ ./tract check examples/hello/hello.tract.yaml examples/hello/pass.jsonl
PASS pass_exits_zero: 1 matching subtree(s) satisfied the branch
missing_closure: 0
$ echo $?
0

$ ./tract check examples/hello/hello.tract.yaml examples/hello/fail.jsonl
FAIL pass_exits_zero: scope hello_run: required event "exit.zero" never appeared
missing_closure: 0
$ echo $?
1

$ ./tract check examples/hello/hello.tract.yaml examples/hello/insuf.jsonl
INSUF pass_exits_zero: scope hello_run: required event "exit.zero" never appeared; scope hello_run emitted 2 events but has no close record
scope hello_run has 2 events but no close record
hint: check that the evidence producer emits a close record when each scope finishes
missing_closure: 1
$ echo $?
2
```

The samples are static demonstration data. The Go tests also execute the CLI
and check recorded verdicts and exit codes.

## Diagnose and measure behavior

Use `tract check --dry-run --explain examples/order.tract.yaml` to inspect
static dependencies before collecting evidence. Add `--explain` to a check
with evidence to see which dependencies were observed. Observed means read
during evaluation, not necessarily responsible for the verdict. JSON check
reports include structured `diagnostics`; values are hidden unless
`--show-values` is supplied.

For several contracts and recordings, repeat `--contract` and `--evidence`:

```sh
tract check --contract examples/order.tract.yaml \
  --evidence examples/order-all.jsonl --format json
tract coverage --behavior examples/order.behavior.yaml \
  --contract examples/order.tract.yaml --evidence examples/order-all.jsonl
```

Batch checks route evidence by root scope and reject duplicate scope identities
across shards. Coverage binds behavior rules to entire executable contracts and
reports binding, execution, and verification separately. The coverage example
exits `2`: one behavior is verified and three are unbound. See
[batch checks and coverage](docs/spec.md#behavior-coverage).

## Check a real rule

This contract checks tract's own behavior: when a run reports `PASS`, it must
also record an exit code of zero. The three example recordings above show a
satisfied rule, a violation, and a run whose evidence cannot prove the result.

```yaml
# yaml-language-server: $schema=../../schema/tract-0.1.schema.json
spec: tract/0.1
scope: tract.run
rules:
  - id: pass_exits_zero
    when: "verdict.status == 'PASS'"
    requires: [exit.zero]
```

The schema enables completion and structural diagnostics in compatible YAML
editors. Adjust the path to match your contract's location. tract checks expression
syntax and semantics when it reads the contract.

## Use it in CI

A workflow step runs the composite action with a contract and a recorded
evidence file:

```yaml
- uses: xiaocang/tract@vX.Y.Z
  with:
    contract: path/to/contract.tract.yaml
    evidence: path/to/evidence.jsonl
```

Replace `vX.Y.Z` with the exact release you pin. **Pin an exact release tag to
use the prebuilt binary**: the moving `@v1` tag, branch refs, and local paths
build from source instead, which needs Go on the runner and is slower. See
[CI actions and contract linting](docs/ci.md) for inputs, outputs, and the
verification rules.

## Learn more

- [Copy-ready coding agent workflow](prompts/agent-workflow.md)
- [Contract specification and verdicts](docs/spec.md)
- [Authoring patterns](docs/patterns.md): one event with several fields or one per field, and what belongs in a dialect
- [Evidence JSONL protocol](docs/evidence-protocol.md)
- [Recording evidence from a test](examples/emitters/README.md) (Go, Python, TypeScript, C#, Lua)
- [CI actions and contract linting](docs/ci.md)
- [Contributing](CONTRIBUTING.md) and [MIT license](LICENSE)

The checker groups events by exact `scope_id`; parent scopes do not see nested
scope events. The `examples/emitters` files are starting points, not a supported
SDK, and the self-check is not a complete protocol conformance suite.
