package checker

import (
	"sort"
	"strconv"
)

// ReadKind says what the evaluator consulted. The kinds are not
// interchangeable: an ordering judgement (`followed_by`) is about events and is
// not satisfied by having read a field of one of them, which matters as soon as a
// check short-circuits and only one half of its expression ran.
type ReadKind string

const (
	// ReadField is a field (or the error object) of one event.
	ReadField ReadKind = "field"
	// ReadEvent is an event-level question: does it exist, how many are there.
	ReadEvent ReadKind = "event"
	// ReadOrder is a followed_by judgement about an event's occurrences.
	ReadOrder ReadKind = "order"
)

// ObservedRead is one value read that a judgement actually depended on.
//
// The probe exists so a caller can tell a dependency the contract declares
// ("static") from one this run really used ("observed"). It is a bypass: it
// records what the evaluator read and never feeds anything back into an answer.
type ObservedRead struct {
	// Kind is what was consulted; see ReadKind.
	Kind ReadKind `json:"kind,omitempty"`
	// Check is the rule or invariant whose evaluation made this read. Without it
	// the record would only say "this contract touched the event somewhere",
	// which is not enough to mark a single check's dependency as used.
	Check string `json:"check,omitempty"`
	// Scope is the subtree the read happened in.
	Scope string `json:"scope,omitempty"`
	// Event is the event the value came from. A read inside any(...) names the
	// bound occurrence's event, not an empty string: an unattributable read
	// cannot mark any dependency.
	Event string `json:"event,omitempty"`
	// Path is the field path that was read, relative to the data object.
	Path []string `json:"path,omitempty"`
	// Err is true when the read was of the event's error object rather than its
	// data, so a contract that reads both does not collapse them into one.
	Err bool `json:"err,omitempty"`
	// Found is false when the read failed, which is still worth knowing: a rule
	// that could not decide still looked there.
	Found       bool   `json:"found"`
	Attribution string `json:"attribution,omitempty"`
}

type probeSink struct {
	reads []ObservedRead
	seen  map[probeKey]bool
}

type probeKey struct {
	kind                ReadKind
	check, scope, event string
	path, attribution   string
	err, found          bool
}

func keyOf(r ObservedRead) probeKey {
	var path []byte
	for _, part := range r.Path {
		path = strconv.AppendQuote(path, part)
	}
	return probeKey{r.Kind, r.Check, r.Scope, r.Event, string(path), r.Attribution, r.Err, r.Found}
}

func (p *probeSink) add(r ObservedRead) {
	if p == nil {
		return
	}
	if p.seen == nil {
		p.seen = make(map[probeKey]bool, 8)
	}
	k := keyOf(r)
	if p.seen[k] {
		return
	}
	p.seen[k] = true
	r.Path = append([]string(nil), r.Path...)
	p.reads = append(p.reads, r)
}

// observed returns the reads in a stable order. Evaluation order depends on the
// contract's shape, not on map iteration, but sorting keeps the report
// reproducible even if an evaluator is added later that hoists a predicate.
func (p *probeSink) observed() []ObservedRead {
	if p == nil || len(p.reads) == 0 {
		return nil
	}
	out := append([]ObservedRead(nil), p.reads...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Check != out[j].Check {
			return out[i].Check < out[j].Check
		}
		if out[i].Scope != out[j].Scope {
			return out[i].Scope < out[j].Scope
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].Event != out[j].Event {
			return out[i].Event < out[j].Event
		}
		if out[i].Err != out[j].Err {
			return !out[i].Err
		}
		left, right := keyOf(out[i]), keyOf(out[j])
		if left.path != right.path {
			return left.path < right.path
		}
		if left.attribution != right.attribution {
			return left.attribution < right.attribution
		}
		return !left.found && right.found
	})
	return out
}

// observe records one read against the check and scope it happened in. A nil
// context or a nil sink is a no-op, so a run without a probe pays one check.
func (c *evalCtx) observe(kind ReadKind, event string, path []string, found, isErr bool) {
	if c == nil || c.probe == nil {
		return
	}
	c.probe.add(ObservedRead{
		Kind:  kind,
		Check: c.check,
		Scope: c.scopeID,
		Event: event,
		Path:  path,
		Err:   isErr,
		Found: found,
	})
}

func (c *evalCtx) observeBare(path []string, found bool, attribution string) {
	if c == nil || c.probe == nil {
		return
	}
	c.probe.add(ObservedRead{
		Kind: ReadField, Check: c.check, Scope: c.scopeID, Path: path,
		Found: found, Attribution: attribution,
	})
}
