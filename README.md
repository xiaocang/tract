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

Open the SVG directly in a browser and hover over a frame to inspect its event.
Use Search or `/` to find text in event details; Clear search or `Esc` restores
the view. Search requires JavaScript, which some embedded SVG viewers disable.
Files remain separate, events are ordered only within their scope, and frame
widths do not represent time. Parent chains within a scope determine event
depth; overlapping branches use additional rows to keep frames visible. Hover
over a spawn or child event to show its recorded parent-child link. Missing or
cyclic parent links are shown as unresolved in the tooltip.
A check report includes the overall rule verdicts. Each matching scope also
shows a separately calculated scope-only verdict: the checker runs on that
scope alone, so this diagnostic can differ from the overall result across all
scopes. Without a contract, colors show closure rather than whether a scope
passed. Hide PASS hides only scopes with a scope-only PASS.
Click a rule in a check report to display available event relationships.
Currently `precedes` and `preserve` invariants with one unambiguous occurrence
of each event are drawn when the necessary data is present. Other rules do
not yet have relationship overlays. The
illustration above is a design preview, and folding is not yet available.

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

## Learn more

- [Contract specification and verdicts](docs/spec.md)
- [Evidence JSONL protocol](docs/evidence-protocol.md)
- [CI actions and contract linting](docs/ci.md)
- [Contributing](CONTRIBUTING.md) and [MIT license](LICENSE)

The checker currently groups events by exact `scope_id`; parent scopes do not
see nested scope events. No evidence-collection SDK is included yet. The
self-check demonstrates agreement between verdicts and exit codes; it is not a
complete protocol conformance suite.
