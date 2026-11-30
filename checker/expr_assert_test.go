package checker

import (
	"fmt"
	"strings"
	"testing"
)

func TestAnyOccurrenceAndNullSemantics(t *testing.T) {
	t.Run("differing rows and unreadable row beside decisive witness", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: work
invariants:
  - id: has_bad
    assert: "any(item, it.data.status == 503)"
`)
		// First row is missing status (unreadable), second row has status 503 (decisive witness).
		ev := mustEvidence(t, meta+`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"i1","trace_id":"t","scope_id":"s","seq":2,"name":"item","kind":"emit","data":{"other":1}}
{"type":"event","id":"i2","trace_id":"t","scope_id":"s","seq":3,"name":"item","kind":"emit","data":{"status":503}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)
		rep, err := Check(c, ev)
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["has_bad"]; got != Pass {
			t.Fatalf("has_bad = %s, want PASS: %s", got, reasonOf(rep, "has_bad"))
		}
	})

	t.Run("empty collection open closed degraded", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: work
invariants:
  - id: none_bad
    assert: "!any(item, it.data.status == 503)"
`)
		for _, tc := range []struct {
			name     string
			degraded bool
			closed   bool
			want     Status
		}{
			{"closed healthy", false, true, Pass},
			{"open", false, false, Insuf},
			{"closed degraded", true, true, Insuf},
		} {
			t.Run(tc.name, func(t *testing.T) {
				hdr := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0`
				if tc.degraded {
					hdr += `,"degraded":["item"]`
				}
				hdr += "}\n"
				body := `{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}` + "\n"
				if tc.closed {
					body += `{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`
				}
				rep, err := Check(c, mustEvidence(t, hdr+body))
				if err != nil {
					t.Fatal(err)
				}
				if got := statuses(rep)["none_bad"]; got != tc.want {
					t.Fatalf("none_bad = %s, want %s: %s", got, tc.want, reasonOf(rep, "none_bad"))
				}
			})
		}
	})

	t.Run("it.data and it.err whole-object null vs empty object vs child path", func(t *testing.T) {
		for _, field := range []string{"data", "err"} {
			cWhole := mustParse(t, fmt.Sprintf(`spec: tract/0.1
scope: work
invariants:
  - id: check
    assert: "any(x, it.%s == null)"
`, field))
			cChild := mustParse(t, fmt.Sprintf(`spec: tract/0.1
scope: work
invariants:
  - id: check
    assert: "any(x, it.%s.foo == null)"
`, field))

			omitted := meta + `
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"x1","trace_id":"t","scope_id":"s","seq":2,"name":"x","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`
			explicitNull := meta + fmt.Sprintf(`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"x1","trace_id":"t","scope_id":"s","seq":2,"name":"x","kind":"emit",%q:null}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`, field)
			emptyObj := meta + fmt.Sprintf(`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"x1","trace_id":"t","scope_id":"s","seq":2,"name":"x","kind":"emit",%q:{}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`, field)

			for _, tc := range []struct {
				name string
				c    *Contract
				ev   string
				want Status
			}{
				{field + " omitted whole==null", cWhole, omitted, Pass},
				{field + " explicit null whole==null", cWhole, explicitNull, Pass},
				{field + " empty object whole==null", cWhole, emptyObj, Fail},
				{field + " null child==null is INSUF", cChild, explicitNull, Insuf},
				{field + " absent child key==null is INSUF", cChild, emptyObj, Insuf},
			} {
				t.Run(tc.name, func(t *testing.T) {
					rep, err := Check(tc.c, mustEvidence(t, tc.ev))
					if err != nil {
						t.Fatal(err)
					}
					if got := statuses(rep)["check"]; got != tc.want {
						t.Fatalf("check = %s, want %s: %s", got, tc.want, reasonOf(rep, "check"))
					}
				})
			}
		}
	})
}

func TestFollowedByDegradedWitnesses(t *testing.T) {
	pos := mustParse(t, `spec: tract/0.1
scope: work
invariants:
  - id: check
    assert: "any(x, followed_by(y, 2))"
`)
	neg := mustParse(t, `spec: tract/0.1
scope: work
invariants:
  - id: check
    assert: "!any(x, followed_by(y, 2))"
`)
	healthyMeta := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}`
	degradedMeta := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0,"degraded":["y"]}`
	root := `{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":0,"name":"work","kind":"scope"}`
	evX := `{"type":"event","id":"x1","trace_id":"t","scope_id":"s","seq":1,"name":"x","kind":"emit"}`
	evY1 := `{"type":"event","id":"y1","trace_id":"t","scope_id":"s","seq":2,"name":"y","kind":"emit"}`
	evY2 := `{"type":"event","id":"y2","trace_id":"t","scope_id":"s","seq":3,"name":"y","kind":"emit"}`
	evYSameSeq := `{"type":"event","id":"y2","trace_id":"t","scope_id":"s","seq":1,"name":"y","kind":"emit"}`
	closeRec := `{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`

	t.Run("one y with degraded y is INSUF naming y", func(t *testing.T) {
		ev := mustEvidence(t, strings.Join([]string{degradedMeta, root, evX, evY1, closeRec}, "\n"))
		rep, err := Check(pos, ev)
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["check"]; got != Insuf || rep.Code != 2 {
			t.Fatalf("got %s (code %d), want INSUF (code 2): %s", got, rep.Code, reasonOf(rep, "check"))
		}
		r := reasonOf(rep, "check")
		if !strings.Contains(r, "scope s") || !strings.Contains(r, "any(x, followed_by(y, 2))") || !strings.Contains(r, "y") {
			t.Errorf("reason must name scope s, assertion expression, and degraded event y, got %q", r)
		}
	})

	t.Run("one y with healthy closed scope is FAIL", func(t *testing.T) {
		ev := mustEvidence(t, strings.Join([]string{healthyMeta, root, evX, evY1, closeRec}, "\n"))
		rep, err := Check(pos, ev)
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["check"]; got != Fail || rep.Code != 1 {
			t.Fatalf("got %s (code %d), want FAIL (code 1): %s", got, rep.Code, reasonOf(rep, "check"))
		}
	})

	t.Run("one y without close is INSUF", func(t *testing.T) {
		ev := mustEvidence(t, strings.Join([]string{healthyMeta, root, evX, evY1}, "\n"))
		rep, err := Check(pos, ev)
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["check"]; got != Insuf || rep.Code != 2 {
			t.Fatalf("got %s (code %d), want INSUF (code 2): %s", got, rep.Code, reasonOf(rep, "check"))
		}
	})

	t.Run("negated two witnesses with degraded y is FAIL", func(t *testing.T) {
		ev := mustEvidence(t, strings.Join([]string{degradedMeta, root, evX, evY1, evY2, closeRec}, "\n"))
		rep, err := Check(neg, ev)
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["check"]; got != Fail || rep.Code != 1 {
			t.Fatalf("got %s (code %d), want FAIL (code 1): %s", got, rep.Code, reasonOf(rep, "check"))
		}
	})

	t.Run("negated two witnesses without close is FAIL", func(t *testing.T) {
		ev := mustEvidence(t, strings.Join([]string{healthyMeta, root, evX, evY1, evY2}, "\n"))
		rep, err := Check(neg, ev)
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["check"]; got != Fail || rep.Code != 1 {
			t.Fatalf("got %s (code %d), want FAIL (code 1): %s", got, rep.Code, reasonOf(rep, "check"))
		}
	})

	t.Run("negated two witnesses before x in JSONL order is still FAIL", func(t *testing.T) {
		ev := mustEvidence(t, strings.Join([]string{healthyMeta, root, evY2, evY1, evX, closeRec}, "\n"))
		rep, err := Check(neg, ev)
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["check"]; got != Fail || rep.Code != 1 {
			t.Fatalf("got %s (code %d), want FAIL (code 1): %s", got, rep.Code, reasonOf(rep, "check"))
		}
	})

	t.Run("simultaneous seq does not count as followed_by", func(t *testing.T) {
		ev := mustEvidence(t, strings.Join([]string{healthyMeta, root, evX, evY1, evYSameSeq, closeRec}, "\n"))
		rep, err := Check(pos, ev)
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["check"]; got != Fail || rep.Code != 1 {
			t.Fatalf("got %s (code %d), want FAIL (code 1): %s", got, rep.Code, reasonOf(rep, "check"))
		}
	})
}

func TestArithmeticSumContainsAndGrammarErrors(t *testing.T) {
	closedEv := mustEvidence(t, meta+`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)

	for _, expr := range []string{
		"4-2 == 2",
		"9-3-2 == 4",
		"0.1+0.2 == 0.3",
		"1--2 == 3",
		"-2 in [-2, 1]",
		"9007199254740993-9007199254740992 == 1",
		"sum(line, amount) == 0",
	} {
		t.Run("pass "+expr, func(t *testing.T) {
			c := mustParse(t, fmt.Sprintf("spec: tract/0.1\nscope: work\ninvariants:\n  - id: check\n    assert: %q\n", expr))
			rep, err := Check(c, closedEv)
			if err != nil {
				t.Fatal(err)
			}
			if got := statuses(rep)["check"]; got != Pass {
				t.Fatalf("%s = %s, want PASS: %s", expr, got, reasonOf(rep, "check"))
			}
		})
	}

	t.Run("sum retains fractional precision", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: work
invariants:
  - id: total
    assert: "sum(line, amount) == 0.3"
`)
		ev := mustEvidence(t, meta+`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"l1","trace_id":"t","scope_id":"s","seq":2,"name":"line","kind":"emit","data":{"amount":0.1}}
{"type":"event","id":"l2","trace_id":"t","scope_id":"s","seq":3,"name":"line","kind":"emit","data":{"amount":0.2}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)
		rep, err := Check(c, ev)
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["total"]; got != Pass {
			t.Fatalf("total = %s, want PASS: %s", got, reasonOf(rep, "total"))
		}
	})

	t.Run("sum missing nonnumeric degraded and contains bad type yield INSUF", func(t *testing.T) {
		cSum := mustParse(t, `spec: tract/0.1
scope: work
invariants:
  - id: total
    assert: "sum(line, amount) == 1"
`)
		missingEv := mustEvidence(t, meta+`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"l1","trace_id":"t","scope_id":"s","seq":2,"name":"line","kind":"emit","data":{}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)
		nonNumEv := mustEvidence(t, meta+`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"l1","trace_id":"t","scope_id":"s","seq":2,"name":"line","kind":"emit","data":{"amount":"1"}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)
		degradedEv := mustEvidence(t, `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0,"degraded":["line"]}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)

		for name, ev := range map[string]*Evidence{"missing": missingEv, "nonnumeric": nonNumEv, "degraded": degradedEv} {
			rep, err := Check(cSum, ev)
			if err != nil {
				t.Fatal(err)
			}
			if got := statuses(rep)["total"]; got != Insuf {
				t.Errorf("%s: got %s, want INSUF", name, got)
			}
		}

		cContains := mustParse(t, `spec: tract/0.1
scope: work
invariants:
  - id: sub
    assert: "contains(123, '1')"
`)
		rep, err := Check(cContains, closedEv)
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["sub"]; got != Insuf {
			t.Fatalf("contains non-string = %s, want INSUF", got)
		}
	})

	for _, bad := range []string{
		"exists()",
		"field(a)",
		"sum(a)",
		"any(a)",
		"followed_by(y, 0)",
		"followed_by(y, -1)",
		"contains('a')",
		"+1 == 1",
		"-x.a == 1",
		"-(1) == -1",
		"it.data.a == 1",
		"any(x, it == null)",
		"any(x, it.other == 1)",
		"followed_by(y, 1)",
		"err.status == 429",
	} {
		t.Run("reject "+bad, func(t *testing.T) {
			_, err := ParseContract([]byte(fmt.Sprintf("spec: tract/0.1\nscope: work\ninvariants:\n  - id: check\n    assert: %q\n", bad)))
			if err == nil {
				t.Fatalf("expected parse/prepare error for %q, got nil", bad)
			}
		})
	}
}

func TestPerSubtreePathResolutionAndFieldDisambiguation(t *testing.T) {
	t.Run("legacy path degraded dependency resolved per subtree", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: work
invariants:
  - id: guard
    when: "x.flag || true"
    forbids: [bad]
`)
		ev := mustEvidence(t, `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0,"degraded":["x"]}
{"type":"event","id":"a","trace_id":"t1","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"a1","trace_id":"t1","scope_id":"a","seq":2,"name":"x","kind":"emit","data":{"flag":false}}
{"type":"close","trace_id":"t1","scope_id":"a","complete":true,"pending_async":0}
{"type":"event","id":"b","trace_id":"t2","scope_id":"b","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"b1","trace_id":"t2","scope_id":"b","seq":2,"name":"x.flag","kind":"emit"}
{"type":"close","trace_id":"t2","scope_id":"b","complete":true,"pending_async":0}`)
		rep, err := Check(c, ev)
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["guard"]; got != Insuf {
			t.Fatalf("guard = %s, want INSUF: %s", got, reasonOf(rep, "guard"))
		}
		if r := reasonOf(rep, "guard"); !strings.Contains(r, "x") {
			t.Errorf("reason must name degraded event x, got %q", r)
		}
	})

	t.Run("field(x, flag) reads x even when literal x.flag exists", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: work
invariants:
  - id: exact
    assert: "field(x, flag) == 'from_x'"
`)
		ev := mustEvidence(t, meta+`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"e1","trace_id":"t","scope_id":"s","seq":2,"name":"x","kind":"emit","data":{"flag":"from_x"}}
{"type":"event","id":"e2","trace_id":"t","scope_id":"s","seq":3,"name":"x.flag","kind":"emit","data":{"flag":"other"}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)
		rep, err := Check(c, ev)
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["exact"]; got != Pass {
			t.Fatalf("exact = %s, want PASS: %s", got, reasonOf(rep, "exact"))
		}
	})
}
