package checker

import (
	"strings"
	"testing"
)

// The contract from the tract/0.1 spec, used as the executable baseline.
const specContract = `
spec: tract/0.1
scope: job.process
description: "Example job processing with branching, value preservation, and retry"
hit_policy: first
rules:
  - id: fast_path_skip_worker
    when: "route.select.hit == true"
    forbids: [worker.execute]
    requires: [job.complete]
  - id: slow_path_call_worker
    when: "route.select.hit == false"
    requires: [worker.execute, result.store, job.complete]
invariants:
  - id: prepare_before_worker
    when: "exists(worker.execute)"
    precedes: [items.prepare, worker.execute]
  - id: items_preserved
    when: "exists(items.prepare)"
    preserve: [item_count]
    from: items.prepare
    to: items.finish
  - id: worker_error_triggers_retry
    on_error: worker.execute
    when: "err.status == 429"
    requires: [worker.retry]
  - id: max_three_worker_attempts
    count: worker.execute
    bound: "<= 3"
`

func mustParse(t *testing.T, yamlSrc string) *Contract {
	t.Helper()
	c, err := ParseContract([]byte(yamlSrc))
	if err != nil {
		t.Fatalf("parse contract: %v", err)
	}
	return c
}

func mustEvidence(t *testing.T, src string) *Evidence {
	t.Helper()
	ev, err := parseEvidence(strings.NewReader(src))
	if err != nil {
		t.Fatalf("parse evidence: %v", err)
	}
	return ev
}

const meta = `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r_1","sdk":"test/0.1","ts":1764378360000}`

// A fast-path run skips the worker.
const hitScope = `
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"job.process","kind":"scope","data":{"priority":"normal"}}
{"type":"event","id":"e_2","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":2,"name":"route.select","kind":"emit","data":{"hit":true}}
{"type":"event","id":"e_3","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":3,"name":"job.complete","kind":"emit"}
{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":true,"pending_async":0}`

// A slow-path run preserves items, retries an error, and stores the result.
const missScope = `
{"type":"event","id":"f_1","trace_id":"t_2","scope_id":"f_1","seq":1,"name":"job.process","kind":"scope"}
{"type":"event","id":"f_2","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":2,"name":"route.select","kind":"emit","data":{"hit":false}}
{"type":"event","id":"f_3","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":3,"name":"items.prepare","kind":"emit","data":{"item_count":42}}
{"type":"event","id":"f_4","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":4,"name":"worker.execute","kind":"emit","data":{"model":"worker-a"},"err":{"status":429,"msg":"rate limited"}}
{"type":"event","id":"f_5","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":5,"name":"worker.retry","kind":"emit"}
{"type":"event","id":"f_6","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":6,"name":"items.finish","kind":"emit","data":{"item_count":42}}
{"type":"event","id":"f_7","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":7,"name":"result.store","kind":"emit"}
{"type":"event","id":"f_8","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":8,"name":"job.complete","kind":"emit"}
{"type":"close","trace_id":"t_2","scope_id":"f_1","complete":true,"pending_async":0}`

func statuses(r *Report) map[string]Status {
	m := map[string]Status{}
	for _, v := range r.Rules {
		m[v.ID] = v.Status
	}
	return m
}

func TestSpecExample_AllPass(t *testing.T) {
	c := mustParse(t, specContract)
	ev := mustEvidence(t, meta+hitScope+missScope)

	rep, err := Check(c, ev)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Code != 0 {
		t.Fatalf("exit code = %d, want 0; verdicts: %+v", rep.Code, rep.Rules)
	}
	for id, st := range statuses(rep) {
		if st != Pass {
			t.Errorf("%s = %s, want PASS (%s)", id, st, reasonOf(rep, id))
		}
	}
	if rep.Scopes != 2 {
		t.Errorf("scopes = %d, want 2", rep.Scopes)
	}
	if len(rep.ClosureMissing) != 0 {
		t.Errorf("closure missing = %v, want none", rep.ClosureMissing)
	}
}

func reasonOf(r *Report, id string) string {
	for _, v := range r.Rules {
		if v.ID == id {
			return v.Reason
		}
	}
	return ""
}

func TestUnmatchedBranch_IsInsufNotPass(t *testing.T) {
	c := mustParse(t, specContract)
	ev := mustEvidence(t, meta+missScope)

	rep, err := Check(c, ev)
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["fast_path_skip_worker"]; got != Insuf {
		t.Fatalf("fast_path_skip_worker = %s, want INSUF (a branch nothing exercised must not be green)", got)
	}
	if rep.Code != 2 {
		t.Fatalf("exit code = %d, want 2", rep.Code)
	}
}

func TestForbiddenEvent_Fails(t *testing.T) {
	// The fast path was selected but the worker ran anyway.
	bad := `
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"job.process","kind":"scope"}
{"type":"event","id":"e_2","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":2,"name":"route.select","kind":"emit","data":{"hit":true}}
{"type":"event","id":"e_3","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":3,"name":"worker.execute","kind":"emit","data":{"model":"x"}}
{"type":"event","id":"e_4","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":4,"name":"job.complete","kind":"emit"}
{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":true,"pending_async":0}`
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, meta+bad))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["fast_path_skip_worker"]; got != Fail {
		t.Fatalf("fast_path_skip_worker = %s, want FAIL", got)
	}
	if rep.Code != 1 {
		t.Fatalf("exit code = %d, want 1", rep.Code)
	}
	if r := reasonOf(rep, "fast_path_skip_worker"); !strings.Contains(r, "worker.execute") {
		t.Errorf("reason should name the forbidden event: %q", r)
	}
}

func TestMissingClose_StaysInsufButIsReported(t *testing.T) {
	// No close record: absence of worker.execute cannot be proven.
	noClose := `
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"job.process","kind":"scope"}
{"type":"event","id":"e_2","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":2,"name":"route.select","kind":"emit","data":{"hit":true}}
{"type":"event","id":"e_3","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":3,"name":"job.complete","kind":"emit"}`
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, meta+noClose))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["fast_path_skip_worker"]; got != Insuf {
		t.Fatalf("fast_path_skip_worker = %s, want INSUF", got)
	}
	if len(rep.ClosureMissing) != 1 || rep.ClosureMissing[0] != "e_1" {
		t.Fatalf("ClosureMissing = %v, want [e_1]", rep.ClosureMissing)
	}
	r := reasonOf(rep, "fast_path_skip_worker")
	if !strings.Contains(r, "no close record") {
		t.Errorf("reason must point at the missing close so the agent fixes code, not tests: %q", r)
	}
}

func TestPreserve_MissingFieldIsInsuf(t *testing.T) {
	// items.finish has no item_count key at all (distinct from null).
	bad := strings.Replace(missScope, `"name":"items.finish","kind":"emit","data":{"item_count":42}`,
		`"name":"items.finish","kind":"emit","data":{}`, 1)
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, meta+bad))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["items_preserved"]; got != Insuf {
		t.Fatalf("items_preserved = %s, want INSUF (key absent, not null)", got)
	}
}

func TestPreserve_ChangedValueFails(t *testing.T) {
	bad := strings.Replace(missScope, `"name":"items.finish","kind":"emit","data":{"item_count":42}`,
		`"name":"items.finish","kind":"emit","data":{"item_count":41}`, 1)
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, meta+bad))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["items_preserved"]; got != Fail {
		t.Fatalf("items_preserved = %s, want FAIL", got)
	}
}

func TestPrecedes_WrongOrderFails(t *testing.T) {
	// items.prepare emitted after the worker ran.
	bad := `
{"type":"event","id":"f_1","trace_id":"t_2","scope_id":"f_1","seq":1,"name":"job.process","kind":"scope"}
{"type":"event","id":"f_4","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":2,"name":"worker.execute","kind":"emit","data":{}}
{"type":"event","id":"f_3","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":3,"name":"items.prepare","kind":"emit","data":{"item_count":42}}
{"type":"event","id":"f_6","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":4,"name":"items.finish","kind":"emit","data":{"item_count":42}}
{"type":"close","trace_id":"t_2","scope_id":"f_1","complete":true,"pending_async":0}`
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, meta+bad))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["prepare_before_worker"]; got != Fail {
		t.Fatalf("prepare_before_worker = %s, want FAIL", got)
	}
}

func TestPrecedes_AmbiguousOccurrenceIsInsuf(t *testing.T) {
	two := strings.Replace(missScope,
		`{"type":"event","id":"f_6","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":6,"name":"items.finish","kind":"emit","data":{"item_count":42}}`,
		`{"type":"event","id":"f_6","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":6,"name":"worker.execute","kind":"emit","data":{}}
{"type":"event","id":"f_9","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":9,"name":"items.finish","kind":"emit","data":{"item_count":42}}`, 1)
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, meta+two))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["prepare_before_worker"]; got != Insuf {
		t.Fatalf("prepare_before_worker = %s, want INSUF (two worker.execute makes ordering ambiguous)", got)
	}
}

func TestCount_OverBoundFails(t *testing.T) {
	extra := strings.Replace(missScope,
		`{"type":"event","id":"f_7"`,
		`{"type":"event","id":"f_a","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":9,"name":"worker.execute","kind":"emit","data":{}}
{"type":"event","id":"f_b","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":10,"name":"worker.execute","kind":"emit","data":{}}
{"type":"event","id":"f_c","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":11,"name":"worker.execute","kind":"emit","data":{}}
{"type":"event","id":"f_7"`, 1)
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, meta+extra))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["max_three_worker_attempts"]; got != Fail {
		t.Fatalf("max_three_worker_attempts = %s, want FAIL with 4 requests", got)
	}
}

func TestOnError_MissingRetryFails(t *testing.T) {
	// 429 happened, but no worker.retry followed.
	bad := strings.Replace(missScope,
		`{"type":"event","id":"f_5","trace_id":"t_2","scope_id":"f_1","parent_id":"f_1","seq":5,"name":"worker.retry","kind":"emit"}`,
		``, 1)
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, meta+bad))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["worker_error_triggers_retry"]; got != Fail {
		t.Fatalf("worker_error_triggers_retry = %s, want FAIL", got)
	}
}

func TestOnError_JudgedAcrossBatch(t *testing.T) {
	// The hit subtree has no worker.execute at all; the miss subtree exercises the
	// retry. A subtree where the error never happened is not a coverage gap.
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, meta+hitScope+missScope))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["worker_error_triggers_retry"]; got != Pass {
		t.Fatalf("worker_error_triggers_retry = %s, want PASS", got)
	}
}

func TestOnError_NeverTriggeredAnywhereIsInsuf(t *testing.T) {
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, meta+hitScope))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["worker_error_triggers_retry"]; got != Insuf {
		t.Fatalf("worker_error_triggers_retry = %s, want INSUF (no error ever exercised)", got)
	}
}

func TestAsyncFrom_OrphanFailsOnClosedScope(t *testing.T) {
	c := mustParse(t, `
spec: tract/0.1
scope: chunk.split
invariants:
  - id: lineage
    async_from: chunk.spawn
    target: chunk.done
`)
	// chunk.done appeared on a closed, healthy scope but its parent_id points nowhere.
	orphan := `
{"type":"event","id":"s_1","trace_id":"t_3","scope_id":"s_1","seq":1,"name":"chunk.split","kind":"scope"}
{"type":"event","id":"s_2","trace_id":"t_3","scope_id":"s_1","parent_id":"s_1","seq":2,"name":"chunk.spawn","kind":"spawn"}
{"type":"event","id":"s_3","trace_id":"t_3","scope_id":"s_1","seq":3,"name":"chunk.done","kind":"emit"}
{"type":"close","trace_id":"t_3","scope_id":"s_1","complete":true,"pending_async":0}`
	rep, err := Check(c, mustEvidence(t, meta+orphan))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["lineage"]; got != Fail || rep.Code != 1 {
		t.Fatalf("lineage = %s (code %d), want FAIL (code 1): %s", got, rep.Code, reasonOf(rep, "lineage"))
	}
}

func TestAsyncFrom_PendingAsyncIsInsuf(t *testing.T) {
	c := mustParse(t, `
spec: tract/0.1
scope: chunk.split
invariants:
  - id: lineage
    async_from: chunk.spawn
    target: chunk.done
`)
	pending := `
{"type":"event","id":"s_1","trace_id":"t_3","scope_id":"s_1","seq":1,"name":"chunk.split","kind":"scope"}
{"type":"event","id":"s_2","trace_id":"t_3","scope_id":"s_1","parent_id":"s_1","seq":2,"name":"chunk.spawn","kind":"spawn"}
{"type":"event","id":"s_3","trace_id":"t_3","scope_id":"s_1","seq":3,"name":"chunk.done","kind":"emit"}
{"type":"close","trace_id":"t_3","scope_id":"s_1","complete":true,"pending_async":1}`
	rep, err := Check(c, mustEvidence(t, meta+pending))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["lineage"]; got != Insuf {
		t.Fatalf("lineage = %s, want INSUF while an async child is still pending", got)
	}
}

func TestHitPolicyUnique_TwoMatchesFails(t *testing.T) {
	c := mustParse(t, `
spec: tract/0.1
scope: pick
hit_policy: unique
rules:
  - id: a
    when: "x.flag == true"
    requires: [done]
  - id: b
    when: "x.other == true"
    requires: [done]
`)
	both := `
{"type":"event","id":"p_1","trace_id":"t_4","scope_id":"p_1","seq":1,"name":"pick","kind":"scope"}
{"type":"event","id":"p_2","trace_id":"t_4","scope_id":"p_1","parent_id":"p_1","seq":2,"name":"x","kind":"emit","data":{"flag":true,"other":true}}
{"type":"event","id":"p_3","trace_id":"t_4","scope_id":"p_1","parent_id":"p_1","seq":3,"name":"done","kind":"emit"}
{"type":"close","trace_id":"t_4","scope_id":"p_1","complete":true,"pending_async":0}`
	rep, err := Check(c, mustEvidence(t, meta+both))
	if err != nil {
		t.Fatal(err)
	}
	if rep.Code != 1 {
		t.Fatalf("exit code = %d, want 1 for a unique-policy violation", rep.Code)
	}
}

func TestWhenMissingDataIsInsuf(t *testing.T) {
	c := mustParse(t, `
spec: tract/0.1
scope: pick
rules:
  - id: a
    when: "x.flag == true"
    requires: [done]
`)
	// x exists but carries no flag key.
	noData := `
{"type":"event","id":"p_1","trace_id":"t_4","scope_id":"p_1","seq":1,"name":"pick","kind":"scope"}
{"type":"event","id":"p_2","trace_id":"t_4","scope_id":"p_1","parent_id":"p_1","seq":2,"name":"x","kind":"emit","data":{}}
{"type":"event","id":"p_3","trace_id":"t_4","scope_id":"p_1","parent_id":"p_1","seq":3,"name":"done","kind":"emit"}
{"type":"close","trace_id":"t_4","scope_id":"p_1","complete":true,"pending_async":0}`
	rep, err := Check(c, mustEvidence(t, meta+noData))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["a"]; got != Insuf {
		t.Fatalf("a = %s, want INSUF when the when expression cannot be evaluated", got)
	}
	if r := reasonOf(rep, "a"); !strings.Contains(r, "missing data") {
		t.Errorf("reason should say the data is missing: %q", r)
	}
}

func TestScopeNeverAppeared(t *testing.T) {
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, meta))
	if err != nil {
		t.Fatal(err)
	}
	if rep.Code != 2 {
		t.Fatalf("exit code = %d, want 2", rep.Code)
	}
	for _, v := range rep.Rules {
		if v.Status != Insuf {
			t.Errorf("%s = %s, want INSUF", v.ID, v.Status)
		}
	}
}

func TestSecondMetaRejected(t *testing.T) {
	_, err := parseEvidence(strings.NewReader(meta + "\n" + meta + hitScope))
	if err == nil || !strings.Contains(err.Error(), "second meta") {
		t.Fatalf("want a second-meta error, got %v", err)
	}
}

func TestEmptyContractRejected(t *testing.T) {
	_, err := ParseContract([]byte("spec: tract/0.1\nscope: nothing\n"))
	if err == nil || !strings.Contains(err.Error(), "neither rules nor invariants") {
		t.Fatalf("want an empty-contract error, got %v", err)
	}
}

func TestTwoPrimitivesRejected(t *testing.T) {
	_, err := ParseContract([]byte(`
spec: tract/0.1
scope: x
invariants:
  - id: bad
    count: a
    bound: "<= 1"
    requires: [b]
`))
	if err == nil {
		t.Fatal("want an error for count + requires on one invariant")
	}
	if !strings.Contains(err.Error(), "only belong to on_error") && !strings.Contains(err.Error(), "exactly one primitive") {
		t.Fatalf("want a primitive-conflict error, got %v", err)
	}
}

// The fixtures under examples/ are the ones handed to the CLI side for
// cross-checking, so they are loaded by path here too: if they drift, this fails.
func TestExamplesOnDisk(t *testing.T) {
	c, err := LoadContract("../examples/self-check.tract.yaml")
	if err != nil {
		t.Fatal(err)
	}

	clean, err := LoadEvidence("../examples/self-check-all.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	rep, err := Check(c, clean)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Code != 0 {
		t.Fatalf("self-check-all.jsonl: code = %d, want 0; %+v", rep.Code, rep.Rules)
	}

	gap, err := LoadEvidence("../examples/self-check-pass-only.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	rep, err = Check(c, gap)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Code != 2 {
		t.Fatalf("self-check-pass-only.jsonl: code = %d, want 2; %+v", rep.Code, rep.Rules)
	}
	if got := statuses(rep)["fail_exit"]; got != Insuf {
		t.Fatalf("pass-only: fail_exit = %s, want INSUF", got)
	}
	if got := statuses(rep)["pass_exit"]; got != Pass {
		t.Fatalf("pass-only: pass_exit = %s, want PASS", got)
	}
}

// TaterRa's reading: a forbidden event disqualifies the branch wherever it
// appears in the scope, not only after the trigger point.
func TestForbiddenEventBeforeTriggerStillFails(t *testing.T) {
	early := `
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"job.process","kind":"scope"}
{"type":"event","id":"e_9","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":2,"name":"worker.execute","kind":"emit","data":{"model":"x"}}
{"type":"event","id":"e_2","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":3,"name":"route.select","kind":"emit","data":{"hit":true}}
{"type":"event","id":"e_3","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":4,"name":"job.complete","kind":"emit"}
{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":true,"pending_async":0}`
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, meta+early))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["fast_path_skip_worker"]; got != Fail {
		t.Fatalf("fast_path_skip_worker = %s, want FAIL (forbidden event preceded the trigger)", got)
	}
}

// requires is judged over the whole scope, so an event that appeared before the
// branch condition was hit still satisfies it.
func TestRequires_SatisfiedBeforeTrigger(t *testing.T) {
	early := `
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"job.process","kind":"scope"}
{"type":"event","id":"e_3","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":2,"name":"job.complete","kind":"emit"}
{"type":"event","id":"e_2","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":3,"name":"route.select","kind":"emit","data":{"hit":true}}
{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":true,"pending_async":0}`
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, meta+early))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["fast_path_skip_worker"]; got != Pass {
		t.Fatalf("fast_path_skip_worker = %s, want PASS (requires is scope-wide)", got)
	}
}

func TestCount_UnclosedIsInsuf(t *testing.T) {
	// Count is within bound, but the scope never closed, so the number is not final.
	open := strings.Replace(missScope, `{"type":"close","trace_id":"t_2","scope_id":"f_1","complete":true,"pending_async":0}`, ``, 1)
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, meta+open))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["max_three_worker_attempts"]; got != Insuf {
		t.Fatalf("max_three_worker_attempts = %s, want INSUF (count is not final without a close)", got)
	}
}

func TestDegradedEventDowngradesVerdictToInsuf(t *testing.T) {
	// The probe that would emit route.select never attached; the branch cannot
	// be judged, so no verdict may pass on it.
	deg := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r_1","sdk":"hook/0.1","ts":1764378360000,"degraded":["route.select"]}`
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, deg+missScope))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"fast_path_skip_worker", "slow_path_call_worker"} {
		if got := statuses(rep)[id]; got != Insuf {
			t.Errorf("%s = %s, want INSUF because it depends on a degraded event", id, got)
		}
	}
	// A primitive that does not touch route.select is unaffected.
	if got := statuses(rep)["max_three_worker_attempts"]; got != Pass {
		t.Errorf("max_three_worker_attempts = %s, want PASS", got)
	}
}

func TestDegradedKeepsObservedFail(t *testing.T) {
	// A violation that was actually observed stays a violation.
	deg := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r_1","sdk":"hook/0.1","ts":1764378360000,"degraded":["route.select"]}`
	bad := strings.Replace(missScope, `"name":"worker.retry"`, `"name":"nothing"`, 1)
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, deg+bad))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["worker_error_triggers_retry"]; got != Fail {
		t.Fatalf("worker_error_triggers_retry = %s, want FAIL to survive the degradation", got)
	}
}

// ---- evidence protocol validation ----

func TestFirstRecordMustBeMeta(t *testing.T) {
	_, err := parseEvidence(strings.NewReader(hitScope + "\n" + meta))
	if err == nil || !strings.Contains(err.Error(), "first record must be meta") {
		t.Fatalf("want a first-record error, got %v", err)
	}
}

func TestWrongSpecRejected(t *testing.T) {
	bad := strings.Replace(meta, `"spec":"tract-evidence/0.1"`, `"spec":"tract-evidence/9.9"`, 1)
	_, err := parseEvidence(strings.NewReader(bad + hitScope))
	if err == nil || !strings.Contains(err.Error(), "tract-evidence/0.1") {
		t.Fatalf("want a spec mismatch error, got %v", err)
	}
}

func TestMetaWithoutTimestampRejected(t *testing.T) {
	bad := strings.Replace(meta, `"ts":1764378360000`, `"x":1`, 1)
	_, err := parseEvidence(strings.NewReader(bad + hitScope))
	if err == nil || !strings.Contains(err.Error(), `meta missing required field "ts"`) {
		t.Fatalf("want a missing-field error, got %v", err)
	}
}

func TestEventMissingRequiredFieldRejected(t *testing.T) {
	bad := `{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"job.process"}`
	_, err := parseEvidence(strings.NewReader(meta + "\n" + bad))
	if err == nil || !strings.Contains(err.Error(), `missing required field "kind"`) {
		t.Fatalf("want a missing-field error, got %v", err)
	}
}

func TestEventUnknownKindRejected(t *testing.T) {
	bad := `{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"job.process","kind":"weird"}`
	_, err := parseEvidence(strings.NewReader(meta + "\n" + bad))
	if err == nil || !strings.Contains(err.Error(), "want scope, emit or spawn") {
		t.Fatalf("want a kind error, got %v", err)
	}
}

func TestDuplicateEventIDRejected(t *testing.T) {
	_, err := parseEvidence(strings.NewReader(meta + hitScope + `
{"type":"event","id":"e_2","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":9,"name":"job.complete","kind":"emit"}`))
	if err == nil || !strings.Contains(err.Error(), "duplicate event id") {
		t.Fatalf("want a duplicate-id error, got %v", err)
	}
}

func TestCloseWithoutCompleteRejected(t *testing.T) {
	bad := `{"type":"close","trace_id":"t_1","scope_id":"e_1","pending_async":0}`
	_, err := parseEvidence(strings.NewReader(meta + `
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"job.process","kind":"scope"}` + "\n" + bad))
	if err == nil || !strings.Contains(err.Error(), `missing required field "complete"`) {
		t.Fatalf("want a missing-field error, got %v", err)
	}
}

// ---- numeric fidelity ----

// Two integers above 2^53 that a float64 cannot tell apart. If the parser
// degrades numbers to float64, this invariant passes on changed data.
func TestPreserveLargeIntegersAreExact(t *testing.T) {
	big := strings.Replace(missScope, `"name":"items.prepare","kind":"emit","data":{"item_count":42}`,
		`"name":"items.prepare","kind":"emit","data":{"item_count":9007199254740993}`, 1)
	big = strings.Replace(big, `"name":"items.finish","kind":"emit","data":{"item_count":42}`,
		`"name":"items.finish","kind":"emit","data":{"item_count":9007199254740992}`, 1)
	rep, err := Check(mustParse(t, specContract), mustEvidence(t, meta+big))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["items_preserved"]; got != Fail {
		t.Fatalf("items_preserved = %s, want FAIL: 9007199254740993 != 9007199254740992", got)
	}
}

func TestWhenComparesLargeIntegersExactly(t *testing.T) {
	c := mustParse(t, `
spec: tract/0.1
scope: pick
rules:
  - id: a
    when: "x.big == 9007199254740993"
    requires: [done]
`)
	// x.big is one less than the literal; a float64 comparison would call it equal.
	near := `
{"type":"event","id":"p_1","trace_id":"t_4","scope_id":"p_1","seq":1,"name":"pick","kind":"scope"}
{"type":"event","id":"p_2","trace_id":"t_4","scope_id":"p_1","parent_id":"p_1","seq":2,"name":"x","kind":"emit","data":{"big":9007199254740992}}
{"type":"event","id":"p_3","trace_id":"t_4","scope_id":"p_1","parent_id":"p_1","seq":3,"name":"done","kind":"emit"}
{"type":"close","trace_id":"t_4","scope_id":"p_1","complete":true,"pending_async":0}`
	rep, err := Check(c, mustEvidence(t, meta+near))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["a"]; got != Insuf {
		t.Fatalf("a = %s, want INSUF: the when condition must not match a different integer", got)
	}
}

// ---- audit fixes (2026-11-29) ----

func TestNullInRequiredFieldRejected(t *testing.T) {
	cases := map[string]string{
		"pending_async": `{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":true,"pending_async":null}`,
		"complete":      `{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":null,"pending_async":0}`,
		"seq":           `{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":null,"name":"job.process","kind":"scope"}`,
	}
	for field, line := range cases {
		src := meta + `
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"job.process","kind":"scope"}
{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":true,"pending_async":0}` + "\n" + line
		// keep ids unique when the extra line is itself the scope event
		if field == "seq" {
			src = meta + "\n" + line
		}
		_, err := parseEvidence(strings.NewReader(src))
		if err == nil || !strings.Contains(err.Error(), "must not be null") {
			t.Errorf("%s: want a null-type error, got %v", field, err)
		}
	}
}

func TestWrongJSONTypeRejected(t *testing.T) {
	bad := `{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":"true","pending_async":0}`
	src := meta + `
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"job.process","kind":"scope"}` + "\n" + bad
	_, err := parseEvidence(strings.NewReader(src))
	if err == nil || !strings.Contains(err.Error(), "must be a JSON boolean") {
		t.Fatalf("want a type error, got %v", err)
	}
}

func TestDuplicateCloseRejected(t *testing.T) {
	src := meta + `
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"job.process","kind":"scope"}
{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":false,"pending_async":7}
{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":true,"pending_async":0}`
	_, err := parseEvidence(strings.NewReader(src))
	if err == nil || !strings.Contains(err.Error(), "second close for scope") {
		t.Fatalf("want a duplicate-close error, got %v", err)
	}
}

func TestDanglingScopeIDRejected(t *testing.T) {
	// Events exist for a scope whose root event never appeared: they cannot be
	// attributed to any contract, so this is a format error, not "scope absent".
	src := meta + `
{"type":"event","id":"e_2","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":2,"name":"worker.execute","kind":"emit"}
{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":true,"pending_async":0}`
	_, err := parseEvidence(strings.NewReader(src))
	if err == nil || !strings.Contains(err.Error(), "no scope event") {
		t.Fatalf("want a dangling-scope error, got %v", err)
	}
}

func TestHitPolicyFirstShortCircuits(t *testing.T) {
	c := mustParse(t, `
spec: tract/0.1
scope: pick
hit_policy: first
rules:
  - id: first_branch
    when: "x.flag == true"
    requires: [done]
  - id: later_branch
    when: "x.flag == true"
    requires: [never.emitted]
`)
	ev := mustEvidence(t, meta+`
{"type":"event","id":"p_1","trace_id":"t_1","scope_id":"p_1","seq":1,"name":"pick","kind":"scope"}
{"type":"event","id":"p_2","trace_id":"t_1","scope_id":"p_1","parent_id":"p_1","seq":2,"name":"x","kind":"emit","data":{"flag":true}}
{"type":"event","id":"p_3","trace_id":"t_1","scope_id":"p_1","parent_id":"p_1","seq":3,"name":"done","kind":"emit"}
{"type":"close","trace_id":"t_1","scope_id":"p_1","complete":true,"pending_async":0}`)
	rep, err := Check(c, ev)
	if err != nil {
		t.Fatal(err)
	}
	st := statuses(rep)
	if st["first_branch"] != Pass {
		t.Errorf("first_branch = %s, want PASS", st["first_branch"])
	}
	// Short-circuited, so it is not covered - but it must not FAIL: its
	// condition never applied to the run.
	if st["later_branch"] != Insuf {
		t.Errorf("later_branch = %s, want INSUF", st["later_branch"])
	}
	if rep.Code != 2 {
		t.Errorf("exit code = %d, want 2", rep.Code)
	}
}

func TestRepeatedEventAmbiguityIsInsuf(t *testing.T) {
	// route.select happens twice and disagrees; the run has no single answer
	// for "was the cache hit", so the branch cannot pass.
	ev := mustEvidence(t, meta+`
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"job.process","kind":"scope"}
{"type":"event","id":"e_2","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":2,"name":"route.select","kind":"emit","data":{"hit":true}}
{"type":"event","id":"e_9","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":3,"name":"route.select","kind":"emit","data":{"hit":false}}
{"type":"event","id":"e_3","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":4,"name":"job.complete","kind":"emit"}
{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":true,"pending_async":0}`)
	rep, err := Check(mustParse(t, specContract), ev)
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["fast_path_skip_worker"]; got != Insuf {
		t.Fatalf("fast_path_skip_worker = %s, want INSUF", got)
	}
	if r := reasonOf(rep, "fast_path_skip_worker"); !strings.Contains(r, "ambiguous") {
		t.Errorf("reason must say the evidence is ambiguous, not that nothing matched: %q", r)
	}
}

func TestRepeatedEventSameValueIsFine(t *testing.T) {
	// Two occurrences that agree are not ambiguous: the answer is the same.
	ev := mustEvidence(t, meta+`
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"job.process","kind":"scope"}
{"type":"event","id":"e_2","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":2,"name":"route.select","kind":"emit","data":{"hit":true}}
{"type":"event","id":"e_9","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":3,"name":"route.select","kind":"emit","data":{"hit":true}}
{"type":"event","id":"e_3","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":4,"name":"job.complete","kind":"emit"}
{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":true,"pending_async":0}`)
	rep, err := Check(mustParse(t, specContract), ev)
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["fast_path_skip_worker"]; got != Pass {
		t.Fatalf("fast_path_skip_worker = %s, want PASS (both occurrences agree)", got)
	}
}

// ---- Codex review findings on PR #1 (2026-11-29) ----

func TestListItemsMustBeLiterals(t *testing.T) {
	// `exists(x)` inside a list used to dereference the subtree before any
	// evaluation context existed, which crashed the process instead of
	// reporting bad input.
	for _, when := range []string{"true in [exists(x)]", "1 in [count(x)]", "true in [x.y]"} {
		_, err := ParseContract([]byte(`
spec: tract/0.1
scope: s
rules:
  - id: r
    when: ` + `"` + when + `"` + `
    requires: [a]
`))
		if err == nil {
			t.Fatalf("%s: want an invalid-input error, got nil", when)
		}
		if !strings.Contains(err.Error(), "list items must be literals") {
			t.Errorf("%s: error should say list items must be literals, got %v", when, err)
		}
	}
}

func TestInvalidWhenFailsAtContractLoad(t *testing.T) {
	// Invalid input must be exit 3 (contract error), not INSUF: a contract that
	// cannot be parsed is wrong, not under-evidenced.
	_, err := ParseContract([]byte(`
spec: tract/0.1
scope: s
rules:
  - id: r
    when: "a == = b"
    requires: [x]
`))
	if err == nil || !strings.Contains(err.Error(), "invalid when") {
		t.Fatalf("want an invalid-when contract error, got %v", err)
	}
}

func TestInvalidIDsExplainAcceptedFormat(t *testing.T) {
	for _, body := range []string{
		"rules:\n  - id: Bad\n    when: 'true'\n    requires: [x]\n",
		"invariants:\n  - id: Bad\n    requires: [x]\n",
	} {
		_, err := ParseContract([]byte("spec: tract/0.1\nscope: s\n" + body))
		if err == nil || !strings.Contains(err.Error(), "lowercase letter followed by lowercase letters, digits, or underscores") {
			t.Fatalf("expected ID format guidance, got %v", err)
		}
	}
}

func TestDuplicateIDsExplainHowToFix(t *testing.T) {
	_, err := ParseContract([]byte("spec: tract/0.1\nscope: s\nrules:\n  - id: same\n    when: 'true'\n    requires: [x]\ninvariants:\n  - id: same\n    requires: [x]\n"))
	if err == nil || !strings.Contains(err.Error(), "give each rule and invariant a unique id") {
		t.Fatalf("expected duplicate ID guidance, got %v", err)
	}
}

func TestDegradedDependencyThroughExists(t *testing.T) {
	// `lost` is reported degraded and never occurs. The rule's condition
	// depends on its absence, so its absence proves nothing: INSUF, not PASS.
	c := mustParse(t, `
spec: tract/0.1
scope: s
rules:
  - id: no_lost
    when: "!exists(lost)"
    requires: [done]
`)
	ev := mustEvidence(t, `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r_1","sdk":"test/0.1","ts":1,"degraded":["lost"]}
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"s","kind":"scope"}
{"type":"event","id":"e_2","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":2,"name":"done","kind":"emit"}
{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":true,"pending_async":0}`)
	rep, err := Check(c, ev)
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["no_lost"]; got != Insuf {
		t.Fatalf("no_lost = %s, want INSUF (depends on degraded %q)", got, "lost")
	}
	if r := reasonOf(rep, "no_lost"); !strings.Contains(r, "lost") {
		t.Errorf("reason must name the degraded event: %q", r)
	}
}

func TestDegradedDependencyThroughCount(t *testing.T) {
	c := mustParse(t, `
spec: tract/0.1
scope: s
rules:
  - id: no_retries
    when: "count(retry) == 0"
    requires: [done]
`)
	ev := mustEvidence(t, `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r_1","sdk":"test/0.1","ts":1,"degraded":["retry"]}
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"s","kind":"scope"}
{"type":"event","id":"e_2","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":2,"name":"done","kind":"emit"}
{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":true,"pending_async":0}`)
	rep, err := Check(c, ev)
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["no_retries"]; got != Insuf {
		t.Fatalf("no_retries = %s, want INSUF", got)
	}
}

func TestOnErrorUnknownFilterIsInsuf(t *testing.T) {
	// One error matches the filter and was retried; another error carries no
	// status at all. That second error might also have required a retry, so the
	// invariant cannot be declared to hold.
	c := mustParse(t, `
spec: tract/0.1
scope: s
invariants:
  - id: retry_on_429
    on_error: worker.execute
    when: "err.status == 429"
    requires: [worker.retry]
`)
	ev := mustEvidence(t, meta+`
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"s","kind":"scope"}
{"type":"event","id":"e_2","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":2,"name":"worker.execute","kind":"emit","err":{"status":429}}
{"type":"event","id":"e_3","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":3,"name":"worker.retry","kind":"emit"}
{"type":"event","id":"e_4","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":4,"name":"worker.execute","kind":"emit","err":{"message":"upstream reset"}}
{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":true,"pending_async":0}`)
	rep, err := Check(c, ev)
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["retry_on_429"]; got != Insuf {
		t.Fatalf("retry_on_429 = %s, want INSUF (one error's filter is unreadable)", got)
	}
	if r := reasonOf(rep, "retry_on_429"); !strings.Contains(r, "unknown") {
		t.Errorf("reason should say whether a retry was required is unknown: %q", r)
	}
}

func TestOnErrorObservedViolationStillFails(t *testing.T) {
	// An observed violation keeps FAIL precedence over an unreadable sibling.
	c := mustParse(t, `
spec: tract/0.1
scope: s
invariants:
  - id: retry_on_429
    on_error: worker.execute
    when: "err.status == 429"
    requires: [worker.retry]
`)
	ev := mustEvidence(t, meta+`
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"s","kind":"scope"}
{"type":"event","id":"e_4","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":2,"name":"worker.execute","kind":"emit","err":{"message":"upstream reset"}}
{"type":"event","id":"e_2","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":3,"name":"worker.execute","kind":"emit","err":{"status":429}}
{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":true,"pending_async":0}`)
	rep, err := Check(c, ev)
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["retry_on_429"]; got != Fail {
		t.Fatalf("retry_on_429 = %s, want FAIL", got)
	}
}

func TestOnErrorUncertaintyAcrossScopes(t *testing.T) {
	c := mustParse(t, `
spec: tract/0.1
scope: s
invariants:
  - id: retry_on_429
    on_error: worker.execute
    when: "err.status == 429"
    requires: [worker.retry]
`)
	scopeAUnreadable := `
{"type":"event","id":"scope_a","trace_id":"t_a","scope_id":"scope_a","seq":1,"name":"s","kind":"scope"}
{"type":"event","id":"a_2","trace_id":"t_a","scope_id":"scope_a","parent_id":"scope_a","seq":2,"name":"worker.execute","kind":"emit","err":{"message":"upstream reset"}}
{"type":"close","trace_id":"t_a","scope_id":"scope_a","complete":true,"pending_async":0}`
	scopeANoError := `
{"type":"event","id":"scope_a","trace_id":"t_a","scope_id":"scope_a","seq":1,"name":"s","kind":"scope"}
{"type":"event","id":"a_2","trace_id":"t_a","scope_id":"scope_a","parent_id":"scope_a","seq":2,"name":"worker.execute","kind":"emit"}
{"type":"close","trace_id":"t_a","scope_id":"scope_a","complete":true,"pending_async":0}`
	scopeBRetried := `
{"type":"event","id":"scope_b","trace_id":"t_b","scope_id":"scope_b","seq":1,"name":"s","kind":"scope"}
{"type":"event","id":"b_2","trace_id":"t_b","scope_id":"scope_b","parent_id":"scope_b","seq":2,"name":"worker.execute","kind":"emit","err":{"status":429}}
{"type":"event","id":"b_3","trace_id":"t_b","scope_id":"scope_b","parent_id":"scope_b","seq":3,"name":"worker.retry","kind":"emit"}
{"type":"close","trace_id":"t_b","scope_id":"scope_b","complete":true,"pending_async":0}`
	scopeBMissingRetry := `
{"type":"event","id":"scope_b","trace_id":"t_b","scope_id":"scope_b","seq":1,"name":"s","kind":"scope"}
{"type":"event","id":"b_2","trace_id":"t_b","scope_id":"scope_b","parent_id":"scope_b","seq":2,"name":"worker.execute","kind":"emit","err":{"status":429}}
{"type":"close","trace_id":"t_b","scope_id":"scope_b","complete":true,"pending_async":0}`

	t.Run("unreadable A with passing B is INSUF naming A", func(t *testing.T) {
		rep, err := Check(c, mustEvidence(t, meta+scopeAUnreadable+scopeBRetried))
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["retry_on_429"]; got != Insuf {
			t.Fatalf("retry_on_429 = %s, want INSUF (reason: %s)", got, reasonOf(rep, "retry_on_429"))
		}
		if rep.Code != 2 {
			t.Errorf("code = %d, want 2", rep.Code)
		}
		if r := reasonOf(rep, "retry_on_429"); !strings.Contains(r, "scope_a") {
			t.Errorf("reason must name scope_a, got: %q", r)
		}
	})

	t.Run("unreadable A with failing B is FAIL", func(t *testing.T) {
		rep, err := Check(c, mustEvidence(t, meta+scopeAUnreadable+scopeBMissingRetry))
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["retry_on_429"]; got != Fail {
			t.Fatalf("retry_on_429 = %s, want FAIL (reason: %s)", got, reasonOf(rep, "retry_on_429"))
		}
		if rep.Code != 1 {
			t.Errorf("code = %d, want 1", rep.Code)
		}
	})

	t.Run("no-error A with passing B is PASS", func(t *testing.T) {
		rep, err := Check(c, mustEvidence(t, meta+scopeANoError+scopeBRetried))
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["retry_on_429"]; got != Pass {
			t.Fatalf("retry_on_429 = %s, want PASS (reason: %s)", got, reasonOf(rep, "retry_on_429"))
		}
		if rep.Code != 0 {
			t.Errorf("code = %d, want 0", rep.Code)
		}
	})

	t.Run("only unreadable A preserves scope-specific reason", func(t *testing.T) {
		rep, err := Check(c, mustEvidence(t, meta+scopeAUnreadable))
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["retry_on_429"]; got != Insuf {
			t.Fatalf("retry_on_429 = %s, want INSUF", got)
		}
		if rep.Code != 2 {
			t.Errorf("code = %d, want 2", rep.Code)
		}
		r := reasonOf(rep, "retry_on_429")
		if !strings.Contains(r, "scope_a") || strings.Contains(r, "never carried an error matching") {
			t.Errorf("want scope-specific reason for scope_a, got: %q", r)
		}
	})
}

func TestClosePendingAsyncValidation(t *testing.T) {
	c := mustParse(t, `
spec: tract/0.1
scope: s
invariants:
  - id: no_bad
    forbids: [bad]
`)
	root := `{"type":"event","id":"s_1","trace_id":"t_1","scope_id":"s_1","seq":1,"name":"s","kind":"scope"}`

	for _, tc := range []struct {
		name    string
		closeJS string
		wantErr string
	}{
		{"negative", `{"type":"close","trace_id":"t_1","scope_id":"s_1","complete":true,"pending_async":-1}`, "line 3: close.pending_async must be a non-negative integer"},
		{"fractional", `{"type":"close","trace_id":"t_1","scope_id":"s_1","complete":true,"pending_async":0.5}`, "line 3:"},
		{"null", `{"type":"close","trace_id":"t_1","scope_id":"s_1","complete":true,"pending_async":null}`, "line 3:"},
		{"omitted", `{"type":"close","trace_id":"t_1","scope_id":"s_1","complete":true}`, "line 3:"},
		{"quoted", `{"type":"close","trace_id":"t_1","scope_id":"s_1","complete":true,"pending_async":"0"}`, "line 3:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseEvidence(strings.NewReader(meta + "\n" + root + "\n" + tc.closeJS))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got err %v, want substring %q", err, tc.wantErr)
			}
		})
	}

	t.Run("zero establishes closure", func(t *testing.T) {
		ev := mustEvidence(t, meta+"\n"+root+"\n"+`{"type":"close","trace_id":"t_1","scope_id":"s_1","complete":true,"pending_async":0}`)
		rep, err := Check(c, ev)
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["no_bad"]; got != Pass {
			t.Fatalf("no_bad = %s, want PASS", got)
		}
	})

	t.Run("positive preserves pending diagnostic", func(t *testing.T) {
		ev := mustEvidence(t, meta+"\n"+root+"\n"+`{"type":"close","trace_id":"t_1","scope_id":"s_1","complete":true,"pending_async":1}`)
		rep, err := Check(c, ev)
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["no_bad"]; got != Insuf {
			t.Fatalf("no_bad = %s, want INSUF", got)
		}
		if r := reasonOf(rep, "no_bad"); !strings.Contains(r, "1 async task(s) still pending") {
			t.Errorf("want pending diagnostic, got: %q", r)
		}
	})

	t.Run("hand-built negative close rejected by Check", func(t *testing.T) {
		ev := &Evidence{
			Subtrees: []*Subtree{{
				ScopeID: "hand_scope",
				TraceID: "t_1",
				Root:    &Event{ID: "hand_scope", ScopeID: "hand_scope", Name: "s", Kind: "scope"},
				Close:   &Close{ScopeID: "hand_scope", Complete: true, PendingAsync: -1},
			}},
		}
		rep, err := Check(c, ev)
		if err == nil || !strings.Contains(err.Error(), "hand_scope") || !strings.Contains(err.Error(), "non-negative") {
			t.Fatalf("want error naming hand_scope and non-negative, got rep=%+v err=%v", rep, err)
		}
		if rep != nil {
			t.Fatalf("expected nil report on input error, got %+v", rep)
		}
	})
}

func TestCountLowerBoundOnUnclosedScopeIsInsuf(t *testing.T) {
	// Nothing has been emitted yet and the scope never closed: more events may
	// still arrive, so ">= 1 was violated" is not yet a fact.
	c := mustParse(t, `
spec: tract/0.1
scope: s
invariants:
  - id: at_least_one
    count: done
    bound: ">= 1"
`)
	ev := mustEvidence(t, meta+`
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"s","kind":"scope"}`)
	rep, err := Check(c, ev)
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["at_least_one"]; got != Insuf {
		t.Fatalf("at_least_one = %s, want INSUF on an unclosed scope", got)
	}
	if rep.Code != 2 {
		t.Errorf("exit code = %d, want 2", rep.Code)
	}
}

func TestCountUpperBoundOnUnclosedScopeStillFails(t *testing.T) {
	// Too many events cannot be undone by later evidence, so this stays FAIL
	// even though the scope never closed.
	c := mustParse(t, `
spec: tract/0.1
scope: s
invariants:
  - id: at_most_one
    count: done
    bound: "<= 1"
`)
	ev := mustEvidence(t, meta+`
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"s","kind":"scope"}
{"type":"event","id":"e_2","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":2,"name":"done","kind":"emit"}
{"type":"event","id":"e_3","trace_id":"t_1","scope_id":"e_1","parent_id":"e_1","seq":3,"name":"done","kind":"emit"}`)
	rep, err := Check(c, ev)
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["at_most_one"]; got != Fail {
		t.Fatalf("at_most_one = %s, want FAIL", got)
	}
}

func TestCountLowerBoundOnClosedScopeFails(t *testing.T) {
	c := mustParse(t, `
spec: tract/0.1
scope: s
invariants:
  - id: at_least_one
    count: done
    bound: ">= 1"
`)
	ev := mustEvidence(t, meta+`
{"type":"event","id":"e_1","trace_id":"t_1","scope_id":"e_1","seq":1,"name":"s","kind":"scope"}
{"type":"close","trace_id":"t_1","scope_id":"e_1","complete":true,"pending_async":0}`)
	rep, err := Check(c, ev)
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep)["at_least_one"]; got != Fail {
		t.Fatalf("at_least_one = %s, want FAIL once the scope is closed", got)
	}
}

// A verdict names every scope that broke it. The JSON report and a coding
// agent both need the scope that failed, not merely the first scope the
// contract selected.
func TestVerdictsNameEachViolatingScope(t *testing.T) {
	c := mustParse(t, `spec: tract/0.1
scope: work
rules:
  - id: rule_needs_done
    when: "exists(work.start)"
    requires: [work.done]
invariants:
  - id: inv_needs_done
    requires: [work.done]
`)
	scope := func(trace, id string, done bool) string {
		out := `{"type":"event","id":"` + id + `","trace_id":"` + trace + `","scope_id":"` + id + `","seq":1,"name":"work","kind":"scope"}` + "\n" +
			`{"type":"event","id":"` + id + `_start","trace_id":"` + trace + `","scope_id":"` + id + `","parent_id":"` + id + `","seq":2,"name":"work.start","kind":"emit"}` + "\n"
		if done {
			out += `{"type":"event","id":"` + id + `_done","trace_id":"` + trace + `","scope_id":"` + id + `","parent_id":"` + id + `","seq":3,"name":"work.done","kind":"emit"}` + "\n"
		}
		return out + `{"type":"close","trace_id":"` + trace + `","scope_id":"` + id + `","complete":true,"pending_async":0}` + "\n"
	}
	ev := mustEvidence(t, meta+"\n"+scope("t_a", "a_1", true)+scope("t_b", "b_1", false)+scope("t_c", "c_1", false))

	report, err := Check(c, ev)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	for _, verdict := range report.Rules {
		if verdict.Status != Fail {
			t.Fatalf("%s: status %s, want FAIL", verdict.ID, verdict.Status)
		}
		// a_1 passed, so naming it would send a reader to a healthy scope.
		if verdict.ScopeID != "b_1" {
			t.Errorf("%s: scope_id %q, want the first failing scope b_1", verdict.ID, verdict.ScopeID)
		}
		if len(verdict.Violations) != 2 {
			t.Fatalf("%s: %d violations, want 2: %+v", verdict.ID, len(verdict.Violations), verdict.Violations)
		}
		for i, want := range []string{"b_1", "c_1"} {
			if verdict.Violations[i].ScopeID != want {
				t.Errorf("%s: violation %d scope_id %q, want %q", verdict.ID, i, verdict.Violations[i].ScopeID, want)
			}
			if verdict.Violations[i].TraceID != "t_"+want[:1] {
				t.Errorf("%s: violation %d trace_id %q, want the trace of %q", verdict.ID, i, verdict.Violations[i].TraceID, want)
			}
		}
		if !strings.Contains(verdict.Reason, "scope b_1") || !strings.Contains(verdict.Reason, "scope c_1") {
			t.Errorf("%s: reason %q should name both failing scopes", verdict.ID, verdict.Reason)
		}
	}
}

// Under hit_policy: unique every conflicting scope is a violation, and a rule
// keeps the requirement violations it collected besides the conflict.
func TestHitPolicyUniqueListsEveryConflictingScope(t *testing.T) {
	c := mustParse(t, `
spec: tract/0.1
scope: pick
hit_policy: unique
rules:
  - id: a
    when: "x.flag == true"
    requires: [done]
  - id: b
    when: "x.other == true"
    requires: [done]
`)
	// Both scopes match both rules and also miss the required event.
	conflict := func(trace, id string) string {
		return `{"type":"event","id":"` + id + `","trace_id":"` + trace + `","scope_id":"` + id + `","seq":1,"name":"pick","kind":"scope"}` + "\n" +
			`{"type":"event","id":"` + id + `_x","trace_id":"` + trace + `","scope_id":"` + id + `","parent_id":"` + id + `","seq":2,"name":"x","kind":"emit","data":{"flag":true,"other":true}}` + "\n" +
			`{"type":"close","trace_id":"` + trace + `","scope_id":"` + id + `","complete":true,"pending_async":0}` + "\n"
	}
	ev := mustEvidence(t, meta+"\n"+conflict("t_1", "p_1")+conflict("t_2", "p_2"))

	rep, err := Check(c, ev)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Code != 1 {
		t.Fatalf("exit code = %d, want 1", rep.Code)
	}
	for _, verdict := range rep.Rules {
		// The conflict and the missing required event both belong to each scope.
		if len(verdict.Violations) != 4 {
			t.Fatalf("%s: %d violations, want 4: %+v", verdict.ID, len(verdict.Violations), verdict.Violations)
		}
		for i, want := range []string{"p_1", "p_2", "p_1", "p_2"} {
			if verdict.Violations[i].ScopeID != want {
				t.Errorf("%s: violation %d names %q, want %q", verdict.ID, i, verdict.Violations[i].ScopeID, want)
			}
		}
		if !strings.Contains(verdict.Reason, "scope p_1 matched 2 rules") || !strings.Contains(verdict.Reason, "scope p_2 matched 2 rules") {
			t.Errorf("%s: reason %q should name every conflicting scope", verdict.ID, verdict.Reason)
		}
		if !strings.Contains(verdict.Reason, `required event "done" never appeared`) {
			t.Errorf("%s: reason %q should keep the requirement violation", verdict.ID, verdict.Reason)
		}
	}
}
