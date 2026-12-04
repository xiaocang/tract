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
	var pending int
	closed := false
	write(map[string]any{"type": "event", "id": id, "trace_id": id, "scope_id": id, "seq": n, "name": name, "kind": "scope", "src": source(2)})
	emit := func(event string, data map[string]any) {
		lock.Lock()
		defer lock.Unlock()
		if closed {
			return
		}
		n++
		ok = write(map[string]any{"type": "event", "id": nextID(), "trace_id": id, "scope_id": id, "seq": n, "name": event, "kind": "emit", "data": data, "src": source(1)}) && ok
	}
	spawn := func(spawnName string) Spawned {
		lock.Lock()
		defer lock.Unlock()
		if closed {
			return Spawned{Emit: func(string, map[string]any) {}, Finish: func() {}}
		}
		n++
		launch := nextID()
		ok = write(map[string]any{"type": "event", "id": launch, "trace_id": id, "scope_id": id, "seq": n, "name": spawnName, "kind": "spawn", "src": source(1)}) && ok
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
				ok = write(map[string]any{"type": "event", "id": nextID(), "trace_id": id, "scope_id": id, "seq": n, "name": event, "kind": "emit", "parent_id": launch, "data": data, "src": source(1)}) && ok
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
		write(map[string]any{"type": "close", "trace_id": id, "scope_id": id, "complete": complete, "pending_async": pending})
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
