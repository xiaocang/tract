package analysis

import "github.com/xiaocang/tract/checker"

// ObserveIn marks the dependencies a run actually read.
//
// It only ever turns Origin from static into observed: a dependency the contract
// declares and the run did not touch stays static, which is the whole point of
// having two values. Nothing here can drop a dependency, so a caller that ignores
// the result still sees the static set.
func ObserveIn(deps []Dependency, reads []checker.ObservedRead) {
	if len(deps) == 0 || len(reads) == 0 {
		return
	}
	byEvent := make(map[string]bool, len(reads))
	byField := make(map[string]bool, len(reads))
	for _, r := range reads {
		if r.Event == "" {
			// A bare path read has no event to attribute it to; leave it to the
			// unresolved dependencies rather than guess.
			continue
		}
		// Reading a field of an event is also reading that event, so a declared
		// event dependency is satisfied by either kind of read.
		byEvent[r.Event] = true
		if len(r.Path) > 0 {
			byField[fieldKey(r.Event, r.Path)] = true
		}
	}
	for i := range deps {
		d := &deps[i]
		if d.Origin == OriginObserved {
			continue
		}
		switch d.Kind {
		case DepEvent:
			if byEvent[d.Event] {
				d.Origin = OriginObserved
			}
		case DepField, DepFact:
			if byField[fieldKey(d.Event, d.Path)] {
				d.Origin = OriginObserved
			}
		case DepOrdering:
			// An ordering dependency is about events, not a field.
			if byEvent[d.Event] {
				d.Origin = OriginObserved
			}
		}
	}
}

func fieldKey(event string, path []string) string {
	k := event
	for _, s := range path {
		k += "\x00" + s
	}
	return k
}

// AnalyzeObserved is AnalyzeContract plus the fact that this run read some of
// those values.
//
// The dependency model itself does not change: every dependency the contract
// declares is still listed, and one the run did not touch keeps Origin static.
// That is what lets a caller show "declared but unused" instead of silently
// dropping it.
func AnalyzeObserved(c *checker.Contract, reads []checker.ObservedRead) (*ContractDeps, error) {
	deps, err := AnalyzeContract(c)
	if err != nil {
		return nil, err
	}
	if len(reads) == 0 {
		return deps, nil
	}
	for i := range deps.Checks {
		ObserveIn(deps.Checks[i].Deps, reads)
	}
	ObserveIn(deps.Facts, reads)
	ObserveIn(deps.Predicates, reads)
	return deps, nil
}
