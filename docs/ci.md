# CI and linting


This repository ships a composite action at its root, so a workflow can use it
by tag (the moving major tag `@v1` or an exact release such as `@v1.0.0`).

```yaml
- uses: xiaocang/tract@v1
  with:
    contract: path/to/contract.tract.yaml
    evidence: path/to/evidence.jsonl
```

The action builds the CLI from its own checkout and runs `tract check` in the
caller workspace. Relative input paths therefore resolve against the calling
repository, not the action. The step fails with the CLI's exit code: 1 for a
failed verdict, 2 for insufficient evidence, 3 for invalid input.

Behavior contracts get a deterministic lint before any evidence exists:

```yaml
- uses: xiaocang/tract/lint@v1
  with:
    contracts: 'contracts/*.behavior.yaml'
    strict: true   # also fail on warnings
```

`tract lint` applies a fixed rule set. Errors: no uppercase RFC 2119 keyword,
a vague term such as `properly` or `适当`, an `applies_to` field, a missing or
duplicate rule id. Warnings: lowercase `must`/`should`, no trigger condition,
implementation leakage such as a function name or `Redis`, more than two `MUST`
clauses, or more than 50 words. It never calls a model, so the same input always
produces the same output.

[`prompts/behavior-review.md`](../prompts/behavior-review.md) is the advisory
counterpart for a coding agent: loophole hunting and a five-dimension rubric.
Keep it out of CI; only the deterministic lint gates a merge.

