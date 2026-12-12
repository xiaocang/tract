package checker

import "sort"

// ObservedRead is one value read that a judgement actually depended on.
//
// The probe exists so a caller can tell a dependency the contract declares
// ("static") from one this run really used ("observed"). It is a bypass: it
// records what the evaluator read and never feeds anything back into an answer.
type ObservedRead struct {
	// Event is the event the value was read from, or "" for a bare path that
	// does not name an event.
	Event string `json:"event,omitempty"`
	// Path is the field path that was read.
	Path []string `json:"path,omitempty"`
	// Found is false when the read failed, which is still worth knowing: a rule
	// that could not decide still looked there.
	Found bool `json:"found"`
}

type probeSink struct {
	reads []ObservedRead
	seen  map[string]bool
}

func keyOf(event string, path []string) string {
	k := event
	for _, s := range path {
		k += "\x00" + s
	}
	return k
}

// observe records one read. A nil receiver is a no-op, so every call site can
// stay a single line and a run without a probe pays one nil check.
func (p *probeSink) observe(event string, path []string, found bool) {
	if p == nil {
		return
	}
	k := keyOf(event, path)
	if p.seen == nil {
		p.seen = make(map[string]bool, 8)
	}
	if p.seen[k] {
		return
	}
	p.seen[k] = true
	p.reads = append(p.reads, ObservedRead{
		Event: event,
		Path:  append([]string(nil), path...),
		Found: found,
	})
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
		if out[i].Event != out[j].Event {
			return out[i].Event < out[j].Event
		}
		return keyOf("", out[i].Path) < keyOf("", out[j].Path)
	})
	return out
}
