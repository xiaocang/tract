# Tract development

Follow CONTRIBUTING.md for the standard Go build, tests and vet checks.

For changes to observed behavior, consult prompts/agent-workflow.md. The self-check
contracts are in examples/self-check/contracts, with external dialects in
examples/self-check/dialects. The TestSelfCheckSamples test can emit fresh
JSONL to TRACT_EVIDENCE_DIR. Build the checker from the current working tree
when evaluating changes to the checker itself.

When using the optional OMP extension, see integrations/omp/README.md for the
self-check invocation. Choose a workload that records the affected behavior and
pass it to tract_verify if TRACT_RUN_CMD is unset. Keep the existing contract
fixed while repairing behavior.
