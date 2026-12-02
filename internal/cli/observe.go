package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/internal/graph"
)

// stageObserver records the real internal pipeline of one tract run as
// tract-evidence/0.1, so tract can check its own behavior (see
// examples/self-check). Production code passes a nil observer: every method is
// nil-safe and does nothing, so Run keeps its stdout and exit-code contract
// with no extra flag and no extra work.
//
// Events are emitted from the real call sites, not rebuilt after the process
// ends, and each scope numbers its events with a strictly increasing seq.
type stageObserver struct {
	runID     string
	records   []map[string]any
	scope     *observedScope
	scopes    int
	events    int
	mutations map[string]bool
}

type observedScope struct {
	id     string
	trace  string
	seq    int64
	root   map[string]any
	events []map[string]any
}

// Mutation names. They exist only so tests can break the real pipeline on
// purpose and prove the self-check contracts notice; production never sets one.
const (
	mutateParseBeforeDesugar = "parseBeforeDesugar" // strict parse runs first and errors on sugar
	mutateParseThenDesugar   = "parseThenDesugar"   // both stages run, in the wrong order
	mutateSkipWrite          = "skipWrite"          // render succeeds but os.WriteFile never happens
	mutateIgnoreGuard        = "ignoreGuard"        // overwrite guard reports an error and carries on
	mutateTamperGraphData    = "tamperGraphData"    // rendered SVG's graph-data no longer matches the input
)

func newStageObserver(runID string, mutations ...string) *stageObserver {
	o := &stageObserver{runID: runID, mutations: map[string]bool{}}
	for _, name := range mutations {
		o.mutations[name] = true
	}
	return o
}

func (o *stageObserver) mutate(name string) bool {
	return o != nil && o.mutations[name]
}

// begin opens one scope for one subcommand invocation.
func (o *stageObserver) begin(name string, data map[string]any) {
	if o == nil {
		return
	}
	o.scopes++
	id := "scope_" + strconv.Itoa(o.scopes)
	o.scope = &observedScope{id: id, trace: "trace_" + strconv.Itoa(o.scopes), seq: 1}
	o.scope.root = map[string]any{
		"type": "event", "id": id, "trace_id": o.scope.trace, "scope_id": id,
		"seq": 1, "name": name, "kind": "scope",
	}
	if data == nil {
		data = map[string]any{}
	}
	o.scope.root["data"] = data
}

// rootData adds one field to the open scope's root event.
func (o *stageObserver) rootData(key string, value any) {
	if o == nil || o.scope == nil {
		return
	}
	o.scope.root["data"].(map[string]any)[key] = value
}

// stage records one pipeline stage at its caller. A non-nil err is written as a
// non-empty err object, which is what on_error contracts trigger on.
func (o *stageObserver) stage(name string, data map[string]any, err error) {
	if o == nil || o.scope == nil {
		return
	}
	o.emit(name, data, err, 2)
}

func (o *stageObserver) emit(name string, data map[string]any, err error, skip int) {
	o.events++
	o.scope.seq++
	event := map[string]any{
		"type": "event", "id": "event_" + strconv.Itoa(o.events), "parent_id": o.scope.id,
		"trace_id": o.scope.trace, "scope_id": o.scope.id, "seq": o.scope.seq,
		"name": name, "kind": "emit",
	}
	if data != nil {
		event["data"] = data
	}
	if err != nil {
		event["err"] = map[string]any{"message": redact(err.Error())}
	}
	if src := callerSource(name, skip+1); src != nil {
		event["src"] = src
	}
	o.scope.events = append(o.scope.events, event)
}

// end emits the closing tract.exit and flushes the scope as one complete scope.
func (o *stageObserver) end(code int) {
	if o == nil || o.scope == nil {
		return
	}
	o.emit("tract.exit", map[string]any{"code": code}, nil, 1)
	o.records = append(o.records, o.scope.root)
	o.records = append(o.records, o.scope.events...)
	o.records = append(o.records, map[string]any{
		"type": "close", "trace_id": o.scope.trace, "scope_id": o.scope.id,
		"complete": true, "pending_async": 0,
	})
	o.scope = nil
}

// Evidence renders every flushed scope as one JSON Lines session.
func (o *stageObserver) Evidence() ([]byte, error) {
	var out bytes.Buffer
	lines := append([]map[string]any{{
		"type": "meta", "spec": "tract-evidence/0.1", "run_id": o.runID, "sdk": "tract-self/0.1", "ts": 0,
	}}, o.records...)
	for _, line := range lines {
		data, err := json.Marshal(line)
		if err != nil {
			return nil, err
		}
		out.Write(data)
		out.WriteByte('\n')
	}
	return out.Bytes(), nil
}

// Stages whose source is left to contract anchors or left out entirely, so a
// session mixes a full native src, a partial file-only src and no src at all.
var (
	anchoredStages  = map[string]bool{"tract.dialect.load": true, "tract.dialect.desugar": true, "tract.contract.parse": true, "tract.verdict.summary": true, "tract.graph.write": true}
	fileOnlyStages  = map[string]bool{"tract.evidence.load": true, "tract.evidence.snapshot": true}
	unlocatedStages = map[string]bool{"tract.args.parse": true, "tract.exit": true}
)

const (
	modulePrefix   = "github.com/xiaocang/tract/"
	maxStackFrames = 16
)

var closureSuffix = regexp.MustCompile(`(\.func\d+(\.\d+)*|-fm)+$`)

func callerSource(stage string, skip int) map[string]any {
	if anchoredStages[stage] || unlocatedStages[stage] {
		return nil
	}
	pcs := make([]uintptr, 64)
	n := runtime.Callers(skip+1, pcs)
	if n == 0 {
		return nil
	}
	frames := runtime.CallersFrames(pcs[:n])
	first, more := frames.Next()
	rel := repoRelative(first.File)
	if rel == "" {
		return nil
	}
	src := map[string]any{"file": rel}
	if fileOnlyStages[stage] {
		return src
	}
	src["line"] = first.Line
	if first.Function != "" {
		src["func"] = readableFunc(first.Function)
	}
	if more {
		stack, truncated := collectCallerStack(frames, n == len(pcs), maxStackFrames)
		if len(stack) > 0 {
			src["stack"] = stack
		}
		if truncated {
			src["stack_truncated"] = true
		}
	}
	return src
}

// collectCallerStack records in-repository caller frames in innermost-first
// order up to limit, omitting runtime/stdlib frames outside the repo so
// self-check evidence never leaks machine paths.
func collectCallerStack(frames *runtime.Frames, bufferFull bool, limit int) ([]map[string]any, bool) {
	var stack []map[string]any
	truncated := false
	for {
		frame, more := frames.Next()
		if rel := repoRelative(frame.File); rel != "" {
			if len(stack) >= limit {
				truncated = true
				break
			}
			entry := map[string]any{"file": rel, "line": frame.Line}
			if frame.Function != "" {
				entry["func"] = readableFunc(frame.Function)
			}
			stack = append(stack, entry)
		}
		if !more {
			if bufferFull {
				truncated = true
			}
			break
		}
	}
	return stack, truncated
}

// repoRelative turns a compile-time absolute path into a repo-relative POSIX
// path. A path outside the repository is dropped so a machine path never lands
// in evidence.
func repoRelative(file string) string {
	_, self, _, ok := runtime.Caller(0)
	if !ok {
		return ""
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(self)))
	rel, err := filepath.Rel(root, file)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return ""
	}
	return filepath.ToSlash(rel)
}

// readableFunc strips the module and package path and any closure suffix:
// "github.com/xiaocang/tract/internal/cli.checkCommand" becomes "checkCommand".
func readableFunc(name string) string {
	name = strings.TrimPrefix(name, modulePrefix)
	if slash := strings.LastIndex(name, "/"); slash >= 0 {
		name = name[slash+1:]
	}
	if dot := strings.Index(name, "."); dot >= 0 {
		name = name[dot+1:]
	}
	return closureSuffix.ReplaceAllString(name, "")
}

var absolutePath = regexp.MustCompile(`(^|[\s"'(=:])((?:[A-Za-z]:)?[\\/][^\s"')]*)`)

// redact keeps one error line and replaces absolute paths, so evidence never
// carries a machine path or a user name.
func redact(message string) string {
	if line, _, found := strings.Cut(message, "\n"); found {
		message = line
	}
	return absolutePath.ReplaceAllString(message, "${1}<path>")
}

// snapshotFields summarizes records as the three top-level keys the
// overlay-preserves contract compares: a digest of the raw records, a digest of
// the top-level seq values, and the record count.
type snapshotRecord struct {
	file  int
	scope string
	seq   string
	json  string
}

func snapshotData(records []snapshotRecord) map[string]any {
	sort.SliceStable(records, func(i, j int) bool {
		a, b := records[i], records[j]
		if a.file != b.file {
			return a.file < b.file
		}
		if a.scope != b.scope {
			return a.scope < b.scope
		}
		if a.seq != b.seq {
			ai, _ := strconv.ParseInt(a.seq, 10, 64)
			bi, _ := strconv.ParseInt(b.seq, 10, 64)
			if ai != bi {
				return ai < bi
			}
		}
		return a.json < b.json
	})
	raw, seqs := sha256.New(), sha256.New()
	for _, record := range records {
		raw.Write([]byte(record.json))
		raw.Write([]byte{'\n'})
		seqs.Write([]byte(record.seq))
		seqs.Write([]byte{'\n'})
	}
	return map[string]any{
		"raw_records_sha256": hex.EncodeToString(raw.Sum(nil)),
		"top_seq_digest":     hex.EncodeToString(seqs.Sum(nil)),
		"record_count":       len(records),
	}
}

// inputSnapshot is the "before" side: computed from the loaded evidence's own
// raw records and int64 seq, one record per distinct event the graph shows.
func inputSnapshot(inputs [][]*checker.Subtree) map[string]any {
	var records []snapshotRecord
	for fileIndex, subtrees := range inputs {
		for _, scope := range subtrees {
			if scope == nil {
				continue
			}
			seen := map[string]bool{}
			add := func(event *checker.Event) {
				if event == nil || seen[event.ID] {
					return
				}
				seen[event.ID] = true
				raw := event.RawJSON
				if raw == "" {
					if data, err := json.Marshal(event); err == nil {
						raw = string(data)
					}
				}
				records = append(records, snapshotRecord{file: fileIndex, scope: scope.ScopeID, seq: strconv.FormatInt(event.Seq, 10), json: raw})
			}
			for _, event := range scope.Events {
				add(event)
			}
			add(scope.Root)
		}
	}
	return snapshotData(records)
}

// renderedSnapshot is the "after" side: it must be decoded from the SVG bytes
// graph.Render returned. Re-reading the input evidence here would hide a
// regression where rendering serializes a record or a seq wrongly.
func renderedSnapshot(svg []byte) (map[string]any, error) {
	decoded, err := graph.EventRecords(svg)
	if err != nil {
		return nil, err
	}
	if len(decoded) == 0 && !bytes.Contains(svg, []byte(`id="graph-data"`)) {
		return nil, errors.New("graph-data missing")
	}
	records := make([]snapshotRecord, 0, len(decoded))
	for _, record := range decoded {
		records = append(records, snapshotRecord{file: record.File, scope: record.Scope, seq: record.Seq, json: record.JSON})
	}
	return snapshotData(records), nil
}
