# Tract in OMP

This extension is a small OMP Harness adapter for Tract Mode. It keeps the Tract CLI deterministic and puts session state, write guards, manifest sealing, workload execution and evidence retention in the Harness.

## Start in contract mode

From the repository root:

```sh
TRACT_BIN=./tract omp --extension integrations/omp/tract-omp.ts
```

The extension starts every new process in `TRACT_ON`. The initial state has no active seal. This is equivalent to INIT and allows only writes to the protected contract surface.

Protected files are:

- `contracts/**.tract.yaml`
- `contracts/**.behavior.yaml`
- every `*.yaml` below the configured dialect directory
- every file an executable contract's `behavior_ref` resolves to, including plain `*.yaml` files under `contracts/` and contracts-relative paths outside it (via `tract refs`)

The contract and dialect roots must be real directories inside the repository. Symlinked roots and files are rejected. Set `TRACT_CONTRACTS_DIR` and `TRACT_DIALECT_DIR` when the project uses different roots. Without a dialect directory, the dialect surface is empty.

`behavior_ref` targets are resolved by `tract refs`, which uses Tract's own YAML decoding and contract-relative path resolution. Seal, restore, drift comparison and the write guard use that same set. A target outside the repository or a missing `tract refs` result fails preflight; a sealed target that is deleted afterwards is reported as protected-surface drift.

## Seal the contract and enter implementation mode

Run `/tract-start-implementation` after the contract is ready. `/tract-seal` is the equivalent concise command.

The command runs `tract lint --strict` for behavior documents and executable contracts. Tract owns YAML parsing and `behavior_ref` resolution, including inline lists, quoted values and YAML merges. It then runs `tract check --dry-run` for every `*.tract.yaml`. A failed preflight leaves the session in `TRACT_ON` and no seal is created. A successful preflight computes a deterministic SHA-256 Manifest Seal and records it in an external append-only session ledger before entering `TRACT_OFF`.

On session restart, the ledger is replayed and the current protected manifest is checked immediately. If the workspace drifted since the restored seal, the session enters fail-closed state and blocks writes and verification until the state is explicitly repaired or re-sealed.

The manifest covers sorted repository-relative POSIX paths and their per-file SHA-256 values. It detects edits, deletion, movement and addition of protected files. If a previous seal exists, the command prints the added, removed and changed files since that seal.

In `TRACT_OFF`, business code, tests and build files remain writable. Protected assets are blocked by the file tool hook. The external session ledger is never writable in either mode. Run `/tract-status` to inspect the mode, seal and current drift.

## Verify implementation changes

The Agent may call the `tract_verify` tool repeatedly in implementation mode. The workload source has the following precedence:

1. the tool's `cmd` parameter
2. `TRACT_RUN_CMD`
3. no automatic project-language guess

The workload receives `TRACT_EVIDENCE_DIR`, `TRACT_EVIDENCE`, `TRACT_EVIDENCE_OUT` and `TRACT_EVIDENCE_PATH`. It must write fresh JSONL evidence under that directory. Verification rechecks the Manifest Seal before the workload and after it finishes, including when the workload times out, is cancelled or fails to spawn. Any missing seal or protected-surface drift returns the Harness-owned `FAIL_CLOSE` result and does not run Tract. The failed evidence directory is retained.

Other failure results retain the directory too, including workload errors, invalid/empty JSONL, Tract `FAIL`, `INSUF` and configuration errors. Only workload exit code 0 together with Tract exit code 0 removes the temporary evidence directory.

| Result | Meaning | Next action |
| --- | --- | --- |
| `FAIL_CLOSE` | Seal missing or protected files changed | Stop and ask a human to inspect the diff |
| Workload non-zero | Build/test/recording command failed | Fix implementation or recorder in `TRACT_OFF` |
| Tract `0` | Contract passed | Review the architecture and coverage, then deliver |
| Tract `1` | Contract violation | Follow the structured diagnostics |
| Tract `2` | Insufficient evidence | Add the missing test or recording |
| Tract `3` | Input/config/evidence error | Fix the recorder or invocation |

The extension does not infer a default test runner. It also does not provide a `tract run` command.
Set `TRACT_SRC_HYGIENE=portable` or `strict` when the project wants that explicit Tract evidence hygiene check. It is off by default.

## Contract rework

An Agent cannot silently unlock a sealed contract. It can call `tract_request_contract_change` with these three fields:

- `trigger_basis`
- `attribution`
- `proposed_scope`

The tool records a pending request and never changes mode. `tract_request_on` remains a compatibility alias for the agent tool. Before approval, the adapter recomputes the current protected manifest and requires it to match the active seal; drift rejects the approval fail closed. After reviewing the request, run `/tract-approve-contract-change` in the OMP host UI. The old `/tract-on` and `/tract-edit` commands are not registered. The next `/tract-start-implementation` prints the contract diff relative to the previous seal.

The Harness records `seal_count`, `rework_count` and `protected_change_count` in status and seal notifications. This makes repeated contract changes visible during an automated Agent loop. The Agent can keep testing and repairing implementation code in `TRACT_OFF`; a contract change always requires the structured request and the operator-facing approval step.

OMP's command API does not expose a trusted caller-origin field. Therefore `/tract-approve-contract-change` is a host-operation convention, not a cryptographic proof that a human typed the command. A host that cannot provide reliable human approval should disable automatic unlock and require its own approval layer.

## Red-team review

`/tract-redteam <contract-path> [intent]` is available only in `TRACT_ON`. It writes a prompt to a private temporary directory. Set `TRACT_REDTEAM_CMD` to run an external reviewer. Red-team output is advisory and never edits contracts or replaces deterministic Tract checks.

## Security boundary

This extension is a development guard, not a sandbox. An Agent with shell access can still forge a workload or JSONL, or edit state outside the Harness. The external session ledger protects normal drift, restart loss and silent state washout, but malicious `bash` edits remain outside the Harness guarantee and require independent CI. Independent CI should rerun lint, dry-run, workload and checks on a clean worktree.

## Test the extension

Build the local CLI and run the OMP tests from the repository root:

```sh
bash scripts/build-tract.sh ./tract
TRACT_BIN="$PWD/tract" node --test integrations/omp/tract-omp.test.mjs
```
