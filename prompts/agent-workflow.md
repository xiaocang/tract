## Check behavior with tract

Use this workflow when a change affects behavior covered by a tract contract.

1. Find the relevant `*.tract.yaml` and the project's test command that records evidence. Run the relevant tests and use the fresh JSONL they produce. If the test run fails, fix it and rerun it before relying on the evidence.
2. Run `tract check` with the project's contract and evidence paths. Pass `--dialect-dir` if the project uses a custom dialect, and `--format json` when you need the failing rule ID and the scope that broke it without parsing the text. The following command captures the exit code even if the shell uses `set -e`.

   ```sh
   code=0
   tract check path/to/contract.tract.yaml path/to/evidence.jsonl || code=$?
   printf 'tract exit code: %s\n' "$code"
   ```

3. Follow the row for the captured exit code.

   | Code | What to do |
   | --- | --- |
   | `0` (`PASS`) | Deliver the change once the relevant tests and required project checks also pass. Report the tests and the contract checked. |
   | `1` (`FAIL`) | Use each failed rule or invariant ID and the diagnostic to inspect the affected execution. Fix the application behavior that violates the requirement, then rerun the tests and check. Keep the requirement intact unless the task explicitly changes it. |
   | `2` (`INSUF`) | Check `missing_closure` first. Fix the recorder for any listed scopes, then rerun with fresh evidence. If the count is zero, use the `INSUF` reasons to choose between instrumentation and test coverage. |
   | `3` (error) | Read stderr. Fix the contract or dialect configuration if invalid, or fix the evidence input, file path, or command invocation identified by the diagnostic. Rerun the check. |

   For `INSUF` with `missing_closure: 0`, inspect `complete`, `pending_async`,
   and `meta.degraded` in the evidence. Fix instrumentation if the test executed
   the path but the recorder missed or ambiguously recorded required facts. Add
   or extend a focused test if the required scenario did not run. Rerun the test
   and check the fresh evidence.

For JSON output, inspect each verdict's structured `diagnostics` for its reason
code and available scope, trace, event, field path, or expression. Use
`tract check --dry-run --explain path/to/contract.tract.yaml` to inspect
dependencies without evidence; add `--explain` to a check with evidence to see
reads observed during evaluation. An observed read is not proof of causation.
Values remain hidden by default; use `--show-values` only when appropriate for
the evidence and report destination.

For several contracts or evidence shards, use repeated `--contract` and
`--evidence` flags with `tract check`. Do not duplicate a `(run_id, scope_id)`
across evidence files; the batch rejects it. To inspect behavior coverage, use
`tract coverage --behavior ... --contract ... --evidence ...`: a binding covers
the whole executable contract, not a specific check. Coverage exit `2` includes
unbound and unexercised behavior as well as insufficient evidence. Consult
[coverage states and metrics](../docs/spec.md#behavior-coverage) before
deciding whether to add a binding, test, or instrumentation.

Use the exit code for automation and read the report for diagnosis. Keep the
recording tied to actual test execution. If a blocker prevents rerunning the
loop, report the last exit code and the blocker.
