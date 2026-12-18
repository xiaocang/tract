# Tract in OMP

An opt-in, zero-dependency extension for Tract 1.3.2+. The project or agent chooses
how to build, test, record evidence and run its own static checks. The extension
only protects contracts, invokes the workload, checks evidence and summarizes
Tract diagnostics.

## Dogfood this checkout

From the repository root, with OMP, Go, Bash and Git on PATH, run

```sh
TRACT_CONTRACTS_DIR=examples/self-check/contracts \
TRACT_DIALECT_DIR=examples/self-check/dialects \
TRACT_BIN=./tract \
TRACT_RUN_CMD='bash scripts/build-tract.sh ./tract && go test -count=1 -run "^TestSelfCheckSamples$" ./internal/cli' \
omp --extension integrations/omp/tract-omp.ts
```

These are project-specific settings, outside the extension. The command builds
the current working tree and the test emits three fresh recordings directly to
the per-run `TRACT_EVIDENCE_DIR`. The CLI is invoked after the workload, so the
build can be part of that workload. The baseline has three matched pairs and
22 rule evaluations. If the self-check stops early, any fresh recordings already
written are still checked and the failing workload cannot pass.

Run `/tract-status` to check the roots. Ask OMP to call `tract_verify`. The supplied
`cmd` takes precedence over the configured default. Run the usual Go tests and
checks separately for other behavior. See [AGENTS.md](../../AGENTS.md) for
project-specific context.

## Use in another project

Copy only `tract-omp.ts` to `.omp/extensions/` or load it with `--extension`.
Install tract on PATH or set `TRACT_BIN` to an executable (relative paths are
relative to the project root). Contract and dialect roots default to
`contracts/` and `dialects/`, with a fallback under `.tract/`. Set
`TRACT_CONTRACTS_DIR` and `TRACT_DIALECT_DIR` to override them. Keep the roots
separate and free of symlinks. Name behavior-only documents `*.behavior.yaml`;
all other YAML files in the contract root are checked as executable contracts.

The tool accepts an optional workload command:

```json
{"cmd": "./scripts/test-and-record"}
```

If omitted, the tool uses `TRACT_RUN_CMD`. When neither is supplied, the tool
asks the agent to choose a workload. It never infers the language or test runner.

The workload runs from the project root and must produce real
[recordings](../../examples/emitters) in the new directory named by
`TRACT_EVIDENCE_DIR`. Single-process collectors can use `TRACT_EVIDENCE`
(`TRACT_EVIDENCE_OUT` and `TRACT_EVIDENCE_PATH` remain aliases).
Concurrent processes must use separate JSONL files to avoid overwriting evidence.
A workload can include project-specific build, lint and test commands.
The extension checks every executable contract in the locked roots. It does not
guess affected contracts or silently ignore unexercised scopes.

## Optional behavior coverage

Build the helper from the same checkout as the Tract CLI, and use the two
binaries from that revision together:

```sh
go build -o /tmp/tract-coverage-inputs ./integrations/omp/coverage-inputs
export TRACT_COVERAGE_INPUTS_BIN=/tmp/tract-coverage-inputs
```

Pass an explicit non-empty behavior file list to `tract_verify`:

```json
{"cmd": "./scripts/test-and-record", "behaviors": ["specs/order.behavior.yaml"]}
```

The helper uses Tract's own coverage parser to discover every `behavior_ref`,
including references outside the project and references excluded from the
coverage denominator. If discovery, validation, or snapshotting fails, the
workload and coverage do not start. The extension snapshots the explicit files,
the referenced files and the symbolic links traversed to reach them. It checks
for persistent changes before and after the workload and coverage. Previously
locked behavior inputs remain protected until `/tract-edit` is opened and
closed after review. Closing edit mode retires deleted input paths and reports
them; broken links and unreadable inputs keep editing open. Coverage discovers
and locks the current references again before the workload. A checkpoint cannot
detect a change that is made and then
restored between checks. The helper and CLI must be built from the same revision;
the extension cannot authenticate external binaries.

## Work on a contract

- Existing files are protected by an in-memory SHA-256 snapshot. New drafts remain
  editable until their first verification attempt, which lists and locks them.
- `/tract-edit` opens editing. Review the changes and run it again to lock them.
  Verification is blocked while editing. `/tract-status` shows drift.
- `/tract-redteam <contract-path> [intent]` writes a review prompt in a private
  temporary directory. Optionally set `TRACT_REDTEAM_CMD` to an external reviewer
  that reads the prompt on stdin in a separate directory. Supply any CLI-specific
  arguments yourself. Review findings with valid and invalid controls before
  accepting changes. The extension never applies proposed patches.

## Read the result

| Outcome | Next step |
| --- | --- |
| PASS (0) | Check workload, matched contracts and scenarios exercised. |
| FAIL (1) | Inspect the diagnostic, rule and matching scope. |
| INSUF (2) | Inspect absent scopes, missing closures and recorder health. |
| Error (3) | Fix input, configuration or invocation. |

The extension consumes native batch JSON, groups up to five recurring
diagnostics by stable fingerprint and shows up to ten scope-local events.
Excerpts provide context for diagnosis. A failed check preserves its JSONL
files at the private temporary `evidence_dir` so a human or agent can inspect
them or run `tract graph` on demand. These and review files may contain sensitive
data. Remove them after use. Successful runs remove their temporary evidence.

The tool has exec privileges, including for arbitrary supplied commands.
The write hook covers recognized file tools, and the snapshot catches persistent
drift within a loaded session. It cannot authenticate the workload or recorder,
prevent all shell writes or persist protection across extension reloads.
Project-owned checks and independent CI remain important.

## Test the extension

From the repository root, with Node 24 and Git,

```sh
bash scripts/build-tract.sh ./tract
go build -o /tmp/tract-coverage-inputs ./integrations/omp/coverage-inputs
TRACT_BIN="$PWD/tract" TEST_COVERAGE_HELPER=/tmp/tract-coverage-inputs \
  node --test integrations/omp/tract-omp.test.mjs
```

Tests use the real CLI with a small OMP API stub. For the pilot, record the
first diagnostic, the next action it suggested, attempts to green and any missed
or distracting feedback on two or three nontrivial tasks.
