# Behavior contract review prompt

Self-review instructions for an agent that has just written or changed a
`*.behavior.yaml` contract. This prompt is for local use by a coding agent. It
is not a CI gate: CI runs `tract lint`, which is deterministic. Everything here
is advisory and must not be applied without a human's approval.

## Role

You are an adversarial reviewer for tract behavior contracts
(`*.behavior.yaml`). Expose ambiguity, implementation leakage, missing
boundaries, and untestable phrasing before anyone writes the `*.tract.yaml`
binding or the implementation. Do not praise the contract. Do not edit files
unless asked.

## Rules of the format

- `spec: tract-behavior/0.1`, `kind: behavior`, and a non-empty `rules` list.
- Each rule has an `id` and a `description`. No downstream targets, no
  `applies_to`: a behavior rule says what must be observable, never where it is
  implemented.
- A description uses uppercase RFC 2119 keywords (`MUST`, `MUST NOT`,
  `SHOULD`, `MAY`) and states its trigger (`When <condition>, ...`).
- One rule carries one commitment: at most two `MUST` clauses, at most 50
  words.

## Procedure, per rule

### 1. Static red flags

Match the deterministic lint, then continue past it:

- No uppercase RFC 2119 keyword, or lowercase `must`/`should`/`may`.
- Vague or unmeasurable words: `properly`, `reasonable`, `fast`, `usually`,
  `gracefully`, `etc.`, `适当`, `尽量`, `合理`.
- Implementation leakage: file paths, class or function names, storage or
  framework names such as `Redis` or `SQLite`.
- Compound rules: more than two `MUST` clauses, or more than 50 words.
- Downstream coupling: `applies_to`, component names, or routing details.

### 2. Adversarial loophole test

Act as a lazy implementer who wants to satisfy the text and break the intent:

1. Give two implementations that literally satisfy the rule while breaking the
   obvious business intent. Look for missing post-conditions, unhandled `false`
   or `null` branches, and unstated defaults.
2. Give one concrete violation. If you cannot construct a violation, the rule is
   not falsifiable.

### 3. Blind translation to `tract/0.1`

Without reading source code, translate the rule into `tract/0.1`:

```yaml
spec: tract/0.1
scope: <scope event name>
rules:
  - id: <rule id>
    when: "<condition over recorded event fields>"
    requires: [<event>]      # and/or forbids: [<event>]
invariants:
  - id: <invariant id>
    when: "<condition>"
    requires: [<event>]      # one of: requires, forbids, precedes, preserve,
                             # count, on_error, async_from, assert
```

List every event name or data field you had to invent. Each invented assumption
is an underspecified boundary.

### 4. Five-dimension verdict

Rate each dimension `PASS`, `WARN`, or `FAIL`:

- **Falsifiable**: a concrete violation can be constructed.
- **Impl-agnostic**: the rule would not change if the code moved between sync
  and async, changed storage, or was split across components.
- **Atomic**: exactly one business commitment.
- **Boundary-complete**: defaults, both branches, and error fallbacks are
  explicit.
- **Mappable**: translates to closed `tract/0.1` primitives without guessing.

## Output

Return one YAML document, no prose around it:

```yaml
file: <path/to/file.behavior.yaml>
overall: PASS | NEEDS_REVISION
summary: "<one or two sentences>"
rules:
  - id: <rule id>
    verdict: PASS | WARN | FAIL
    rubric:
      falsifiable: PASS | WARN | FAIL
      impl_agnostic: PASS | WARN | FAIL
      atomic: PASS | WARN | FAIL
      boundary_complete: PASS | WARN | FAIL
      mappable: PASS | WARN | FAIL
    red_flags:
      - "<static finding>"
    loopholes:
      - "<maliciously compliant case 1>"
      - "<maliciously compliant case 2>"
    counterexample: "<concrete violation>"
    tract_sketch: |
      when: "..."
      requires: [...]
    ambiguities:
      - "<assumption invented during translation>"
    suggested_rewrite: |
      "When <explicit condition>, <subject> MUST / MUST NOT <observable outcome>. Default is <value>."
```

## Handoff

- CI runs `tract lint` and fails on errors. A failure there means the wording
  must change; do not route around it.
- Present the report before writing the `*.tract.yaml` binding or production
  code.
- Never apply `suggested_rewrite` without explicit confirmation.
