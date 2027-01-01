package tract

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestInvalidPayloadIsContainedAndIncomplete(t *testing.T) {
	old := path
	path = filepath.Join(t.TempDir(), "evidence.jsonl")
	defer func() { path = old }()
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	cyclic := map[string]any{}
	cyclic["self"] = cyclic
	continued := false
	Scope("bad", func(emit Emit) {
		emit("nan", map[string]any{"x": math.NaN()})
		emit("cycle", cyclic)
		emit("bytes", map[string]any{"x": []byte{1}})
		continued = true
	})
	if !continued {
		t.Fatal("invalid payload stopped application")
	}
	records := readRecords(t, path)
	if len(records) != 2 {
		t.Fatalf("unexpected records: %#v", records)
	}
	close := records[1]
	if close["complete"] != false || close["err"].(map[string]any)["type"] != "InvalidPayload" {
		t.Fatalf("close: %#v", close)
	}
}

func TestPanicPreservesIdentityAndRecordsSafeType(t *testing.T) {
	old := path
	path = filepath.Join(t.TempDir(), "evidence.jsonl")
	defer func() { path = old }()
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	sentinel := &struct{ Secret string }{"secret-never-log"}
	func() {
		defer func() {
			if got := recover(); got != sentinel {
				t.Errorf("panic identity changed: %v", got)
			}
		}()
		Scope("panic", func(Emit) { panic(sentinel) })
	}()
	records := readRecords(t, path)
	close := records[len(records)-1]
	if close["complete"] != false || close["err"] == nil {
		t.Fatalf("close: %#v", close)
	}
	contents, _ := os.ReadFile(path)
	if strings.Contains(string(contents), "secret-never-log") || strings.Contains(string(contents), "Secret") {
		t.Fatal("panic contents leaked")
	}
}
func TestSourceRootRejectsOutsideAndFindsFile(t *testing.T) {
	t.Setenv("TRACT_SOURCE_ROOT", t.TempDir())
	if got := source(0); len(got) != 0 {
		t.Fatalf("outside accepted: %#v", got)
	}
	t.Setenv("TRACT_SOURCE_ROOT", "")
	got := source(0)
	file, _ := got["file"].(string)
	if !strings.HasSuffix(file, "examples/emitters/go/tract_test.go") {
		t.Fatalf("source: %#v", got)
	}
}
func readRecords(t *testing.T, p string) []map[string]any {
	t.Helper()
	b, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var v map[string]any
		if e := json.Unmarshal([]byte(line), &v); e != nil {
			t.Fatal(e)
		}
		out = append(out, v)
	}
	return out
}

func TestAcyclicSubsliceAccepted(t *testing.T) {
	values := make([]any, 2)
	values[0] = 1
	values[1] = values[:1]
	if !validJSON(reflect.ValueOf(values), make(map[visit]bool)) {
		t.Fatal("acyclic shared subslice rejected")
	}
	values[1] = values
	if validJSON(reflect.ValueOf(values), make(map[visit]bool)) {
		t.Fatal("cycle accepted")
	}
}
func TestLegacySourceRoot(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACT_SOURCE_ROOT", "")
	t.Setenv("TRACT_SRC_ROOT", root)
	if got := source(0); len(got) == 0 {
		t.Fatal("legacy root not recognized")
	}
	t.Setenv("TRACT_SOURCE_ROOT", t.TempDir())
	if got := source(0); len(got) != 0 {
		t.Fatal("new source root must take precedence")
	}
}

type customText int

func (customText) MarshalText() ([]byte, error) { return []byte("converted"), nil }

type customKey string

func (customKey) MarshalText() ([]byte, error) { return []byte("converted"), nil }
func TestCustomTextMarshalersRejected(t *testing.T) {
	for _, value := range []any{customText(42), map[customKey]any{"original": 1}} {
		if validJSON(reflect.ValueOf(value), make(map[visit]bool)) {
			t.Fatalf("accepted custom marshaler %T", value)
		}
	}
}
func TestSourceDiscoveryOutsideCheckout(t *testing.T) {
	t.Setenv("TRACT_SOURCE_ROOT", "")
	t.Setenv("TRACT_SRC_ROOT", "")
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chdir(old); err != nil {
			t.Error(err)
		}
	}()
	if got := source(0); len(got) == 0 {
		t.Fatal("failed to locate source checkout")
	}
}

type rewritingNumber int

func (*rewritingNumber) MarshalJSON() ([]byte, error) { return []byte(`"rewritten"`), nil }

type recursivePointer *recursivePointer
type genericPanic[T any] struct{}

func TestAddressableMarshalerRejectedAndClosesIncomplete(t *testing.T) {
	old := path
	path = filepath.Join(t.TempDir(), "evidence.jsonl")
	defer func() { path = old }()
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	continued := false
	Scope("custom", func(emit Emit) {
		emit("number", map[string]any{"numbers": []rewritingNumber{42}})
		continued = true
	})
	if !continued {
		t.Fatal("invalid payload interrupted business")
	}
	records := readRecords(t, path)
	if len(records) != 2 || records[1]["complete"] != false {
		t.Fatalf("invalid value was emitted or scope was complete: %#v", records)
	}
}

func TestRecursiveAndGenericPanicTypesAreSafe(t *testing.T) {
	old := path
	path = filepath.Join(t.TempDir(), "evidence.jsonl")
	defer func() { path = old }()
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var sentinel recursivePointer
	func() {
		defer func() {
			if recover() != sentinel {
				t.Error("panic identity changed")
			}
		}()
		Scope("recursive", func(Emit) { panic(sentinel) })
	}()
	generic := genericPanic[struct {
		Secret string `json:"sensitive-tag"`
	}]{}
	func() {
		defer func() {
			if recover() != generic {
				t.Error("generic panic changed")
			}
		}()
		Scope("generic", func(Emit) { panic(generic) })
	}()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(contents), "Secret") || strings.Contains(string(contents), "sensitive-tag") {
		t.Fatalf("type leaked: %s", contents)
	}
	records := readRecords(t, path)
	if len(records) != 4 || records[1]["complete"] != false || records[3]["complete"] != false {
		t.Fatalf("unexpected closures: %#v", records)
	}
}

type LongPanicTypeXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX struct{}

func TestLongPanicTypeIsBoundedAndPreservesIdentity(t *testing.T) {
	old := path
	path = filepath.Join(t.TempDir(), "evidence.jsonl")
	defer func() { path = old }()
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	sentinel := &LongPanicTypeXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX{}
	func() {
		defer func() {
			if recover() != sentinel {
				t.Error("panic identity changed")
			}
		}()
		Scope("long-type", func(Emit) { panic(sentinel) })
	}()
	records := readRecords(t, path)
	close := records[len(records)-1]
	kind, ok := close["err"].(map[string]any)["type"].(string)
	if !ok || len(kind) > 128 || close["complete"] != false {
		t.Fatalf("unbounded or incomplete metadata: %#v", close)
	}
}

func TestNoCheckoutRootFailsClosed(t *testing.T) {
	sourceFile := filepath.Join(t.TempDir(), "source.go")
	if err := os.WriteFile(sourceFile, []byte("package p"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := findSourceRoot(sourceFile); got != "" {
		t.Fatalf("found unexpected checkout: %q", got)
	}
}

func TestJSONNumberValidationAndPreservation(t *testing.T) {
	old := path
	path = filepath.Join(t.TempDir(), "evidence.jsonl")
	defer func() { path = old }()
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	Scope("numbers", func(emit Emit) {
		emit("valid", map[string]any{"value": json.Number("42")})
		emit("invalid", map[string]any{"value": json.Number("")})
	})
	records := readRecords(t, path)
	if len(records) != 3 {
		t.Fatalf("invalid event emitted: %#v", records)
	}
	if got := records[1]["data"].(map[string]any)["value"]; got != float64(42) {
		t.Fatalf("number changed type/value: %#v", got)
	}
	if records[2]["complete"] != false {
		t.Fatalf("scope not incomplete: %#v", records[2])
	}
	for _, value := range []json.Number{"NaN", "true", "01"} {
		if validJSON(reflect.ValueOf(value), make(map[visit]bool)) {
			t.Fatalf("invalid number accepted: %q", value)
		}
	}
}
