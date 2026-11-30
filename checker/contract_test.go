package checker

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestContractValidationParity(t *testing.T) {
	ev := mustEvidence(t, meta+`
{"type":"event","id":"s_1","trace_id":"t_1","scope_id":"s_1","seq":1,"name":"test","kind":"scope"}
{"type":"close","trace_id":"t_1","scope_id":"s_1","complete":true,"pending_async":0}`)

	cases := []struct {
		name     string
		yaml     string
		contract *Contract
		ok       bool
	}{
		{
			name: "valid rule",
			yaml: "spec: tract/0.1\nscope: test\nrules:\n  - id: hit\n    when: 'cache.hit == true'\n    requires: [done]\n",
			contract: &Contract{
				Spec:  "tract/0.1",
				Scope: "test",
				Rules: []Rule{{ID: "hit", When: "cache.hit == true", Requires: []string{"done"}}},
			},
			ok: true,
		},
		{
			name: "missing spec header",
			yaml: "scope: test\ninvariants:\n  - id: ok\n    requires: [a]\n",
			contract: &Contract{
				Scope:      "test",
				Invariants: []Invariant{{ID: "ok", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "unsupported spec header",
			yaml: "spec: tract/0.2\nscope: test\ninvariants:\n  - id: ok\n    requires: [a]\n",
			contract: &Contract{
				Spec:       "tract/0.2",
				Scope:      "test",
				Invariants: []Invariant{{ID: "ok", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "legacy tract header rejected",
			yaml: "tract: '0.1'\nscope: test\ninvariants:\n  - id: ok\n    requires: [a]\n",
			contract: &Contract{
				Scope:      "test",
				Invariants: []Invariant{{ID: "ok", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "empty rules and invariants",
			yaml: "spec: tract/0.1\nscope: test\n",
			contract: &Contract{
				Spec:  "tract/0.1",
				Scope: "test",
			},
			ok: false,
		},
		{
			name: "duplicate id across rule and invariant",
			yaml: "spec: tract/0.1\nscope: test\nrules:\n  - id: same\n    when: 'true'\n    requires: [a]\ninvariants:\n  - id: same\n    forbids: [b]\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Rules:      []Rule{{ID: "same", When: "true", Requires: []string{"a"}}},
				Invariants: []Invariant{{ID: "same", Forbids: []string{"b"}}},
			},
			ok: false,
		},
		{
			name: "invalid id syntax",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: Upper\n    requires: [a]\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "Upper", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "rule missing when",
			yaml: "spec: tract/0.1\nscope: test\nrules:\n  - id: no_when\n    requires: [a]\n",
			contract: &Contract{
				Spec:  "tract/0.1",
				Scope: "test",
				Rules: []Rule{{ID: "no_when", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "bad when syntax",
			yaml: "spec: tract/0.1\nscope: test\nrules:\n  - id: bad_when\n    when: 'a == = b'\n    requires: [a]\n",
			contract: &Contract{
				Spec:  "tract/0.1",
				Scope: "test",
				Rules: []Rule{{ID: "bad_when", When: "a == = b", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "mixed primitives",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: mixed\n    requires: [a]\n    count: b\n    bound: '== 1'\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "mixed", Requires: []string{"a"}, Count: "b", Bound: "== 1"}},
			},
			ok: false,
		},
		{
			name: "invalid count bound text",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: count\n    count: request\n    bound: banana\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "count", Count: "request", Bound: "banana"}},
			},
			ok: false,
		},
		{
			name: "negative count bound",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: count\n    count: request\n    bound: '<= -1'\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "count", Count: "request", Bound: "<= -1"}},
			},
			ok: false,
		},
		{
			name: "overflowing count bound",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: count\n    count: request\n    bound: '<= 99999999999999999999999999999'\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "count", Count: "request", Bound: "<= 99999999999999999999999999999"}},
			},
			ok: false,
		},
		{
			name: "precedes wrong arity",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: ord\n    precedes: [a]\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "ord", Precedes: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "preserve missing from",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: pres\n    preserve: [x]\n    to: b\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "pres", Preserve: []string{"x"}, To: "b"}},
			},
			ok: false,
		},
		{
			name: "preserve missing to",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: pres\n    preserve: [x]\n    from: a\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "pres", Preserve: []string{"x"}, From: "a"}},
			},
			ok: false,
		},
		{
			name: "async_from missing target",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: lin\n    async_from: spawn\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "lin", AsyncFrom: "spawn"}},
			},
			ok: false,
		},
		{
			name: "foreign operand on precedes",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: ord\n    precedes: [a, b]\n    from: a\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "ord", Precedes: []string{"a", "b"}, From: "a"}},
			},
			ok: false,
		},
		{
			name: "on_error with both requires and forbids",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: retry\n    on_error: request\n    requires: [retry]\n    forbids: [drop]\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "retry", OnError: "request", Requires: []string{"retry"}, Forbids: []string{"drop"}}},
			},
			ok: true,
		},
	}

	dir := t.TempDir()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, parseErr := ParseContract([]byte(tc.yaml))
			if (parseErr == nil) != tc.ok {
				t.Errorf("ParseContract err = %v, want ok=%v", parseErr, tc.ok)
			}

			path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0600); err != nil {
				t.Fatal(err)
			}
			_, loadErr := LoadContract(path)
			if (loadErr == nil) != tc.ok {
				t.Errorf("LoadContract err = %v, want ok=%v", loadErr, tc.ok)
			}

			_, checkErr := Check(tc.contract, ev)
			if (checkErr == nil) != tc.ok {
				t.Errorf("Check err = %v, want ok=%v", checkErr, tc.ok)
			}
		})
	}
}

func TestInvariantYAMLBoundaryErrors(t *testing.T) {
	cases := []struct {
		name     string
		yaml     string
		wantKey  string
		wantLine string
	}{
		{
			name:     "unknown key",
			yaml:     "spec: tract/0.1\nscope: s\ninvariants:\n  - id: a\n    requires: [x]\n    bogus: 1\n",
			wantKey:  "bogus",
			wantLine: "line 6",
		},
		{
			name:     "merge key rejected",
			yaml:     "spec: tract/0.1\nscope: s\ninvariants:\n  - id: a\n    <<: {}\n    requires: [x]\n",
			wantKey:  "<<",
			wantLine: "line 5",
		},
		{
			name:     "duplicate key",
			yaml:     "spec: tract/0.1\nscope: s\ninvariants:\n  - id: a\n    requires: [x]\n    requires: [y]\n",
			wantKey:  "requires",
			wantLine: "line 6",
		},
		{
			name:     "explicit blank scalar",
			yaml:     "spec: tract/0.1\nscope: s\ninvariants:\n  - id: a\n    count: '   '\n    bound: '<= 1'\n",
			wantKey:  "count",
			wantLine: "line 5",
		},
		{
			name:     "explicit empty list",
			yaml:     "spec: tract/0.1\nscope: s\ninvariants:\n  - id: a\n    requires: []\n",
			wantKey:  "requires",
			wantLine: "line 5",
		},
		{
			name:     "explicit null operand",
			yaml:     "spec: tract/0.1\nscope: s\ninvariants:\n  - id: a\n    requires: [x]\n    when: null\n",
			wantKey:  "when",
			wantLine: "line 6",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseContract([]byte(tc.yaml))
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.wantKey) || !strings.Contains(msg, tc.wantLine) {
				t.Fatalf("error %q must contain key %q and %q", msg, tc.wantKey, tc.wantLine)
			}
		})
	}
}

func TestCheckRejectsMutatedWhenAfterParse(t *testing.T) {
	c := mustParse(t, "spec: tract/0.1\nscope: s\nrules:\n  - id: r\n    when: 'true'\n    requires: [done]\n")
	c.Rules[0].When = "a == = b"
	ev := mustEvidence(t, meta+`
{"type":"event","id":"s_1","trace_id":"t_1","scope_id":"s_1","seq":1,"name":"s","kind":"scope"}
{"type":"close","trace_id":"t_1","scope_id":"s_1","complete":true,"pending_async":0}`)
	if _, err := Check(c, ev); err == nil {
		t.Fatal("expected Check to reject mutated invalid When")
	}
}

func TestPreparedContractConcurrentChecks(t *testing.T) {
	c := mustParse(t, specContract)
	ev := mustEvidence(t, meta+hitScope+missScope)
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				rep, err := Check(c, ev)
				if err != nil {
					t.Errorf("Check failed: %v", err)
					return
				}
				if rep.Code != 0 {
					t.Errorf("code = %d, want 0", rep.Code)
					return
				}
			}
		}()
	}
	wg.Wait()
}
