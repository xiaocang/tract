package tract

import (
	"bytes"
	"encoding"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var path = os.Getenv("TRACT_EVIDENCE")
var mu sync.Mutex
var seq uint64

func init() {
	if path == "" {
		return
	}
	meta := map[string]any{"type": "meta", "spec": "tract-evidence/0.1", "run_id": time.Now().Format("20060102T150405.000000000"), "sdk": "tract-go/0.1", "ts": time.Now().UnixNano()}
	b, _ := json.Marshal(meta)
	_ = os.WriteFile(path, append(b, '\n'), 0600)
}

// Scope records a synchronous scope. It is AsyncScope for code that never spawns work.
func Scope(name string, fn func(Emit)) {
	scope(name, func(emit Emit, _ Spawn) { fn(emit) })
}

// AsyncScope records a scope that may launch work finishing after the body returns.
// The close record reports the work still outstanding, so a scope that leaves a
// spawn unfinished is never written as a reliable close.
func AsyncScope(name string, fn func(Emit, Spawn)) {
	scope(name, fn)
}

func scope(name string, fn func(Emit, Spawn)) {
	if path == "" {
		fn(func(string, map[string]any) {}, func(string) Spawned { return Spawned{Emit: func(string, map[string]any) {}, Finish: func() {}} })
		return
	}
	id, n, lock, returned, ok := nextID(), 1, sync.Mutex{}, false, true
	var failureType string
	var pending int
	closed := false
	src := source(2)
	if len(src) == 0 {
		// Without a trustworthy scope location, do not manufacture a scope.
		fn(func(string, map[string]any) {}, func(string) Spawned { return Spawned{Emit: func(string, map[string]any) {}, Finish: func() {}} })
		return
	}
	if !write(map[string]any{"type": "event", "id": id, "trace_id": id, "scope_id": id, "seq": n, "name": name, "kind": "scope", "src": src}) {
		ok = false
		failureType = "EvidenceWriteError"
	}
	emit := func(event string, data map[string]any) {
		lock.Lock()
		defer lock.Unlock()
		if closed {
			return
		}
		n++
		src := source(1)
		if len(src) == 0 {
			ok = false
			failureType = "SourceUnavailable"
			return
		}
		if !validJSON(reflect.ValueOf(data), make(map[visit]bool)) {
			ok = false
			failureType = "InvalidPayload"
			return
		}
		if !write(map[string]any{"type": "event", "id": nextID(), "trace_id": id, "scope_id": id, "seq": n, "name": event, "kind": "emit", "data": data, "src": src}) {
			ok = false
			failureType = "InvalidPayloadOrWriteError"
		}
	}
	spawn := func(spawnName string) Spawned {
		lock.Lock()
		defer lock.Unlock()
		if closed {
			return Spawned{Emit: func(string, map[string]any) {}, Finish: func() {}}
		}
		n++
		launch := nextID()
		src := source(1)
		if len(src) == 0 {
			ok = false
			failureType = "SourceUnavailable"
		} else if !write(map[string]any{"type": "event", "id": launch, "trace_id": id, "scope_id": id, "seq": n, "name": spawnName, "kind": "spawn", "src": src}) {
			ok = false
			failureType = "EvidenceWriteError"
		}
		pending++
		var once sync.Once
		return Spawned{
			ID: launch,
			// Events of the launched work carry parent_id so async_from can follow the link.
			Emit: func(event string, data map[string]any) {
				lock.Lock()
				defer lock.Unlock()
				if closed {
					return
				}
				n++
				src := source(1)
				if len(src) == 0 {
					ok = false
					failureType = "SourceUnavailable"
					return
				}
				if !validJSON(reflect.ValueOf(data), make(map[visit]bool)) {
					ok = false
					failureType = "InvalidPayload"
					return
				}
				if !write(map[string]any{"type": "event", "id": nextID(), "trace_id": id, "scope_id": id, "seq": n, "name": event, "kind": "emit", "parent_id": launch, "data": data, "src": src}) {
					ok = false
					failureType = "InvalidPayloadOrWriteError"
				}
			},
			Finish: func() {
				once.Do(func() {
					lock.Lock()
					defer lock.Unlock()
					if closed {
						return
					}
					pending--
				})
			},
		}
	}
	defer func() {
		panicValue := recover()
		lock.Lock()
		closed = true
		complete := returned && ok && panicValue == nil && pending == 0
		closeRecord := map[string]any{"type": "close", "trace_id": id, "scope_id": id, "complete": complete, "pending_async": pending}
		if panicValue != nil {
			failureType = safeTypeName(panicValue)
		}
		if !complete && failureType != "" {
			closeRecord["err"] = map[string]any{"type": failureType}
		}
		write(closeRecord)
		lock.Unlock()
		if panicValue != nil {
			panic(panicValue)
		}
	}()
	fn(emit, spawn)
	returned = true
}

// Emit records an event in the enclosing scope.
type Emit func(string, map[string]any)

// Spawn launches tracked work inside an AsyncScope.
type Spawn func(name string) Spawned

// Spawned is a recorded launch: Emit writes events that name it as their parent,
// and Finish releases the outstanding-work slot once the work is done.
type Spawned struct {
	ID     string
	Emit   Emit
	Finish func()
}

// findSourceRoot finds a checkout from the caller's source, independent of cwd.
func findSourceRoot(file string) string {
	root := filepath.Dir(file)
	for root != "" {
		if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
			return root
		}
		parent := filepath.Dir(root)
		if parent == root {
			return ""
		}
		root = parent
	}
	return ""
}

func source(skip int) map[string]any {
	pc, file, line, ok := runtime.Caller(skip + 1)
	if !ok {
		return map[string]any{}
	}
	root := os.Getenv("TRACT_SOURCE_ROOT")
	if root == "" {
		root = os.Getenv("TRACT_SRC_ROOT")
	}
	if root == "" {
		root = findSourceRoot(file)
	}
	if root == "" {
		return nil
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil || root == "" {
		return nil
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil
	}
	file, err = filepath.EvalSymlinks(file)
	if err != nil {
		return nil
	}
	file, err = filepath.Abs(file)
	if err != nil {
		return nil
	}
	info, err := os.Stat(file)
	if err != nil || info.IsDir() {
		return nil
	}
	rel, err := filepath.Rel(root, file)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil
	}
	// A literal backslash in a Unix filename cannot be represented safely as
	// a normalized protocol path.
	if strings.Contains(filepath.ToSlash(rel), "\\") {
		return nil
	}
	function := runtime.FuncForPC(pc)
	if function == nil {
		return nil
	}
	return map[string]any{"file": filepath.ToSlash(rel), "line": line, "func": function.Name()}
}
func nextID() string {
	mu.Lock()
	defer mu.Unlock()
	seq++
	return time.Now().Format("150405.000000000") + "-" + strconv.FormatUint(seq, 10)
}
func write(v any) bool {
	mu.Lock()
	defer mu.Unlock()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return false
	}
	defer f.Close()
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(v); err != nil {
		return false
	}
	_, err = f.Write(buf.Bytes())
	return err == nil
}

// validJSON accepts plain JSON-shaped data and refuses conversions performed by
// encoding/json (such as []byte to base64 and custom marshalers).
type visit struct {
	typ    reflect.Type
	ptr    uintptr
	length int
}

func validJSON(v reflect.Value, seen map[visit]bool) bool {
	if !v.IsValid() {
		return true
	}
	// encoding/json may invoke pointer-receiver marshalers on addressable
	// slice and array elements. Reject those too, before encoding can coerce them.
	if v.CanAddr() && v.Addr().CanInterface() {
		if _, custom := v.Addr().Interface().(json.Marshaler); custom {
			return false
		}
		if _, custom := v.Addr().Interface().(encoding.TextMarshaler); custom {
			return false
		}
	}
	if v.CanInterface() {
		// encoding/json silently converts an empty json.Number to 0. Reject
		// that conversion and any malformed numeric literal before writing.
		if number, ok := v.Interface().(json.Number); ok {
			encoded, err := json.Marshal(number)
			return err == nil && string(encoded) == string(number)
		}
		if _, custom := v.Interface().(json.Marshaler); custom {
			return false
		}
		if _, custom := v.Interface().(encoding.TextMarshaler); custom {
			return false
		}
	}
	switch v.Kind() {
	case reflect.Pointer:
		return v.IsNil()
	case reflect.Interface:
		if v.IsNil() {
			return true
		}
		return validJSON(v.Elem(), seen)
	case reflect.String:
		return utf8.ValidString(v.String())
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return true
	case reflect.Float32, reflect.Float64:
		return !math.IsNaN(v.Float()) && !math.IsInf(v.Float(), 0)
	case reflect.Map:
		if v.IsNil() {
			return true
		}
		if v.Type().Key().Kind() != reflect.String {
			return false
		}
		key := visit{typ: v.Type(), ptr: v.Pointer()}
		if seen[key] {
			return false
		}
		seen[key] = true
		defer delete(seen, key)
		iter := v.MapRange()
		for iter.Next() {
			if !validJSON(iter.Key(), seen) || !validJSON(iter.Value(), seen) {
				return false
			}
		}
		return true
	case reflect.Slice:
		if v.IsNil() {
			return true
		}
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return false
		}
		key := visit{typ: v.Type(), ptr: v.Pointer(), length: v.Len()}
		if seen[key] {
			return false
		}
		seen[key] = true
		defer delete(seen, key)
		for i := 0; i < v.Len(); i++ {
			if !validJSON(v.Index(i), seen) {
				return false
			}
		}
		return true
	case reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if !validJSON(v.Index(i), seen) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// safeTypeName never formats an error value or exposes fields of anonymous types.
func safeTypeName(value any) string {
	typ := reflect.TypeOf(value)
	seen := make(map[reflect.Type]bool)
	for typ != nil && typ.Kind() == reflect.Pointer {
		if seen[typ] {
			return "anonymous"
		}
		seen[typ] = true
		typ = typ.Elem()
	}
	if typ == nil || typ.Name() == "" || len(typ.Name()) > 128 {
		return "anonymous"
	}
	// Generic names may include anonymous struct fields and tags.
	if strings.Contains(typ.Name(), "[") {
		return "generic"
	}
	return typ.Name()
}
