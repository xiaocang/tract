package smoke_test

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"testing"

	tract "github.com/xiaocang/tract/examples/emitters/go"
)

type record map[string]any

func TestScopeSourceCallers(t *testing.T) {
	if os.Getenv("TRACT_EVIDENCE") == "" {
		t.Skip("TRACT_EVIDENCE is not set")
	}
	tract.Scope("source.sync", func(emit tract.Emit) { emit("source.sync.emit", nil) })
	tract.AsyncScope("source.async", func(emit tract.Emit, spawn tract.Spawn) {
		emit("source.async.emit", nil)
		work := spawn("source.spawn")
		work.Emit("source.spawn.emit", nil)
		work.Finish()
	})
	for _, r := range readEvidence(t) {
		name, _ := r["name"].(string)
		if !strings.HasPrefix(name, "source.") {
			continue
		}
		src, _ := r["src"].(map[string]any)
		file, _ := src["file"].(string)
		if !strings.HasSuffix(file, "async_test.go") || src["line"].(float64) <= 0 {
			t.Errorf("%s source = %v", name, src)
		}
	}
}

// readEvidence returns every record written so far in the session.
func readEvidence(t *testing.T) []record {
	t.Helper()
	path := os.Getenv("TRACT_EVIDENCE")
	if path == "" {
		t.Skip("TRACT_EVIDENCE is not set")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open evidence: %v", err)
	}
	defer f.Close()
	var out []record
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var r record
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatalf("bad evidence line %q: %v", line, err)
		}
		out = append(out, r)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan evidence: %v", err)
	}
	return out
}

func scopeRoot(t *testing.T, recs []record, name string) record {
	t.Helper()
	for _, r := range recs {
		if r["type"] == "event" && r["kind"] == "scope" && r["name"] == name {
			return r
		}
	}
	t.Fatalf("no scope root named %q", name)
	return nil
}

func scopeClose(t *testing.T, recs []record, rootID string) record {
	t.Helper()
	for _, r := range recs {
		if r["type"] == "close" && r["scope_id"] == rootID {
			return r
		}
	}
	t.Fatalf("no close for scope %q", rootID)
	return nil
}

func recordByName(t *testing.T, recs []record, scopeID, name string) record {
	t.Helper()
	for _, r := range recs {
		if r["type"] == "event" && r["scope_id"] == scopeID && r["name"] == name {
			return r
		}
	}
	t.Fatalf("no event %q in scope %q", name, scopeID)
	return nil
}

// A launch that finishes inside the scope leaves a reliable close, and the work's
// own event points back at the launch record.
func TestSpawnLinksParentAndClosesReliably(t *testing.T) {
	if os.Getenv("TRACT_EVIDENCE") == "" {
		t.Skip("TRACT_EVIDENCE is not set")
	}
	tract.AsyncScope("async.finished", func(emit tract.Emit, spawn tract.Spawn) {
		emit("async.request", map[string]any{"ok": true})
		work := spawn("async.work")
		if work.ID == "" {
			t.Fatal("spawn returned no id")
		}
		work.Emit("async.work.done", map[string]any{"ok": true})
		work.Finish()
	})

	recs := readEvidence(t)
	root := scopeRoot(t, recs, "async.finished")
	rootID, _ := root["id"].(string)

	launch := recordByName(t, recs, rootID, "async.work")
	if launch["kind"] != "spawn" {
		t.Fatalf("async.work kind = %v, want spawn", launch["kind"])
	}
	target := recordByName(t, recs, rootID, "async.work.done")
	if target["parent_id"] != launch["id"] {
		t.Fatalf("parent_id = %v, want %v", target["parent_id"], launch["id"])
	}
	close := scopeClose(t, recs, rootID)
	if close["complete"] != true || close["pending_async"] != float64(0) {
		t.Fatalf("close = %v, want complete with no outstanding work", close)
	}
}

// Work still outstanding at the end of the scope must not be reported as a reliable close.
func TestUnfinishedSpawnIsNotACompleteClose(t *testing.T) {
	tract.AsyncScope("async.orphan", func(_ tract.Emit, spawn tract.Spawn) {
		work := spawn("async.work")
		work.Emit("async.work.done", map[string]any{"ok": true})
	})

	recs := readEvidence(t)
	root := scopeRoot(t, recs, "async.orphan")
	rootID, _ := root["id"].(string)
	close := scopeClose(t, recs, rootID)
	if close["complete"] != false {
		t.Fatalf("complete = %v, want false while work is outstanding", close["complete"])
	}
	if close["pending_async"] != float64(1) {
		t.Fatalf("pending_async = %v, want 1", close["pending_async"])
	}
}

// Finish is idempotent and writes nothing once the scope has closed.
func TestFinishAfterCloseWritesNothing(t *testing.T) {
	var work tract.Spawned
	tract.AsyncScope("async.late-finish", func(_ tract.Emit, spawn tract.Spawn) {
		work = spawn("async.work")
	})
	before := len(readEvidence(t))

	work.Finish()
	work.Finish()

	recs := readEvidence(t)
	if len(recs) != before {
		t.Fatalf("records after close = %d, want %d", len(recs), before)
	}
}

func TestSpawnedGoroutineFinishesBeforeClose(t *testing.T) {
	if os.Getenv("TRACT_EVIDENCE") == "" {
		t.Skip("TRACT_EVIDENCE is not set")
	}
	tract.AsyncScope("async.goroutine", func(_ tract.Emit, spawn tract.Spawn) {
		work := spawn("async.work")
		done := make(chan struct{})
		go func() {
			defer close(done)
			work.Emit("async.work.done", nil)
			work.Finish()
		}()
		<-done
	})
	recs := readEvidence(t)
	root := scopeRoot(t, recs, "async.goroutine")
	rootID := root["id"].(string)
	launch := recordByName(t, recs, rootID, "async.work")
	if target := recordByName(t, recs, rootID, "async.work.done"); target["parent_id"] != launch["id"] {
		t.Fatalf("parent_id = %v, want %v", target["parent_id"], launch["id"])
	}
	if close := scopeClose(t, recs, rootID); close["complete"] != true || close["pending_async"] != float64(0) {
		t.Fatalf("close = %v, want complete with no outstanding work", close)
	}
}
