# Try Tract in OMP

This is an opt-in experiment for one OMP session. The extension is a single TypeScript file.
It uses OMP's injected schema builder and built-in modules. It adds no packages, build steps
or agent configuration to Tract.

## Start in this checkout

From the repository root, with OMP, Go, Bash and Git on PATH, run

```sh
omp --extension integrations/omp/tract-omp.ts
```

Run `/tract-status` to check the roots. Ask OMP to call `tract_verify` with **no arguments**.
The default builds the working tree CLI into a temporary directory using the existing build
script. It runs `TestSelfCheckSamples` with the Go test cache disabled and checks the
three fresh recordings against [the self-check contracts](../../examples/self-check/contracts)
and their external dialect. The Go test writes its usual ignored files in
`examples/self-check/evidence/`. Use a separate worktree for concurrent self-check sessions.

On the baseline checkout the result has three matching pairs and 22 rule evaluations.
These are the observed check, graph and lint scenarios. Run the usual Go tests for other
behavior. When a scenario fails early, only files refreshed during this run are used.
An incomplete or failed workload cannot turn green.

## Work on a contract

- Existing files in both roots are snapshotted in memory. New drafts can be edited freely
  until the first verification attempt, which locks and lists them in `newly_added_contracts`.
- Use `/tract-edit` to open editing. Review the diff and run it again to accept the current
  files and lock them. Verification is blocked while editing. `/tract-status` shows drift.
- For a second opinion, try
  `/tract-redteam examples/self-check/contracts/graph-render.tract.yaml A successful graph must be written`.
  By default this only writes a prompt in a private temporary directory.
  Setting `TRACT_REDTEAM_CMD` before starting OMP sends the intent and YAML to that command
  on stdin in a separate directory. The command inherits your environment and permissions.
  Use a trusted reviewer. Test a proposed gap with a failing example and a nearby valid
  control before accepting an edit. The reviewer does not apply patches.

## Read the result

| Outcome | Next step |
| --- | --- |
| PASS (0) | Check the workload, matched contracts and scenarios exercised. |
| FAIL (1) | Inspect the rule, diagnostic code and matching scope. Keep the requirement fixed while repairing behavior. |
| INSUF (2) | Inspect absent scopes, missing closes, unexercised cases and recorder health. |
| Error (3) | Fix input, configuration or invocation. Other process errors are reported separately. |

The tool uses batch JSON. Unmatched pairs do not generate invented failures. Repeated
diagnostics share a fingerprint across runs, with at most five groups and ten events per
excerpt. An excerpt is evidence context, not a proven cause or a replayable minimum.
Failure SVGs and review files can contain sensitive data. They remain in private temporary
directories at the reported paths. Remove them after use.

**Trust boundary.** The tool has exec privileges. A caller-supplied `cmd` can run arbitrary
shell code and can supply replayed or fabricated evidence. Do not allowlist it as a read-only
tool. The write hook covers recognized file tools. Snapshot comparisons detect persistent
drift, including shell edits, within a loaded session. Restarting OMP or reloading the
extension establishes a new baseline. The Git diff scan is a heuristic for new skip and
suppression markers. Review unrelated changes and use independent required checks for merges.

## Use in another worktree

Copy only `tract-omp.ts` to `.omp/extensions/` or use `--extension` with its absolute path.
Use Tract 1.3.2 or a compatible CLI on PATH, or set `TRACT_BIN` to an executable.
Contract and dialect roots default to `contracts/` and `dialects/` with a fallback under
`.tract/`. Set `TRACT_CONTRACTS_DIR` and `TRACT_DIALECT_DIR` for other in-tree directories.
Keep them separate and free of symlinks. Use `*.behavior.yaml` for behavior documents.
Other YAML files in the contract root are treated as executable contracts.

A tool argument `cmd` overrides `TRACT_RUN_CMD`, then auto-detection tries Go or npm.
A custom workload must use a [recorder](../../examples/emitters) to write
`$TRACT_EVIDENCE` or separate `$TRACT_EVIDENCE_DIR/*.jsonl` files per process.
`TRACT_EVIDENCE_OUT` and `TRACT_EVIDENCE_PATH` alias the single file.
The default Go workload isolates package outputs with `-exec`. Custom parallel runners
must isolate writers themselves. A narrower test command still checks the full contract
set. Missing target scopes produce INSUF. Each matching shard is evaluated independently.

## Test the extension

With Node 24 and Git, run these optional checks from the repository root.

```sh
bash scripts/build-tract.sh ./tract
TRACT_BIN="$PWD/tract" node --test integrations/omp/tract-omp.test.mjs
```

The tests use the real CLI and a small OMP API stub. To evaluate the pilot over two or
three real changes, note the first diagnostic, the next action it suggested, attempts to
green and any missed or distracting feedback. Avoid storing raw payloads in those notes.
