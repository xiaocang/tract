package tract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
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
func Scope(name string, fn func(Emit)) {
	if path == "" {
		fn(func(string, map[string]any) {})
		return
	}
	id, n, lock, returned, ok := nextID(), 1, sync.Mutex{}, false, true
	write(map[string]any{"type": "event", "id": id, "trace_id": id, "scope_id": id, "seq": n, "name": name, "kind": "scope", "src": source(1)})
	defer func() {
		panicValue := recover()
		lock.Lock()
		defer lock.Unlock()
		write(map[string]any{"type": "close", "trace_id": id, "scope_id": id, "complete": returned && ok && panicValue == nil, "pending_async": 0})
		if panicValue != nil {
			panic(panicValue)
		}
	}()
	fn(func(event string, data map[string]any) {
		lock.Lock()
		defer lock.Unlock()
		n++
		ok = write(map[string]any{"type": "event", "id": nextID(), "trace_id": id, "scope_id": id, "seq": n, "name": event, "kind": "emit", "data": data, "src": source(1)}) && ok
	})
	returned = true
}

type Emit func(string, map[string]any)

func source(skip int) map[string]any {
	pc, file, line, ok := runtime.Caller(skip + 1)
	if !ok {
		return map[string]any{}
	}
	wd, _ := os.Getwd()
	file, err := filepath.Rel(wd, file)
	if err != nil {
		file = ""
	}
	return map[string]any{"file": strings.ReplaceAll(filepath.Clean(file), "\\", "/"), "line": line, "func": runtime.FuncForPC(pc).Name()}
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
	return json.NewEncoder(f).Encode(v) == nil
}
