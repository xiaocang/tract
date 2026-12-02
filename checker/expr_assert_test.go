package checker

import (
	"fmt"
	"strings"
	"testing"
)

func TestWordLogicalOperators(t *testing.T) {
	ev := mustEvidence(t, meta+`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":0,"name":"job","kind":"scope","data":{"not":true}}
{"type":"event","id":"n","trace_id":"t","scope_id":"s","seq":1,"name":"not","kind":"emit"}
{"type":"event","id":"o","trace_id":"t","scope_id":"s","seq":2,"name":"or","kind":"emit","data":{"and":true}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)
	for _, tc := range []struct {
		expr string
		want Status
	}{
		{"true or false and false", Pass},
		{"false ||true and not false", Pass},
		{"not (1 == 2)", Pass},
		{"not 1 == 2", Insuf},
		{"!1 == 2", Insuf},
		{"not missing_event.flag", Insuf},
		{"!missing_event.flag", Insuf},
		{"not in [true] and count(not) == 1 and field(or, and) == true and job.not", Pass},
		{"not - 1 == 0", Insuf},
		{"not", Pass},
		{"not and true", Pass},
		{"not and false", Fail},
		{"not or false", Pass},
		{"not or", Fail},
		{"not or -1 == 0", Pass},
		{"not or or false", Fail},
		{"not or in [false]", Pass},
		{"not and or", Pass},
		{"not !true and not ('and' == 'or')", Pass},
		{"not exists(notice) and not exists(or_pending)", Pass},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			c := mustParse(t, fmt.Sprintf("spec: tract/0.1\nscope: job\ninvariants:\n  - id: logical\n    assert: %q\n", tc.expr))
			rep, err := Check(c, ev)
			if err != nil {
				t.Fatal(err)
			}
			if got := statuses(rep)["logical"]; got != tc.want {
				t.Fatalf("logical = %s, want %s: %s", got, tc.want, reasonOf(rep, "logical"))
			}
		})
	}
}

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

func TestScopedFacts(t *testing.T) {
	t.Run("explicit null vs missing key vs null parent vs non-object vs array", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: work
facts:
  sig:
    from: input
    path: payload.signature
invariants:
  - id: sig_is_null
    assert: "sig == null"
`)
		for _, tc := range []struct {
			name string
			data string
			want Status
		}{
			{"explicit null", `{"payload":{"signature":null}}`, Pass},
			{"missing key", `{"payload":{}}`, Insuf},
			{"null parent", `{"payload":null}`, Insuf},
			{"scalar parent", `{"payload":"not-an-object"}`, Insuf},
			{"array intermediate", `{"payload":[{"signature":null}]}`, Insuf},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ev := mustEvidence(t, meta+fmt.Sprintf(`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"e1","trace_id":"t","scope_id":"s","seq":2,"name":"input","kind":"emit","data":%s}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`, tc.data))
				rep, err := Check(c, ev)
				if err != nil {
					t.Fatal(err)
				}
				if got := statuses(rep)["sig_is_null"]; got != tc.want {
					t.Fatalf("sig_is_null = %s, want %s: %s", got, tc.want, reasonOf(rep, "sig_is_null"))
				}
			})
		}
	})

	t.Run("array-valued leaf fact works with in operator", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: work
facts:
  allowed_tools:
    from: input
    path: payload.tools
invariants:
  - id: has_tool
    assert: "'get_weather' in allowed_tools"
  - id: missing_tool
    assert: "'delete_all' in allowed_tools"
`)
		ev := mustEvidence(t, meta+`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"e1","trace_id":"t","scope_id":"s","seq":2,"name":"input","kind":"emit","data":{"payload":{"tools":["get_weather","search"]}}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)
		rep, err := Check(c, ev)
		if err != nil {
			t.Fatal(err)
		}
		st := statuses(rep)
		if st["has_tool"] != Pass {
			t.Fatalf("has_tool = %s, want PASS: %s", st["has_tool"], reasonOf(rep, "has_tool"))
		}
		if st["missing_tool"] != Fail {
			t.Fatalf("missing_tool = %s, want FAIL: %s", st["missing_tool"], reasonOf(rep, "missing_tool"))
		}
	})

	t.Run("duplicate source in one scope is ambiguous for fact but passes field", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: work
facts:
  sig:
    from: input
    path: signature
invariants:
  - id: via_fact
    assert: "sig == 's1'"
  - id: via_field
    assert: "field(input, signature) == 's1'"
`)
		ev := mustEvidence(t, meta+`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"e1","trace_id":"t","scope_id":"s","seq":2,"name":"input","kind":"emit","data":{"signature":"s1"}}
{"type":"event","id":"e2","trace_id":"t","scope_id":"s","seq":3,"name":"input","kind":"emit","data":{"signature":"s1"}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)
		rep, err := Check(c, ev)
		if err != nil {
			t.Fatal(err)
		}
		st := statuses(rep)
		if st["via_fact"] != Insuf {
			t.Fatalf("via_fact = %s, want INSUF: %s", st["via_fact"], reasonOf(rep, "via_fact"))
		}
		if r := reasonOf(rep, "via_fact"); !strings.Contains(r, "ambiguous data") {
			t.Errorf("via_fact reason = %q, want substring %q", r, "ambiguous data")
		}
		if st["via_field"] != Pass {
			t.Fatalf("via_field = %s, want PASS: %s", st["via_field"], reasonOf(rep, "via_field"))
		}
	})

	t.Run("source only in another scope yields INSUF", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: target
facts:
  sig:
    from: input
    path: signature
invariants:
  - id: check
    assert: "sig == 's1'"
`)
		ev := mustEvidence(t, meta+`
{"type":"event","id":"o","trace_id":"t1","scope_id":"o","seq":1,"name":"other","kind":"scope"}
{"type":"event","id":"o1","trace_id":"t1","scope_id":"o","seq":2,"name":"input","kind":"emit","data":{"signature":"s1"}}
{"type":"close","trace_id":"t1","scope_id":"o","complete":true,"pending_async":0}
{"type":"event","id":"s","trace_id":"t2","scope_id":"s","seq":1,"name":"target","kind":"scope"}
{"type":"close","trace_id":"t2","scope_id":"s","complete":true,"pending_async":0}`)
		rep, err := Check(c, ev)
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["check"]; got != Insuf {
			t.Fatalf("check = %s, want INSUF: %s", got, reasonOf(rep, "check"))
		}
	})

	t.Run("absent degraded fact downgrades true or but preserves false and FAIL", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: work
facts:
  sig:
    from: input
    path: signature
invariants:
  - id: degraded_or
    assert: "true or sig == 's1'"
  - id: degraded_and
    assert: "false and sig == 's1'"
`)
		ev := mustEvidence(t, `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0,"degraded":["input"]}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)
		rep, err := Check(c, ev)
		if err != nil {
			t.Fatal(err)
		}
		st := statuses(rep)
		if st["degraded_or"] != Insuf {
			t.Fatalf("degraded_or = %s, want INSUF: %s", st["degraded_or"], reasonOf(rep, "degraded_or"))
		}
		if r := reasonOf(rep, "degraded_or"); !strings.Contains(r, "input") {
			t.Errorf("degraded_or reason = %q, want degraded event input", r)
		}
		if st["degraded_and"] != Fail {
			t.Fatalf("degraded_and = %s, want FAIL: %s", st["degraded_and"], reasonOf(rep, "degraded_and"))
		}
	})

	t.Run("fact in rule when and on_error when alongside err.code", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: job
facts:
  retry_enabled:
    from: config
    path: retry
rules:
  - id: enabled_path
    when: "retry_enabled"
    requires: [done]
invariants:
  - id: retry_on_temp
    on_error: worker.call
    when: "retry_enabled and err.code == 'E_TEMP'"
    requires: [worker.retry]
`)
		passingEv := mustEvidence(t, meta+`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"job","kind":"scope"}
{"type":"event","id":"e1","trace_id":"t","scope_id":"s","seq":2,"name":"config","kind":"emit","data":{"retry":true}}
{"type":"event","id":"e2","trace_id":"t","scope_id":"s","seq":3,"name":"worker.call","kind":"emit","err":{"code":"E_TEMP"}}
{"type":"event","id":"e3","trace_id":"t","scope_id":"s","seq":4,"name":"worker.retry","kind":"emit"}
{"type":"event","id":"e4","trace_id":"t","scope_id":"s","seq":5,"name":"done","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)
		rep, err := Check(c, passingEv)
		if err != nil {
			t.Fatal(err)
		}
		st := statuses(rep)
		if st["enabled_path"] != Pass {
			t.Fatalf("enabled_path = %s, want PASS: %s", st["enabled_path"], reasonOf(rep, "enabled_path"))
		}
		if st["retry_on_temp"] != Pass {
			t.Fatalf("retry_on_temp = %s, want PASS: %s", st["retry_on_temp"], reasonOf(rep, "retry_on_temp"))
		}

		missingRetryEv := mustEvidence(t, meta+`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"job","kind":"scope"}
{"type":"event","id":"e1","trace_id":"t","scope_id":"s","seq":2,"name":"config","kind":"emit","data":{"retry":true}}
{"type":"event","id":"e2","trace_id":"t","scope_id":"s","seq":3,"name":"worker.call","kind":"emit","err":{"code":"E_TEMP"}}
{"type":"event","id":"e3","trace_id":"t","scope_id":"s","seq":4,"name":"done","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)
		rep, err = Check(c, missingRetryEv)
		if err != nil {
			t.Fatal(err)
		}
		st = statuses(rep)
		if st["enabled_path"] != Pass {
			t.Fatalf("enabled_path = %s, want PASS: %s", st["enabled_path"], reasonOf(rep, "enabled_path"))
		}
		if st["retry_on_temp"] != Fail {
			t.Fatalf("retry_on_temp = %s, want FAIL: %s", st["retry_on_temp"], reasonOf(rep, "retry_on_temp"))
		}
	})

	t.Run("facts inside any predicate and contains arguments", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: work
facts:
  expected_tool:
    from: input
    path: tool_name
  secret:
    from: input
    path: signature
  body:
    from: output
    path: wire
invariants:
  - id: any_matches_fact
    assert: "any(item, it.data.tool == expected_tool)"
  - id: no_secret_leak
    assert: "not contains(body, secret)"
`)
		passEv := mustEvidence(t, meta+`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"e1","trace_id":"t","scope_id":"s","seq":2,"name":"input","kind":"emit","data":{"tool_name":"get_weather","signature":"sig-123"}}
{"type":"event","id":"e2","trace_id":"t","scope_id":"s","seq":3,"name":"item","kind":"emit","data":{"tool":"other"}}
{"type":"event","id":"e3","trace_id":"t","scope_id":"s","seq":4,"name":"item","kind":"emit","data":{"tool":"get_weather"}}
{"type":"event","id":"e4","trace_id":"t","scope_id":"s","seq":5,"name":"output","kind":"emit","data":{"wire":"{}"}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)
		rep, err := Check(c, passEv)
		if err != nil {
			t.Fatal(err)
		}
		st := statuses(rep)
		if st["any_matches_fact"] != Pass {
			t.Fatalf("any_matches_fact = %s, want PASS: %s", st["any_matches_fact"], reasonOf(rep, "any_matches_fact"))
		}
		if st["no_secret_leak"] != Pass {
			t.Fatalf("no_secret_leak = %s, want PASS: %s", st["no_secret_leak"], reasonOf(rep, "no_secret_leak"))
		}

		failEv := mustEvidence(t, meta+`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"e1","trace_id":"t","scope_id":"s","seq":2,"name":"input","kind":"emit","data":{"tool_name":"get_weather","signature":"sig-123"}}
{"type":"event","id":"e2","trace_id":"t","scope_id":"s","seq":3,"name":"item","kind":"emit","data":{"tool":"other"}}
{"type":"event","id":"e3","trace_id":"t","scope_id":"s","seq":4,"name":"output","kind":"emit","data":{"wire":"{\"leak\":\"sig-123\"}"}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)
		rep, err = Check(c, failEv)
		if err != nil {
			t.Fatal(err)
		}
		st = statuses(rep)
		if st["any_matches_fact"] != Fail {
			t.Fatalf("any_matches_fact = %s, want FAIL: %s", st["any_matches_fact"], reasonOf(rep, "any_matches_fact"))
		}
		if st["no_secret_leak"] != Fail {
			t.Fatalf("no_secret_leak = %s, want FAIL: %s", st["no_secret_leak"], reasonOf(rep, "no_secret_leak"))
		}
	})

	t.Run("open scope reads single observed fact while count stays INSUF", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: work
facts:
  mode:
    from: input
    path: mode
invariants:
  - id: read_open
    assert: "mode == 'buffered'"
  - id: count_open
    assert: "count(input) == 1"
`)
		ev := mustEvidence(t, meta+`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"e1","trace_id":"t","scope_id":"s","seq":2,"name":"input","kind":"emit","data":{"mode":"buffered"}}`)
		rep, err := Check(c, ev)
		if err != nil {
			t.Fatal(err)
		}
		st := statuses(rep)
		if st["read_open"] != Pass {
			t.Fatalf("read_open = %s, want PASS: %s", st["read_open"], reasonOf(rep, "read_open"))
		}
		if st["count_open"] != Insuf {
			t.Fatalf("count_open = %s, want INSUF: %s", st["count_open"], reasonOf(rep, "count_open"))
		}
	})

	t.Run("signed input with zero outputs across healthy closed, degraded output, and open scope", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: conv
facts:
  input_sig:
    from: input
    path: signature
  input_tool:
    from: input
    path: tool_name
  output_tool:
    from: output
    path: tool_name
invariants:
  - id: signed_output
    when: "input_sig != null"
    assert: "count(output) == 1 and output_tool == input_tool"
`)
		for _, tc := range []struct {
			name     string
			degraded bool
			closed   bool
			want     Status
		}{
			{"healthy closed", false, true, Fail},
			{"degraded output", true, true, Insuf},
			{"open scope", false, false, Insuf},
		} {
			t.Run(tc.name, func(t *testing.T) {
				hdr := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0`
				if tc.degraded {
					hdr += `,"degraded":["output"]`
				}
				hdr += "}\n"
				body := `{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"conv","kind":"scope"}
{"type":"event","id":"e1","trace_id":"t","scope_id":"s","seq":2,"name":"input","kind":"emit","data":{"signature":"sig-1","tool_name":"get_weather"}}`
				if tc.closed {
					body += "\n" + `{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`
				}
				rep, err := Check(c, mustEvidence(t, hdr+body))
				if err != nil {
					t.Fatal(err)
				}
				if got := statuses(rep)["signed_output"]; got != tc.want {
					t.Fatalf("signed_output = %s, want %s: %s", got, tc.want, reasonOf(rep, "signed_output"))
				}
			})
		}
	})

	t.Run("mixed scopes pass with signed buffered scope and yield INSUF when only skipped scopes appear", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: conv
facts:
  mode:
    from: input
    path: mode
  sig:
    from: input
    path: signature
  body:
    from: output
    path: wire
invariants:
  - id: buffered_signed
    when: "mode == 'buffered' and sig != null"
    assert: "count(output) == 1 and not contains(body, sig)"
`)
		signedBuffered := `
{"type":"event","id":"s1","trace_id":"t1","scope_id":"s1","seq":1,"name":"conv","kind":"scope"}
{"type":"event","id":"e1","trace_id":"t1","scope_id":"s1","seq":2,"name":"input","kind":"emit","data":{"mode":"buffered","signature":"sig-1"}}
{"type":"event","id":"e2","trace_id":"t1","scope_id":"s1","seq":3,"name":"output","kind":"emit","data":{"wire":"{}"}}
{"type":"close","trace_id":"t1","scope_id":"s1","complete":true,"pending_async":0}`
		skippedScopes := `
{"type":"event","id":"s2","trace_id":"t2","scope_id":"s2","seq":1,"name":"conv","kind":"scope"}
{"type":"event","id":"e3","trace_id":"t2","scope_id":"s2","seq":2,"name":"input","kind":"emit","data":{"mode":"streaming","signature":"sig-2"}}
{"type":"close","trace_id":"t2","scope_id":"s2","complete":true,"pending_async":0}
{"type":"event","id":"s3","trace_id":"t3","scope_id":"s3","seq":1,"name":"conv","kind":"scope"}
{"type":"event","id":"e4","trace_id":"t3","scope_id":"s3","seq":2,"name":"input","kind":"emit","data":{"mode":"buffered","signature":null}}
{"type":"close","trace_id":"t3","scope_id":"s3","complete":true,"pending_async":0}
{"type":"event","id":"s4","trace_id":"t4","scope_id":"s4","seq":1,"name":"unrelated","kind":"scope"}
{"type":"close","trace_id":"t4","scope_id":"s4","complete":true,"pending_async":0}`

		rep, err := Check(c, mustEvidence(t, meta+signedBuffered+skippedScopes))
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["buffered_signed"]; got != Pass {
			t.Fatalf("mixed scopes: buffered_signed = %s, want PASS: %s", got, reasonOf(rep, "buffered_signed"))
		}

		rep, err = Check(c, mustEvidence(t, meta+skippedScopes))
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["buffered_signed"]; got != Insuf {
			t.Fatalf("skipped only: buffered_signed = %s, want INSUF: %s", got, reasonOf(rep, "buffered_signed"))
		}
	})

	t.Run("fact name reused as an event name is rejected at preparation", func(t *testing.T) {
		for _, expr := range []string{
			"exists(mode)",
			"count(mode) == 1",
			"field(mode, x) == 1",
			"sum(mode, x) == 1",
			"any(mode, it.data.ok)",
			"followed_by(mode, 1)",
		} {
			_, err := ParseContract([]byte(`spec: tract/0.1
scope: work
facts:
  mode: {from: input, path: mode}
invariants:
  - id: shadowed
    assert: "` + expr + `"
`))
			if err == nil || !strings.Contains(err.Error(), "also a declared fact") {
				t.Fatalf("%q: want a fact/event name collision error, got %v", expr, err)
			}
		}

		c := mustParse(t, `spec: tract/0.1
scope: mode
facts:
  mode: {from: mode, path: value}
invariants:
  - {id: selected, when: "mode == 'buffered'", requires: [mode]}
  - {id: fields, assert: "mode.sub and field(input, mode) == mode"}
`)
		ev := mustEvidence(t, meta+`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":0,"name":"mode","kind":"scope","data":{"value":"buffered","sub":true}}
{"type":"event","id":"i","trace_id":"t","scope_id":"s","seq":1,"name":"input","kind":"emit","data":{"mode":"buffered"}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)
		rep, err := Check(c, ev)
		if err != nil {
			t.Fatal(err)
		}
		got := statuses(rep)
		for _, id := range []string{"selected", "fields"} {
			if got[id] != Pass {
				t.Fatalf("%s = %s, want PASS: %s", id, got[id], reasonOf(rep, id))
			}
		}
	})

	t.Run("ambiguous fact spreads through three-valued logic like any other unknown", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: work
facts:
  mode: {from: input, path: mode}
invariants:
  - {id: plain, assert: 'mode == "buffered"'}
  - {id: or_true, assert: 'true or mode == "buffered"'}
  - {id: and_false, assert: 'false and mode == "buffered"'}
  - {id: negated, assert: 'not (mode == "buffered")'}
`)
		ev := mustEvidence(t, meta+`
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"e1","trace_id":"t","scope_id":"s","seq":2,"name":"input","kind":"emit","data":{"mode":"buffered"}}
{"type":"event","id":"e2","trace_id":"t","scope_id":"s","seq":3,"name":"input","kind":"emit","data":{"mode":"buffered"}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)
		rep, err := Check(c, ev)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]Status{"plain": Insuf, "or_true": Pass, "and_false": Fail, "negated": Insuf}
		for id, expected := range want {
			if got := statuses(rep)[id]; got != expected {
				t.Fatalf("%s = %s, want %s: %s", id, got, expected, reasonOf(rep, id))
			}
		}
		if reason := reasonOf(rep, "plain"); !strings.Contains(reason, "ambiguous data") {
			t.Fatalf("plain reason must name ambiguity, got %q", reason)
		}
	})
}

func TestFailedBuiltin(t *testing.T) {
	const healthy = `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}`
	const degradedB = `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0,"degraded":["b"]}`
	const root = `{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":0,"name":"work","kind":"scope"}`
	const aOK = `{"type":"event","id":"a1","trace_id":"t","scope_id":"s","seq":1,"name":"a","kind":"emit"}`
	const aErr = `{"type":"event","id":"a2","trace_id":"t","scope_id":"s","seq":2,"name":"a","kind":"emit","err":{"code":1}}`
	const bOK = `{"type":"event","id":"b1","trace_id":"t","scope_id":"s","seq":3,"name":"b","kind":"emit"}`
	const closeRec = `{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`

	exprs := []string{
		"failed(a)",
		"failed(a, b)",
		"not failed(a, b)",
		"failed(a) or true",
		"failed(a) and false",
	}
	// Each failed(...) form must give exactly the verdict of its documented
	// expansion; the want columns pin that verdict explicitly as well.
	expand := map[string]string{
		"failed(a)":           "any(a, it.err != null)",
		"failed(a, b)":        "any(a, it.err != null) or any(b, it.err != null)",
		"not failed(a, b)":    "not (any(a, it.err != null) or any(b, it.err != null))",
		"failed(a) or true":   "any(a, it.err != null) or true",
		"failed(a) and false": "any(a, it.err != null) and false",
	}
	for _, tc := range []struct {
		name    string
		records []string
		want    []Status // one per exprs entry
	}{
		{"error reported", []string{healthy, root, aOK, aErr, bOK, closeRec}, []Status{Pass, Pass, Fail, Pass, Fail}},
		{"error before closure", []string{healthy, root, aErr}, []Status{Pass, Pass, Fail, Pass, Fail}},
		{"clean closed scope", []string{healthy, root, aOK, bOK, closeRec}, []Status{Fail, Fail, Pass, Pass, Fail}},
		{"clean but unclosed scope", []string{healthy, root, aOK, bOK}, []Status{Insuf, Insuf, Insuf, Pass, Fail}},
		{"clean with one argument degraded", []string{degradedB, root, aOK, bOK, closeRec}, []Status{Fail, Insuf, Insuf, Pass, Fail}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev := mustEvidence(t, strings.Join(tc.records, "\n"))
			var b strings.Builder
			b.WriteString("spec: tract/0.1\nscope: work\ninvariants:\n")
			for i, e := range exprs {
				fmt.Fprintf(&b, "  - id: sugar_%d\n    assert: %q\n  - id: plain_%d\n    assert: %q\n", i, e, i, expand[e])
			}
			rep, err := Check(mustParse(t, b.String()), ev)
			if err != nil {
				t.Fatal(err)
			}
			st := statuses(rep)
			for i, e := range exprs {
				sugar, plain := fmt.Sprintf("sugar_%d", i), fmt.Sprintf("plain_%d", i)
				if st[sugar] != tc.want[i] {
					t.Errorf("%s = %s, want %s: %s", e, st[sugar], tc.want[i], reasonOf(rep, sugar))
				}
				if st[sugar] != st[plain] {
					t.Errorf("%s = %s but its expansion %s = %s", e, st[sugar], expand[e], st[plain])
				}
			}
		})
	}
}

func TestFailedBuiltinRejectsBadArguments(t *testing.T) {
	for _, tc := range []struct {
		name, src, want string
	}{
		{"no arguments", `assert: "failed()"`, "at least one event name"},
		{"numeric argument", `assert: "failed(1)"`, "valid event name"},
		{"missing comma", `assert: "failed(a b)"`, "expected ',' or ')'"},
		{"trailing comma", `assert: "failed(a,)"`, "valid event name"},
		{"unclosed", `assert: "failed(a"`, "expected ',' or ')'"},
		{"bare keyword", `assert: "failed"`, "failed: expected '('"},
		{"fact as event", `assert: "failed(sig)"`, "also a declared fact"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := "spec: tract/0.1\nscope: work\nfacts:\n  sig: {from: input, path: sig}\ninvariants:\n  - id: x\n    " + tc.src + "\n"
			_, err := ParseContract([]byte(src))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
	t.Run("fact named failed is reserved", func(t *testing.T) {
		src := "spec: tract/0.1\nscope: work\nfacts:\n  failed: {from: input, path: sig}\ninvariants:\n  - id: x\n    requires: [a]\n"
		_, err := ParseContract([]byte(src))
		if err == nil || !strings.Contains(err.Error(), `fact name "failed" is reserved`) {
			t.Fatalf("error = %v, want reserved-name error", err)
		}
	})
}

func TestNamedPredicates(t *testing.T) {
	const root = `{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":0,"name":"run","kind":"scope"}`
	const closeRec = `{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`
	pipeline := `spec: tract/0.1
scope: run
facts:
  exit_code: {from: exit, path: code}
predicates:
  run_ok: "not failed(parse) and not run_error"
  run_error: "failed(render, write)"
invariants:
  - id: ok_completes
    when: "run_ok"
    requires: [render, write, exit]
  - id: ok_exits_zero
    when: "run_ok"
    assert: "exit_code == 0"
  - id: error_exits_three
    when: "run_error"
    assert: "exit_code == 3"
`
	// An invariant whose when matches no scope is INSUF (never vacuously PASS).
	ev := func(records ...string) *Evidence {
		return mustEvidence(t, strings.Join(append([]string{meta, root}, append(records, closeRec)...), "\n"))
	}
	for _, tc := range []struct {
		name string
		ev   *Evidence
		want map[string]Status
	}{
		{
			"clean run",
			ev(`{"type":"event","id":"p","trace_id":"t","scope_id":"s","seq":1,"name":"parse","kind":"emit"}`,
				`{"type":"event","id":"r","trace_id":"t","scope_id":"s","seq":2,"name":"render","kind":"emit"}`,
				`{"type":"event","id":"w","trace_id":"t","scope_id":"s","seq":3,"name":"write","kind":"emit"}`,
				`{"type":"event","id":"x","trace_id":"t","scope_id":"s","seq":4,"name":"exit","kind":"emit","data":{"code":0}}`),
			map[string]Status{"ok_completes": Pass, "ok_exits_zero": Pass, "error_exits_three": Insuf},
		},
		{
			"skipped write",
			ev(`{"type":"event","id":"r","trace_id":"t","scope_id":"s","seq":2,"name":"render","kind":"emit"}`,
				`{"type":"event","id":"x","trace_id":"t","scope_id":"s","seq":4,"name":"exit","kind":"emit","data":{"code":0}}`),
			map[string]Status{"ok_completes": Fail, "ok_exits_zero": Pass, "error_exits_three": Insuf},
		},
		{
			"write error with wrong exit",
			ev(`{"type":"event","id":"r","trace_id":"t","scope_id":"s","seq":2,"name":"render","kind":"emit"}`,
				`{"type":"event","id":"w","trace_id":"t","scope_id":"s","seq":3,"name":"write","kind":"emit","err":{"msg":"denied"}}`,
				`{"type":"event","id":"x","trace_id":"t","scope_id":"s","seq":4,"name":"exit","kind":"emit","data":{"code":0}}`),
			map[string]Status{"ok_completes": Insuf, "ok_exits_zero": Insuf, "error_exits_three": Fail},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := Check(mustParse(t, pipeline), tc.ev)
			if err != nil {
				t.Fatal(err)
			}
			for id, want := range tc.want {
				if got := statuses(rep)[id]; got != want {
					t.Errorf("%s = %s, want %s: %s", id, got, want, reasonOf(rep, id))
				}
			}
		})
	}

	t.Run("referenced inside any and on_error.when", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: run
predicates:
  strict: "exists(strict_mode)"
invariants:
  - id: strict_item_seen
    assert: "any(item, it.data.ok and strict)"
  - id: strict_error_stops
    on_error: step
    when: "strict and err.code == 1"
    forbids: [publish]
`)
		rep, err := Check(c, mustEvidence(t, strings.Join([]string{meta, root,
			`{"type":"event","id":"m","trace_id":"t","scope_id":"s","seq":1,"name":"strict_mode","kind":"emit"}`,
			`{"type":"event","id":"i","trace_id":"t","scope_id":"s","seq":2,"name":"item","kind":"emit","data":{"ok":true}}`,
			`{"type":"event","id":"e","trace_id":"t","scope_id":"s","seq":3,"name":"step","kind":"emit","err":{"code":1}}`,
			`{"type":"event","id":"p","trace_id":"t","scope_id":"s","seq":4,"name":"publish","kind":"emit"}`,
			closeRec}, "\n")))
		if err != nil {
			t.Fatal(err)
		}
		st := statuses(rep)
		if st["strict_item_seen"] != Pass {
			t.Errorf("strict_item_seen = %s, want PASS: %s", st["strict_item_seen"], reasonOf(rep, "strict_item_seen"))
		}
		if st["strict_error_stops"] != Fail {
			t.Errorf("strict_error_stops = %s, want FAIL: %s", st["strict_error_stops"], reasonOf(rep, "strict_error_stops"))
		}
	})

	t.Run("non-boolean predicate is unreadable", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: run
predicates:
  how_many: "count(item)"
invariants:
  - id: bare
    assert: "how_many"
  - id: compared
    assert: "how_many == 1"
`)
		rep, err := Check(c, mustEvidence(t, strings.Join([]string{meta, root,
			`{"type":"event","id":"i","trace_id":"t","scope_id":"s","seq":1,"name":"item","kind":"emit"}`, closeRec}, "\n")))
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"bare", "compared"} {
			if got := statuses(rep)[id]; got != Insuf {
				t.Errorf("%s = %s, want INSUF: %s", id, got, reasonOf(rep, id))
			}
		}
	})

	t.Run("degraded event inside a nested predicate downgrades the verdict", func(t *testing.T) {
		c := mustParse(t, `spec: tract/0.1
scope: run
predicates:
  inner: "exists(probe)"
  outer: "inner and true"
invariants:
  - id: via_when
    when: "outer"
    requires: [done]
  - id: via_assert
    assert: "outer"
  - id: unrelated
    requires: [done]
`)
		degraded := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0,"degraded":["probe"]}`
		rep, err := Check(c, mustEvidence(t, strings.Join([]string{degraded, root,
			`{"type":"event","id":"p","trace_id":"t","scope_id":"s","seq":1,"name":"probe","kind":"emit"}`,
			`{"type":"event","id":"d","trace_id":"t","scope_id":"s","seq":2,"name":"done","kind":"emit"}`,
			closeRec}, "\n")))
		if err != nil {
			t.Fatal(err)
		}
		st := statuses(rep)
		for _, id := range []string{"via_when", "via_assert"} {
			if st[id] != Insuf || !strings.Contains(reasonOf(rep, id), `"probe"`) {
				t.Errorf("%s = %s (%s), want INSUF naming probe", id, st[id], reasonOf(rep, id))
			}
		}
		if st["unrelated"] != Pass {
			t.Errorf("unrelated = %s, want PASS: %s", st["unrelated"], reasonOf(rep, "unrelated"))
		}
	})

	t.Run("diamond-shaped DAG stays fast", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("spec: tract/0.1\nscope: run\npredicates:\n  p0: \"exists(item)\"\n")
		const depth = 40
		for i := 1; i <= depth; i++ {
			fmt.Fprintf(&b, "  p%d: \"p%d and p%d\"\n", i, i-1, i-1)
		}
		fmt.Fprintf(&b, "invariants:\n  - id: deep\n    assert: \"p%d\"\n", depth)
		rep, err := Check(mustParse(t, b.String()), mustEvidence(t, strings.Join([]string{meta, root,
			`{"type":"event","id":"i","trace_id":"t","scope_id":"s","seq":1,"name":"item","kind":"emit"}`, closeRec}, "\n")))
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses(rep)["deep"]; got != Pass {
			t.Fatalf("deep = %s, want PASS: %s", got, reasonOf(rep, "deep"))
		}
	})
}
