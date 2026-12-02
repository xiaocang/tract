package checker

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
)

// Evidence is one parsed tract-evidence/0.1 JSONL file.
type Evidence struct {
	Meta     *Meta
	Subtrees []*Subtree
}

// Meta is the session header record.
type Meta struct {
	Spec  string `json:"spec"`
	RunID string `json:"run_id"`
	SDK   string `json:"sdk"`
	TS    int64  `json:"ts"`

	// Degraded names events whose instrumentation never attached (the
	// zero-touch hook case). A verdict that depends on such an event cannot be
	// trusted, so it drops to INSUF instead of passing on incomplete evidence.
	Degraded []string `json:"degraded"`
}

// StackFrame is one caller frame inside Source.Stack.
type StackFrame struct {
	File string `json:"file,omitempty"`
	Line *int64 `json:"line,omitempty"`
	Func string `json:"func,omitempty"`
}

// Source is optional call-site and call-stack metadata for one event, produced
// by an SDK collector. It is display-only: contract evaluation retains its
// order and verdicts, and the default event graph retains its event-based fold
// keys and weights. The opt-in stack graph view groups caller locations for
// display. Line is a pointer so "omitted" and "line 0" stay distinguishable;
// both count as an unknown line when backfilling.
type Source struct {
	File           string       `json:"file,omitempty"`
	Line           *int64       `json:"line,omitempty"`
	Func           string       `json:"func,omitempty"`
	Stack          []StackFrame `json:"stack,omitempty"`
	StackTruncated bool         `json:"stack_truncated,omitempty"`
}

type discardJSON struct{}

func (*discardJSON) UnmarshalJSON([]byte) error { return nil }

// Event is one business fact inside a scope.
type Event struct {
	ID       string         `json:"id"`
	TraceID  string         `json:"trace_id"`
	ScopeID  string         `json:"scope_id"`
	ParentID string         `json:"parent_id"`
	Seq      int64          `json:"seq"`
	Name     string         `json:"name"`
	Kind     string         `json:"kind"` // scope | emit | spawn
	Data     map[string]any `json:"data"`
	Err      map[string]any `json:"err"`
	Src      *Source        `json:"src,omitempty"`

	// RawJSON keeps the original evidence line (compacted) so Inspect / Copy
	// JSON never lose unknown extra fields. It is empty for in-memory events.
	RawJSON string `json:"-"`
}

// Close is the scope-closure signal.
type Close struct {
	TraceID      string         `json:"trace_id"`
	ScopeID      string         `json:"scope_id"`
	Complete     bool           `json:"complete"`
	PendingAsync int            `json:"pending_async"`
	Err          map[string]any `json:"err"`

	// RawJSON keeps the original close line; see Event.RawJSON.
	RawJSON string `json:"-"`
}

// Subtree is every event sharing one scope_id, plus its close record.
type Subtree struct {
	ScopeID string
	TraceID string
	Root    *Event
	Events  []*Event
	Close   *Close
}

// Closed reports whether absence can be proven in this subtree: a close record
// exists, it completed, and no async child was still running.
func (s *Subtree) Closed() bool {
	return s.Close != nil && s.Close.Complete && s.Close.PendingAsync == 0
}

// closureProblem explains why absence cannot be proven, or "" when it can.
func (s *Subtree) closureProblem() string {
	switch {
	case s.Close == nil:
		return fmt.Sprintf("scope %s emitted %d events but has no close record", s.ScopeID, len(s.Events))
	case !s.Close.Complete:
		return fmt.Sprintf("scope %s closed with complete=false", s.ScopeID)
	case s.Close.PendingAsync > 0:
		return fmt.Sprintf("scope %s closed with %d async task(s) still pending", s.ScopeID, s.Close.PendingAsync)
	}
	return ""
}

// named returns the events in this subtree with the given name, in seq order.
func (s *Subtree) named(name string) []*Event {
	var out []*Event
	for _, e := range s.Events {
		if e.Name == name {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out
}

// LoadEvidence reads a tract-evidence JSONL file.
func LoadEvidence(path string) (*Evidence, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseEvidence(f)
}

// EvidenceSpec is the only evidence format this checker accepts.
const EvidenceSpec = "tract-evidence/0.1"

func parseEvidence(r io.Reader) (*Evidence, error) {
	ev := &Evidence{}
	byScope := map[string]*Subtree{}
	var order []string
	seenEventID := map[string]bool{}

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	lineNo := 0
	for sc.Scan() {
		line := trimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		lineNo++

		// Decode once into raw fields so required keys can be checked by
		// presence: a missing key and a zero value are different facts.
		var raw map[string]json.RawMessage
		if err := decodeUseNumber(line, &raw); err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo, err)
		}
		typ, err := rawField(raw, "type")
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo, err)
		}
		if lineNo == 1 && typ != "meta" {
			return nil, fmt.Errorf("line %d: the first record must be meta, found %q", lineNo, typ)
		}

		switch typ {
		case "meta":
			if ev.Meta != nil {
				return nil, fmt.Errorf("line %d: second meta record; a session must have exactly one", lineNo)
			}
			if err := requireFields(raw, lineNo, "meta", map[string]string{
				"spec": "string", "run_id": "string", "sdk": "string", "ts": "number",
			}); err != nil {
				return nil, err
			}
			var m Meta
			if err := decodeUseNumber(line, &m); err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNo, err)
			}
			if m.Spec != EvidenceSpec {
				return nil, fmt.Errorf("line %d: meta.spec is %q, this checker implements %q", lineNo, m.Spec, EvidenceSpec)
			}
			if m.RunID == "" {
				return nil, fmt.Errorf("line %d: meta.run_id is empty", lineNo)
			}
			ev.Meta = &m

		case "event":
			if err := requireFields(raw, lineNo, "event", map[string]string{
				"id": "string", "trace_id": "string", "scope_id": "string",
				"seq": "number", "name": "string", "kind": "string",
			}); err != nil {
				return nil, err
			}
			if err := optionalFields(raw, lineNo, "event", map[string]string{"parent_id": "string"}); err != nil {
				return nil, err
			}
			src, err := parseSource(raw, lineNo, "event")
			if err != nil {
				return nil, err
			}
			var e Event
			wire := struct {
				*Event
				Src discardJSON `json:"src"`
			}{Event: &e}
			if err := decodeUseNumber(line, &wire); err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNo, err)
			}
			e.Src = src
			e.RawJSON = compactRecord(line)
			if e.ID == "" {
				return nil, fmt.Errorf("line %d: event id is empty", lineNo)
			}
			switch e.Kind {
			case "scope", "emit", "spawn":
			default:
				return nil, fmt.Errorf("line %d: event %q has kind %q, want scope, emit or spawn", lineNo, e.ID, e.Kind)
			}
			if seenEventID[e.ID] {
				return nil, fmt.Errorf("line %d: duplicate event id %q; ids must be unique in a session", lineNo, e.ID)
			}
			seenEventID[e.ID] = true
			sub, ok := byScope[e.ScopeID]
			if !ok {
				sub = &Subtree{ScopeID: e.ScopeID, TraceID: e.TraceID}
				byScope[e.ScopeID] = sub
				order = append(order, e.ScopeID)
			} else if sub.TraceID != e.TraceID {
				return nil, fmt.Errorf("line %d: scope %q has conflicting trace_id %q (expected %q)", lineNo, e.ScopeID, e.TraceID, sub.TraceID)
			}
			ep := e
			sub.Events = append(sub.Events, &ep)
			if ep.Kind == "scope" && ep.ID == ep.ScopeID {
				sub.Root = &ep
			}

		case "close":
			if err := requireFields(raw, lineNo, "close", map[string]string{
				"trace_id": "string", "scope_id": "string",
				"complete": "bool", "pending_async": "number",
			}); err != nil {
				return nil, err
			}
			var c Close
			if err := decodeUseNumber(line, &c); err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNo, err)
			}
			if c.PendingAsync < 0 {
				return nil, fmt.Errorf("line %d: close.pending_async must be a non-negative integer", lineNo)
			}
			sub, ok := byScope[c.ScopeID]
			if !ok {
				sub = &Subtree{ScopeID: c.ScopeID, TraceID: c.TraceID}
				byScope[c.ScopeID] = sub
				order = append(order, c.ScopeID)
			} else if sub.TraceID != c.TraceID {
				return nil, fmt.Errorf("line %d: scope %q has conflicting trace_id %q (expected %q)", lineNo, c.ScopeID, c.TraceID, sub.TraceID)
			}
			if sub.Close != nil {
				// Two closure signals for one scope mean the evidence
				// contradicts itself. Picking either one - and last-wins in
				// particular - can turn an unfinished run into a clean PASS.
				return nil, fmt.Errorf("line %d: second close for scope %q (earlier closing signal already recorded)",
					lineNo, c.ScopeID)
			}
			cp := c
			cp.RawJSON = compactRecord(line)
			sub.Close = &cp

		default:
			return nil, fmt.Errorf("line %d: unknown record type %q", lineNo, typ)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if ev.Meta == nil {
		return nil, fmt.Errorf("evidence has no meta record")
	}
	for _, id := range order {
		sub := byScope[id]
		if len(sub.Events) > 0 && sub.Root == nil {
			// Events belong to a scope whose root event never appeared, so they
			// cannot be attributed to any contract. Reporting that as "scope
			// never appeared" would hide violations that are right there.
			return nil, fmt.Errorf("scope_id %q has %d event(s) but no scope event (kind=scope with id == scope_id)",
				id, len(sub.Events))
		}
		sort.Slice(sub.Events, func(i, j int) bool { return sub.Events[i].Seq < sub.Events[j].Seq })
		ev.Subtrees = append(ev.Subtrees, sub)
	}
	return ev, nil
}

// requireFields checks that each named field is present and of the right JSON
// type. A `null` is rejected even though it decodes to a zero value: in evidence
// a null means "this fact is unknown", and letting it become 0 or false is how
// unknowns get read as clean passes.
func requireFields(raw map[string]json.RawMessage, lineNo int, rec string, want map[string]string) error {
	for k, kind := range want {
		v, ok := raw[k]
		if !ok {
			return fmt.Errorf("line %d: %s missing required field %q", lineNo, rec, k)
		}
		if err := checkType(v, kind); err != nil {
			return fmt.Errorf("line %d: %s field %q %v", lineNo, rec, k, err)
		}
	}
	return nil
}

// optionalFields type-checks fields that may be absent (but not null).
func optionalFields(raw map[string]json.RawMessage, lineNo int, rec string, want map[string]string) error {
	for k, kind := range want {
		v, ok := raw[k]
		if !ok {
			continue
		}
		if err := checkType(v, kind); err != nil {
			return fmt.Errorf("line %d: %s field %q %v", lineNo, rec, k, err)
		}
	}
	return nil
}

func checkType(v json.RawMessage, kind string) error {
	b := bytes.TrimSpace(v)
	if bytes.Equal(b, []byte("null")) {
		return fmt.Errorf("must not be null")
	}
	if len(b) == 0 {
		return fmt.Errorf("is empty")
	}
	switch kind {
	case "string":
		if b[0] != '"' {
			return fmt.Errorf("must be a JSON string, got %s", string(b))
		}
	case "number":
		if b[0] != '-' && (b[0] < '0' || b[0] > '9') {
			return fmt.Errorf("must be a JSON number, got %s", string(b))
		}
	case "bool":
		if !bytes.Equal(b, []byte("true")) && !bytes.Equal(b, []byte("false")) {
			return fmt.Errorf("must be a JSON boolean, got %s", string(b))
		}
	case "object":
		if b[0] != '{' {
			return fmt.Errorf("must be a JSON object, got %s", string(b))
		}
	case "array":
		if b[0] != '[' {
			return fmt.Errorf("must be a JSON array, got %s", string(b))
		}
	}
	return nil
}

func rawField(raw map[string]json.RawMessage, key string) (string, error) {
	v, ok := raw[key]
	if !ok {
		return "", fmt.Errorf("missing required field %q", key)
	}
	var s string
	if err := json.Unmarshal(v, &s); err == nil {
		return s, nil
	}
	var n json.Number
	if err := json.Unmarshal(v, &n); err == nil {
		return n.String(), nil
	}
	return string(v), nil
}

// parseSource pre-checks the optional event.src object before struct decoding.
// Struct decoding would silently accept wrong JSON types (for example a string
// line), and evidence validation must reject those instead of reading them as
// zero values.
func parseSource(raw map[string]json.RawMessage, lineNo int, rec string) (*Source, error) {
	value, ok := raw["src"]
	if !ok {
		return nil, nil
	}
	body := bytes.TrimSpace(value)
	if bytes.Equal(body, []byte("null")) {
		return nil, nil
	}
	if err := checkType(body, "object"); err != nil {
		return nil, fmt.Errorf("line %d: %s field %q %v", lineNo, rec, "src", err)
	}
	var fields map[string]json.RawMessage
	if err := decodeUseNumber(body, &fields); err != nil {
		return nil, fmt.Errorf("line %d: %s field %q: %w", lineNo, rec, "src", err)
	}
	frame, err := parseSourceFrame(fields, lineNo, rec, "src")
	if err != nil {
		return nil, err
	}
	src := &Source{
		File: frame.File,
		Line: frame.Line,
		Func: frame.Func,
	}
	if field, ok := fields["stack"]; ok {
		trimmed := bytes.TrimSpace(field)
		if !bytes.Equal(trimmed, []byte("null")) {
			if err := checkType(trimmed, "array"); err != nil {
				return nil, fmt.Errorf("line %d: %s field %q %v", lineNo, rec, "src.stack", err)
			}
			var entries []json.RawMessage
			if err := decodeUseNumber(trimmed, &entries); err != nil {
				return nil, fmt.Errorf("line %d: %s field %q: %w", lineNo, rec, "src.stack", err)
			}
			if len(entries) > 0 {
				stack := make([]StackFrame, 0, len(entries))
				for i, entry := range entries {
					elemPath := fmt.Sprintf("src.stack[%d]", i)
					elemBody := bytes.TrimSpace(entry)
					if err := checkType(elemBody, "object"); err != nil {
						return nil, fmt.Errorf("line %d: %s field %q %v", lineNo, rec, elemPath, err)
					}
					var elemFields map[string]json.RawMessage
					if err := decodeUseNumber(elemBody, &elemFields); err != nil {
						return nil, fmt.Errorf("line %d: %s field %q: %w", lineNo, rec, elemPath, err)
					}
					caller, err := parseSourceFrame(elemFields, lineNo, rec, elemPath)
					if err != nil {
						return nil, err
					}
					stack = append(stack, caller)
				}
				src.Stack = stack
			}
		}
	}
	if field, ok := fields["stack_truncated"]; ok {
		trimmed := bytes.TrimSpace(field)
		if !bytes.Equal(trimmed, []byte("null")) {
			if err := checkType(trimmed, "bool"); err != nil {
				return nil, fmt.Errorf("line %d: %s field %q %v", lineNo, rec, "src.stack_truncated", err)
			}
			src.StackTruncated = bytes.Equal(trimmed, []byte("true"))
		}
	}
	return src, nil
}

func parseSourceFrame(fields map[string]json.RawMessage, lineNo int, rec, path string) (StackFrame, error) {
	var frame StackFrame
	for _, key := range []string{"file", "func"} {
		field, ok := fields[key]
		if !ok {
			continue
		}
		trimmed := bytes.TrimSpace(field)
		if bytes.Equal(trimmed, []byte("null")) {
			continue
		}
		if err := checkType(trimmed, "string"); err != nil {
			return StackFrame{}, fmt.Errorf("line %d: %s field %q %v", lineNo, rec, path+"."+key, err)
		}
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return StackFrame{}, fmt.Errorf("line %d: %s field %q: %w", lineNo, rec, path+"."+key, err)
		}
		if key == "file" {
			frame.File = text
		} else {
			frame.Func = text
		}
	}
	if field, ok := fields["line"]; ok {
		trimmed := bytes.TrimSpace(field)
		if !bytes.Equal(trimmed, []byte("null")) {
			line, err := parseSourceLine(trimmed)
			if err != nil {
				return StackFrame{}, fmt.Errorf("line %d: %s field %q %v", lineNo, rec, path+".line", err)
			}
			frame.Line = &line
		}
	}
	return frame, nil
}

// parseSourceLine accepts only a plain non-negative decimal int64, which rules
// out strings, floats, exponents, negatives and out-of-range values at once.
func parseSourceLine(field json.RawMessage) (int64, error) {
	value, err := strconv.ParseInt(string(field), 10, 64)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("must be a non-negative decimal integer, got %s", string(field))
	}
	return value, nil
}

// compactRecord keeps the original evidence line byte-for-byte apart from
// whitespace, so Inspect / Copy JSON can show fields the checker does not model.
func compactRecord(line []byte) string {
	var out bytes.Buffer
	if err := json.Compact(&out, line); err != nil {
		return string(line)
	}
	return out.String()
}

func decodeUseNumber(line []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err != nil {
			return err
		}
		return fmt.Errorf("multiple JSON values on one line")
	}
	return nil
}

func trimSpace(b []byte) []byte {
	i, j := 0, len(b)
	for i < j && (b[i] == ' ' || b[i] == '\t' || b[i] == '\r' || b[i] == '\n') {
		i++
	}
	for j > i && (b[j-1] == ' ' || b[j-1] == '\t' || b[j-1] == '\r' || b[j-1] == '\n') {
		j--
	}
	return b[i:j]
}
