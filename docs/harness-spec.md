# Tract Mode: General Coding Agent Harness Integration Specification

**Version: v0.1**

Tract Mode is a two-state gated workflow that is independent of any particular coding agent framework. It separates contract editing from implementation work so the normal implementation path stays low friction while contract tampering, rework unlocks, and verification failures remain explicit and traceable.

This specification defines Harness behavior without changing the responsibilities of the Tract CLI. The Harness owns mode state, file write permissions, manifest sealing, human approval, test orchestration, and evidence directories. The Tract CLI owns deterministic static checks, evidence verdicts, and structured diagnostics.

## 1. Responsibility boundaries

| Capability | Owner | Constraint |
| --- | --- | --- |
| Mode state machine, write interception, Manifest Seal | Harness | The Seal and session ledger live outside the repository in an append-only state file |
| Project tests and evidence recording | Harness | Each verification uses an isolated temporary evidence directory |
| Static checks, `check` verdicts, diagnostics | Tract CLI | No built-in test orchestration; no awareness of agent session state |
| Final merge verification | Independent CI | A local Harness cannot replace CI on a clean worktree |

The Harness should not add `tract run` to the Tract CLI and should not write agent session state into the Tract protocol or repository.

## 2. State model

The Harness maintains the following minimum state and should record seal and rework counts:

```json
{
  "mode": "TRACT_ON | TRACT_OFF",
  "seal": {
    "manifest_sha256": "...",
    "file_hashes": {"contracts/x.tract.yaml": "..."},
    "sealed_at": "..."
  },
  "verify_count": 0,
  "seal_count": 0,
  "rework_count": 0,
  "protected_change_count": 0
}
```

If a new process cannot restore a valid Seal from the `session_ledger`, it must enter `TRACT_ON` (the same permissions as INIT), and formal verification must return the Harness-owned `FAIL_CLOSE` state until an explicit seal is created. A restart must never silently grant access. A corrupt ledger, broken hash chain, or invalid Seal must also remain fail closed.

### 2.1 `TRACT_ON` contract mode

This mode is used to write or revise contracts, behavior specifications, and dialects.

- Writes to protected assets are allowed.
- Writes to business code, tests, CI, and build scripts are blocked.
- `tract lint`, `tract check --dry-run`, and optional adversarial review are allowed.
- Formal workload verification must not be delivered from this mode.

### 2.2 `TRACT_OFF` implementation mode

This mode is used to implement business code, instrumentation, and tests.

- Writes outside the protected asset set are allowed.
- Protected assets cannot be written, deleted, moved, or renamed.
- The complete verification loop is allowed.
- Any contract change requires a rework request and human approval first.

Automatic unlock during a draft period is disabled by default. If a product needs a more permissive draft mode, it must be an explicit configuration and may only be used before any formal verification. After any `FAIL` or `INSUF` result, subsequent unlocks require human approval.

## 3. Protected asset set

The Harness must consistently protect every declarative file that can affect a verdict:

1. `*.tract.yaml` files in the contract directory and its subdirectories.
2. `*.behavior.yaml` files in the contract directory and its subdirectories.
3. Every `*.yaml` file in the configured `dialect_dir` and its subdirectories.
4. Every file that an executable contract's `behavior_ref` entries resolve to, including plain `*.yaml` files in the contract directory and contracts-relative paths outside it. Resolution must use the same YAML decoding (inline lists, quoted scalars, merge keys) and contract-relative path rules as Tract's `behavior_ref` handling.

When no dialect directory is configured, the protected dialect set is empty. `contracts_dir` and `dialect_dir` must be inside the repository root. The directories themselves, their ancestor paths, and matching files must not escape through symlinks. Ordinary contract directories must also reject symlinked files and directories.

Seal, restore, compare and the write guard must use this same resolved set. A resolved target outside the repository root, or a target that cannot be resolved, must fail preflight rather than narrow the protected set. A sealed target stays protected by its sealed path after it is deleted, so deletion is reported as protected-surface drift and re-creating the path is still refused. Preflight refuses a `behavior_ref` target that is missing or not a regular file.

Paths are normalized to POSIX paths relative to the repository root. The scan must not include unrelated JSON, Markdown, or other source files in the Seal.

## 4. Manifest Seal

### 4.1 Deterministic algorithm

Sealing and verification must use exactly the same scan algorithm:

1. Enumerate all matching files in the protected asset set.
2. Convert each path to a repository-relative POSIX path.
3. Sort paths by ascending UTF-8 byte order.
4. Compute a lowercase hexadecimal SHA-256 over each file's original bytes.
5. Generate one line per file:

   ```text
   <posix_rel_path>\0<file_sha256>\n
   ```

6. Compute a SHA-256 over the complete manifest text. This is `manifest_sha256`.

The result covers content changes, deletions, moves, new contracts, and dialect tampering. The Harness should retain file-level digests so failures can report `added`, `removed`, and `changed` files.

### 4.2 Storage and loss

The Seal and session counters must never be written into the repository. The OMP adapter stores them in an external append-only JSONL `session_ledger`, preferably at `$XDG_STATE_HOME/tract-harness/<repo-hash>/<session-hash>.jsonl` (or the user's state directory when `XDG_STATE_HOME` is unset). Each record contains an increasing `seq` and `prev_entry_sha256`, the hash of the previous raw JSON line, and records `seal`, `rework`, and `verify` events. A `seal` event stores file-level digests and `manifest_sha256`, so a session restart can replay the ledger from the beginning and restore the mode, latest Seal, and counters.

The adapter must validate JSON, sequence numbers, the hash chain, and Seal contents before reading or appending. An empty file, corrupt JSON, broken chain, invalid Seal, or inconsistent Manifest must fail closed; the adapter must not silently create a new state over the old ledger. During session restoration it must immediately recompute the current workspace Manifest. If it differs from the restored latest Seal, `session_start`, all write tools, and formal verification must enter fail closed. Before `IMPLEMENTATION → CONTRACT_EDIT`, the adapter must recompute the current workspace Manifest and require it to match the latest Seal; drift must reject approval and remain fail closed. File tool guards must also protect the ledger path from ordinary writes.

## 5. State transitions

```text
INIT / TRACT_ON
  └─ tract-start-implementation / tract-seal: lint + check --dry-run pass
       └─ compute and lock the Manifest Seal
            └─ TRACT_OFF
                 ├─ verify: seal check → workload → second seal check → check
                 └─ rework request → human approval → TRACT_ON
```

### 5.1 Forward sealing

`tract-start-implementation` (with the equivalent `tract-seal` command) must run these steps in order:

1. Run `tract lint` on all behavior specifications, including the resolved `behavior_ref` target files.
2. Run `tract check --dry-run` on every executable contract with the configured `dialect_dir`.
3. If any preflight step fails, remain in `TRACT_ON` and do not compute a Seal.
4. After preflight passes, compute and store the Seal and enter `TRACT_OFF`.
5. If a previous Seal exists, show the human the file-level `added`/`removed`/`changed` diff from the previous seal.

### 5.2 Reverse rework

In `TRACT_OFF`, an agent may submit a rework request but may not switch itself back to `TRACT_ON`. The request must contain:

1. The trigger: a rule ID, failure diagnostic, or requirement change.
2. The attribution: why the problem belongs to the contract or dialect definition rather than an implementation violation.
3. The proposed scope: the files and core clauses to change.

After human approval, the Harness may return to `TRACT_ON`. The next seal must show the contract diff relative to the previous seal.

The adapter must document how it identifies human approval. If the underlying Agent API cannot distinguish a user UI command from an agent-issued command with the same name, the adapter must not claim a cryptographic human-only guarantee. The OMP extension exposes `/tract-approve-contract-change` as the operator command and `tract_request_contract_change` to the agent. Verification remains callable by the agent, and the agent may submit a rework request, but the actual unlock must use the adapter's declared high-friction approval path. The old `/tract-off`, `/tract-on`, and `/tract-edit` commands are not registered, so compatibility names cannot be mistaken for the current interface.

## 6. Write-operation guard

Before `write`, `edit`, `patch`, `delete`, `move`, `rename`, or equivalent file tools run, the Harness should inspect every target path:

- `TRACT_ON` allows writes only to protected assets. The session ledger path is never writable in either mode, including through a symlink or path alias.
- `TRACT_OFF` allows writes only outside the protected assets.
- Out-of-scope writes are blocked immediately with the current mode, target file, and permitted operation.

This guard is a soft interception. Because an agent usually retains shell access, Manifest verification is the formal hard boundary.

## 7. Verification loop

Formal verification in `TRACT_OFF` must follow this order:

1. **Preflight seal check.** If the Seal is missing, lost, or inconsistent with the Manifest, return `FAIL_CLOSE` immediately with the `added`, `removed`, and `changed` files. Do not run the workload or Tract.
2. **Isolated recording.** Create an independent temporary evidence directory and expose it to the workload through environment variables.
3. **Workload execution.** Use the command supplied by the Harness, then `TRACT_RUN_CMD`, and only then an explicit adapter default.
4. **Post-workload seal check.** Recompute the Manifest after the workload and before parsing evidence or calling `tract check`. This check also runs when the workload times out, is cancelled or fails to spawn. If the shell changed a contract or dialect, return `FAIL_CLOSE`, retain the evidence directory, and do not issue a verdict. `FAIL_CLOSE` takes priority over workload, JSONL, or Tract errors from the same run.
5. **Evidence checks.** Ensure JSONL exists, is non-empty, and contains valid lines. Evidence corruption is a Harness/Tract error and the directory must be retained.
6. **Tract verdict.** Run `tract check`. Add `--src-hygiene` or `tract coverage` only when explicitly configured by the project adapter; v0.1 must not guess these options or require coverage by default.
7. **Cleanup.** Remove the temporary directory only when the workload exits 0 and the Tract verdict is PASS. Retain the directory for every other failure.

### 7.1 Exit-code routing

| Result | Harness meaning | Agent next step |
| --- | --- | --- |
| `FAIL_CLOSE` | The Seal is missing or assets were tampered with | Stop and ask a human to inspect the diff and restore or re-seal |
| Non-zero workload | The build, test, or recording process failed | Keep `TRACT_OFF`, inspect logs and evidence, and fix the implementation |
| Tract `0` | PASS | Verification completed; review architecture and coverage before delivery |
| Tract `1` | Rule violation | Keep `TRACT_OFF` and fix the implementation using the diagnostics |
| Tract `2` | Insufficient evidence or coverage gap | Add the missing instrumentation or test |
| Tract `3` | Configuration or evidence hygiene error | Fix the recorder, command, or configuration |

`FAIL_CLOSE` is a Harness-owned state and must not be disguised as Tract exit 3. If the workload exits non-zero and Tract also returns a failure, the Harness should prioritize the workload failure while retaining both summaries. If the post-workload seal check fails, always prioritize `FAIL_CLOSE`.

## 8. Minimum adapter primitives

Every Harness needs only these five capability classes:

1. Session mode and Seal state.
2. Protected path matching and deterministic Manifest computation.
3. Write-operation guards.
4. `tract-start-implementation` / `tract-seal` sealing and human-approved `tract-approve-contract-change` transitions.
5. A protected verification entry point with seal checks, isolated workload execution, Tract verdicts, evidence retention, and structured results.

Red-team prompts, graphical interfaces, notifications, and agent-specific command names belong to the adapter experience layer and are outside the Tract protocol.

## 9. Security boundary

Tract Mode is not a sandbox. An agent with shell access can still forge tests or JSONL and can edit state outside the Harness. The session ledger is intended to prevent ordinary drift, restart loss, and silent state washout; it does not constrain malicious or Harness-bypassing `bash` edits. Independent CI must re-run lint, dry-run, workload, and checks on a clean worktree. Red-team review is advisory: it cannot replace `tract check` and must not rewrite contracts automatically.

The purpose of this specification is to prevent routine implementation work from quietly weakening contracts and to make rework reasons, tampered files, and evidence paths visible. It does not solve architecture quality or guarantee that tests cover every unknown input.
