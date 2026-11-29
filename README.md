# tract

tract checks whether recorded program behavior satisfies a contract. Give it a
YAML contract and a JSON Lines evidence file, and it reports whether each rule
passed, failed, or could not be decided from the available evidence.

It is useful when a test needs to check behavior across several events: for
example, whether a required event occurred, a forbidden event was absent, or
two recorded values agreed. An agent or CI job can use the exit code to decide
what to do next.

tract reads evidence; it does not collect or instrument it. Any SDK, test
driver, or adapter can produce records in the supported format.

> **Early proof of concept:** tract implements part of `tract/0.1` and
> `tract-evidence/0.1`. The complete protocol has not yet been validated, and
> the formats and behavior may change.

## Quick start

Install Go 1.23 or later, clone the repository, and build the CLI:

```sh
git clone https://github.com/xiaocang/tract.git
cd tract
go build -o tract ./cmd/tract
./tract check examples/self-check.tract.yaml examples/self-check-all.jsonl
```

The example checks that recorded tract verdicts agree with their exit codes.
It contains three runs and produces:

```text
PASS pass_exit: 1 matching subtree(s) satisfied the branch
PASS fail_exit: 1 matching subtree(s) satisfied the branch
PASS insufficient_exit: 1 matching subtree(s) satisfied the branch
missing_closure: 0
```

The example is static demonstration data. The Go tests also execute the CLI
and check recorded verdicts and exit codes.

## Check your own evidence

```sh
./tract check path/to/contract.tract.yaml path/to/evidence.jsonl
```

Start with [the example contract](examples/self-check.tract.yaml) and
[evidence](examples/self-check-all.jsonl). A contract selects a scope by
event name, then specifies rules and invariants for the events in that scope.
The evidence begins with a `meta` record and contains `event` and `close`
records. Each event belongs to a `trace_id` and a `scope_id`; a complete close
with no pending asynchronous work lets tract establish that an event is absent.

The checker supports conditional rules and invariants for required and
forbidden events, ordering, value preservation, counts, error handling, and
asynchronous parent links. Evidence can mark event instrumentation as degraded;
tract reports insufficient evidence when a conclusion depends on it.

Each verdict is `PASS`, `FAIL`, or `INSUF` (insufficient evidence). The CLI
prints a reason and reports scopes with missing close records. Its exit codes
are:

| Code | Meaning |
| --- | --- |
| 0 | All verdicts pass |
| 1 | At least one verdict fails |
| 2 | No verdict fails, but at least one lacks sufficient evidence |
| 3 | Invalid input or a command error |

Use the built binary to observe these exit codes; `go run` does not preserve a
program's nonzero exit code.

## Current limitations

- Events are grouped by their exact `scope_id`. A parent scope cannot see
  events in a nested scope.
- The self-check verifies agreement between verdicts and exit codes; it is not
  a complete protocol conformance suite.
- No evidence-collection SDK is included yet.

## Development

```sh
go build ./...
go test ./...
go vet ./...
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for how to propose changes.

## License

tract is available under the [MIT License](LICENSE).
Third-party dependencies are distributed under their own licenses.
