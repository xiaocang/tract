# Contract authoring patterns

## Test-backed contracts

For a new test-backed contract, record one scope per fixture call. Declare the
expected scenario IDs from the fixture table in the contract before running the
tests. Record exactly one discriminator in each scope so a missing call or a
repeated case cannot hide behind the successful cases.

At the behavior boundary, record the actual inputs and outputs as they were
received. Keep a missing key absent, write an explicit null as JSON `null`,
and preserve distinctions such as `42` versus `"42"`. An application-returned
boolean is an observation. A match flag computed by the recorder loses the
two values Tract needs to judge the comparison.

The [settings fixture example](../examples/patterns/test-backed/settings_test.go)
supplies expected responses from its fixture table and observes the responses
returned by the application separately. Its
[contract](../examples/patterns/test-backed/settings.tract.yaml) selects both
scenario IDs, compares the two response objects, then checks the accepted and
rejected branches:

```yaml
scenario_coverage:
  expected: [accept_limit, reject_string]
  discriminator: {from: fixture.identity, path: id}
  comparisons:
    - expected: {from: fixture.expected, path: response}
      observed: {from: settings.observed, path: response}
```

From the repository root:

```sh
go build -o tract ./cmd/tract
evidence_dir=$(mktemp -d)
TRACT_EVIDENCE="$evidence_dir/settings.jsonl" go test -count=1 ./examples/patterns/test-backed
./tract check examples/patterns/test-backed/settings.tract.yaml "$evidence_dir/settings.jsonl" \
  --require-scenario-coverage --src-hygiene strict
```

The complete run exits 0. Dropping a scope or its discriminator, repeating a
scenario, or changing a response makes the check exit nonzero. Use
[`require-scenario-coverage: 'true'`](ci.md) in CI so removing the whole
declaration also fails. The recorder is responsible for reading the application
boundary and obtaining expectations from an independent fixture source.

## One event with several fields, or one event per field

The rule `preserve` compares the named top-level keys of two events' data, so it works on one event
per side. Writing each field as its own event and comparing them with `facts` and `assert` also
works, and the two are not equivalent when a check fails.

`examples/patterns/preserve-vs-split/settings.tract.yaml` is the whole check:

```yaml
invariants:
  - id: save_preserves_settings
    preserve: [enabled, threshold]
    from: settings.before
    to: settings.after
```

```
$ tract check settings.tract.yaml settings.jsonl
FAIL save_preserves_settings: scope s: field "threshold" changed between "settings.before" and "settings.after" (5 -> 9)
exit=1

$ tract check settings.tract.yaml settings-missing.jsonl
INSUF save_preserves_settings: scope s: "settings.after" did not occur, preservation is unprovable
exit=2
```

`split.tract.yaml` records the same save as four events, one per field per phase, and compares them:

```yaml
facts:
  threshold_before: {from: settings.threshold.before, path: value}
  threshold_after: {from: settings.threshold.after, path: value}
invariants:
  - id: threshold_preserved
    assert: "threshold_before == threshold_after"
```

```
$ tract check split.tract.yaml split.jsonl
PASS enabled_preserved
FAIL threshold_preserved: scope s: assert "threshold_before == threshold_after" evaluated to false
exit=1

$ tract check split.tract.yaml split-missing.jsonl
PASS enabled_preserved
INSUF threshold_preserved: scope s: assert "threshold_before == threshold_after" could not be evaluated (missing or non-boolean data)
exit=2
```

The difference to notice is in the message, not the verdict. `preserve` says which field changed and
both observed values, because it compares field by field. `assert` says which expression was false;
the reader still has to open the evidence to learn the values. The split form also costs one fact and
one invariant per field, and a field that stops being recorded turns into `INSUF` per invariant
rather than one message.

Use `preserve` when the fields belong to one observation of one object and must not change between
two points. Split the events when the fields are produced by different code paths, or when a field
carries its own timestamp, because then a single event would claim the fields were read together
when they were not.

## Measured samples across a run

A UI check seldom observes one value. It opens a window, streams frames, and asks whether a
measurement stayed inside a bound the whole time. One event per sample keeps the raw measurement in
the evidence, and `min`, `max` and `sum` judge every occurrence of one event name.

`examples/patterns/sampled-measurements/jitter.tract.yaml` bounds the change in height between
frames in both directions:

```yaml
invariants:
  - id: height_jitter_within_2px
    assert: "abs(max(window.frame, height_delta)) <= 2 && abs(min(window.frame, height_delta)) <= 2"
```

```
$ tract check jitter.tract.yaml frames-ok.jsonl
PASS height_jitter_within_2px
exit=0

$ tract check jitter.tract.yaml frames-shrank.jsonl
FAIL height_jitter_within_2px: scope window.session: assert "abs(max(window.frame, height_delta)) <= 2 && abs(min(window.frame, height_delta)) <= 2" evaluated to false
exit=1

$ tract check jitter.tract.yaml frames-no-samples.jsonl
INSUF height_jitter_within_2px: scope window.session: assert "abs(max(window.frame, height_delta)) <= 2 && abs(min(window.frame, height_delta)) <= 2" could not be evaluated (missing or non-boolean data)
exit=2
```

Both extremes are needed. A height that collapses is a negative change, and bounding only the
maximum reads that run as healthy:

```
$ tract check max-only.tract.yaml frames-shrank.jsonl
PASS height_growth_within_2px
exit=0
```

The same frames fail under the two-sided rule. This is the commonest mistake in a sampled check,
because it fails in the silent direction: the bound looks stricter than it is.

An empty sample set is `unknown`, not zero. `min` and `max` have no identity element, so a run that
recorded no samples cannot satisfy or violate the bound, and the verdict is `INSUF`. That is also
why the contract needs no `count >= 1` guard: a frame that never arrived, or one whose field is
absent, already makes the assertion unprovable. `sum` differs on purpose — the empty set sums to
zero — so a total of nothing is judgeable while an extreme of nothing is not.

Do not pre-aggregate in the test. A driver that computes the minimum and maximum itself and emits
one summary event moves the decision into the producer: the evidence then shows a number whose
provenance nobody can check, the contract no longer says what was measured, and a mistake in the
aggregation is indistinguishable from a healthy run. Record one event per sample and let the
contract read the extremes.

## What belongs in a dialect

A dialect carries a domain constant: event names, timing and anchor conventions, or a combination of
primitives that spells out a convention once. `dialects/service.yaml` fixes the worker request and
response names in `rpc_lineage` for that reason. Built-in sugar may fix a domain constant or a
combination, and may not rename one kernel primitive.

A zero-parameter macro that hardcodes the event names of a single contract is the shape to avoid. It
reads like a rule about the caller's domain but checks another contract's events.

```yaml
# local/local.yaml
sugar_primitives:
  save_is_quiet:
    desugar_to: forbids
    params: {}
    template:
      forbids: [settings.after.error]
```

A second contract in another scope can use it and get a verdict about the wrong events:

```
$ tract check order-macro.tract.yaml error.jsonl --dialect-dir local
FAIL order_is_quiet: scope s: forbidden event "settings.after.error" present
exit=1
```

The rule id says `order`, the event it names is `settings.after.error`. Nothing in the output shows
which contract the macro came from, and in the passing case there is no output at all.

Write the primitive in the contract when only that contract uses it, where the event names are
visible next to the rule id:

```yaml
invariants:
  - id: save_is_quiet
    when: "exists(settings.after)"
    forbids: [settings.after.error]
```

Abstract into a dialect once a second contract needs the same names, and only then: the names become
one decision instead of two, which is the point of the file. Sugar is expanded under `invariants:`
only, so a rule stays in `rules:` with kernel primitives.
