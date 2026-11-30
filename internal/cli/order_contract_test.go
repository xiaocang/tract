package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaocang/tract/checker"
	"gopkg.in/yaml.v3"
)

func TestOrderContract(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	behaviorPath := filepath.Join(root, "examples", "order.behavior.yaml")
	contractPath := filepath.Join(root, "examples", "order.tract.yaml")
	evidencePath := filepath.Join(root, "examples", "order-all.jsonl")

	// Verify 1:1 ID parity between order.behavior.yaml and order.tract.yaml.
	var beh struct {
		Rules []struct {
			ID string `yaml:"id"`
		} `yaml:"rules"`
	}
	behBytes, err := os.ReadFile(behaviorPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(behBytes, &beh); err != nil {
		t.Fatal(err)
	}
	spec, err := checker.LoadContract(contractPath)
	if err != nil {
		t.Fatalf("LoadContract: %v", err)
	}

	behIDs := map[string]int{}
	for _, r := range beh.Rules {
		behIDs[r.ID]++
		if behIDs[r.ID] > 1 {
			t.Fatalf("duplicate behavior id %q", r.ID)
		}
	}
	execIDs := map[string]int{}
	for _, r := range spec.Rules {
		execIDs[r.ID]++
	}
	for _, inv := range spec.Invariants {
		execIDs[inv.ID]++
	}
	for id, n := range execIDs {
		if n > 1 {
			t.Errorf("duplicate executable id %q", id)
		}
		if behIDs[id] == 0 {
			t.Errorf("extra executable id %q not in behavior contract", id)
		}
	}
	for id := range behIDs {
		if execIDs[id] == 0 {
			t.Errorf("missing executable id %q from behavior contract", id)
		}
	}

	// Build the real CLI once.
	temp := t.TempDir()
	binary := filepath.Join(temp, "tract")
	build := exec.Command("go", "build", "-o", binary, "./cmd/tract")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}

	cleanBytes, err := os.ReadFile(evidencePath)
	if err != nil {
		t.Fatal(err)
	}
	clean := string(cleanBytes)

	runCLI := func(t *testing.T, evContent string) (int, string) {
		t.Helper()
		p := filepath.Join(t.TempDir(), "order.jsonl")
		if err := os.WriteFile(p, []byte(evContent), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(binary, "check", contractPath, p)
		out, err := cmd.CombinedOutput()
		code := 0
		if err != nil {
			exit, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatal(err)
			}
			code = exit.ExitCode()
		}
		return code, string(out)
	}

	t.Run("run as shipped", func(t *testing.T) {
		code, out := runCLI(t, clean)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; output:\n%s", code, out)
		}
		if strings.Count(out, "PASS ") != 4 {
			t.Errorf("want 4 PASS lines, got:\n%s", out)
		}
		for id := range behIDs {
			want := "PASS " + id
			if strings.Count(out, want) != 1 {
				t.Errorf("want %q once, got:\n%s", want, out)
			}
		}
		if !strings.Contains(out, "missing_closure: 0") {
			t.Errorf("want missing_closure: 0, got:\n%s", out)
		}
	})

	t.Run("omit order.rejected fails reject_unknown_item", func(t *testing.T) {
		mut := strings.Replace(clean,
			`{"type":"event","id":"rejected_done","seq":3,"name":"order.rejected","kind":"emit","trace_id":"trace_rejected","scope_id":"rejected"}`+"\n",
			"", 1)
		code, out := runCLI(t, mut)
		if code != 1 || !strings.Contains(out, "FAIL reject_unknown_item") {
			t.Fatalf("code=%d, want 1 with FAIL reject_unknown_item; out:\n%s", code, out)
		}
	})

	t.Run("payment.attempt after rejection fails reject_unknown_item", func(t *testing.T) {
		attempt := `{"type":"event","id":"rejected_pay","seq":4,"name":"payment.attempt","kind":"emit","data":{"status":null},"err":{"message":""},"trace_id":"trace_rejected","scope_id":"rejected"}` + "\n"
		mut := strings.Replace(clean,
			`{"type":"close","complete":true,"pending_async":0,"trace_id":"trace_rejected","scope_id":"rejected"}`,
			attempt+`{"type":"close","complete":true,"pending_async":0,"trace_id":"trace_rejected","scope_id":"rejected"}`, 1)
		code, out := runCLI(t, mut)
		if code != 1 || !strings.Contains(out, "FAIL reject_unknown_item") {
			t.Fatalf("code=%d, want 1 with FAIL reject_unknown_item; out:\n%s", code, out)
		}
	})

	t.Run("wrong recorded total fails keep_total_consistent", func(t *testing.T) {
		mut := strings.Replace(clean, `"total":17.50`, `"total":17.49`, 1)
		code, out := runCLI(t, mut)
		if code != 1 || !strings.Contains(out, "FAIL keep_total_consistent") {
			t.Fatalf("code=%d, want 1 with FAIL keep_total_consistent; out:\n%s", code, out)
		}
	})

	t.Run("503 followed by 500 and 200 fails retry_transient_charge_once", func(t *testing.T) {
		// Swap statuses of pay_1 (500 -> 503) and pay_2 (503 -> 500) so sequence is 503, 500, 200.
		mut := strings.Replace(clean,
			`"id":"checkout_pay_1","seq":6,"name":"payment.attempt","kind":"emit","data":{"status":500}`,
			`"id":"checkout_pay_1","seq":6,"name":"payment.attempt","kind":"emit","data":{"status":503}`, 1)
		mut = strings.Replace(mut,
			`"id":"checkout_pay_2","seq":7,"name":"payment.attempt","kind":"emit","data":{"status":503}`,
			`"id":"checkout_pay_2","seq":7,"name":"payment.attempt","kind":"emit","data":{"status":500}`, 1)
		code, out := runCLI(t, mut)
		if code != 1 || !strings.Contains(out, "FAIL retry_transient_charge_once") {
			t.Fatalf("code=%d, want 1 with FAIL retry_transient_charge_once; out:\n%s", code, out)
		}
	})

	t.Run("503 only passes retry_transient_charge_once", func(t *testing.T) {
		mut := strings.Replace(clean,
			`{"type":"event","id":"checkout_pay_1","seq":6,"name":"payment.attempt","kind":"emit","data":{"status":500},"err":{"message":"issuer unavailable"},"trace_id":"trace_checkout","scope_id":"checkout"}`+"\n",
			"", 1)
		mut = strings.Replace(mut,
			`{"type":"event","id":"checkout_pay_3","seq":8,"name":"payment.attempt","kind":"emit","data":{"status":200},"trace_id":"trace_checkout","scope_id":"checkout"}`+"\n",
			"", 1)
		code, out := runCLI(t, mut)
		if code != 0 || !strings.Contains(out, "PASS retry_transient_charge_once") {
			t.Fatalf("code=%d, want 0 with PASS retry_transient_charge_once; out:\n%s", code, out)
		}
	})

	t.Run("503 then 200 passes retry_transient_charge_once", func(t *testing.T) {
		mut := strings.Replace(clean,
			`{"type":"event","id":"checkout_pay_1","seq":6,"name":"payment.attempt","kind":"emit","data":{"status":500},"err":{"message":"issuer unavailable"},"trace_id":"trace_checkout","scope_id":"checkout"}`+"\n",
			"", 1)
		code, out := runCLI(t, mut)
		if code != 0 || !strings.Contains(out, "PASS retry_transient_charge_once") {
			t.Fatalf("code=%d, want 0 with PASS retry_transient_charge_once; out:\n%s", code, out)
		}
	})

	for _, leaked := range []string{"issuer unavailable", "provider busy"} {
		t.Run("leaking "+leaked+" fails hide_provider_errors", func(t *testing.T) {
			mut := strings.Replace(clean, `"body":"accepted"`, `"body":"payment failed: `+leaked+` (retry later)"`, 1)
			code, out := runCLI(t, mut)
			if code != 1 || !strings.Contains(out, "FAIL hide_provider_errors") {
				t.Fatalf("code=%d, want 1 with FAIL hide_provider_errors; out:\n%s", code, out)
			}
		})
	}

	t.Run("empty error message passes hide_provider_errors", func(t *testing.T) {
		mut := strings.Replace(clean, `"message":"issuer unavailable"`, `"message":""`, 1)
		code, out := runCLI(t, mut)
		if code != 0 || !strings.Contains(out, "PASS hide_provider_errors") {
			t.Fatalf("code=%d, want 0 with PASS hide_provider_errors; out:\n%s", code, out)
		}
	})

	t.Run("missing line amount yields INSUF keep_total_consistent", func(t *testing.T) {
		mut := strings.Replace(clean, `,"amount":12.50`, "", 1)
		code, out := runCLI(t, mut)
		if code != 2 || !strings.Contains(out, "INSUF keep_total_consistent") {
			t.Fatalf("code=%d, want 2 with INSUF keep_total_consistent; out:\n%s", code, out)
		}
	})

	t.Run("missing err.message yields INSUF hide_provider_errors", func(t *testing.T) {
		mut := strings.Replace(clean, `"err":{"message":"provider busy"}`, `"err":{}`, 1)
		code, out := runCLI(t, mut)
		if code != 2 || !strings.Contains(out, "INSUF hide_provider_errors") {
			t.Fatalf("code=%d, want 2 with INSUF hide_provider_errors; out:\n%s", code, out)
		}
	})

	for _, badPending := range []string{"-1", "0.5"} {
		t.Run("invalid pending_async "+badPending+" exits 3 with line diagnostic", func(t *testing.T) {
			mut := strings.Replace(clean, `"pending_async":0`, `"pending_async":`+badPending, 1)
			code, out := runCLI(t, mut)
			if code != 3 || !strings.Contains(out, "line 5:") || strings.Contains(out, "PASS ") || strings.Contains(out, "FAIL ") || strings.Contains(out, "INSUF ") {
				t.Fatalf("code=%d, want 3 with line 5 diagnostic and no verdicts; out:\n%s", code, out)
			}
		})
	}
}
