package analysis

import "github.com/xiaocang/tract/checker"

// ObserveIn marks the dependencies a run actually read.
//
// It only ever turns Origin from static into observed: a dependency the contract
// declares and the run did not touch stays static, which is the whole point of
// having two values. Nothing here can drop a dependency, so a caller that ignores
// the result still sees the static set.
//
// reads must already belong to the check being marked. Attribution to one check is
// the caller's job because a dependency only means "this check needs it": a read
// made by another check says nothing about this one.
func ObserveIn(deps []Dependency, reads []checker.ObservedRead) {
	if len(deps) == 0 || len(reads) == 0 {
		return
	}
	byEvent := make(map[string]bool, len(reads))
	byOrder := make(map[string]bool, len(reads))
	byField := make(map[string]bool, len(reads))
	byBarePath := make(map[string]bool, len(reads))
	for _, r := range reads {
		if r.Event == "" {
			// A bare dotted path names neither event nor field until the evidence
			// says which; it can only be matched against an unresolved dependency
			// that spells the same path.
			byBarePath[pathKey(r.Path)] = true
			continue
		}
		// Reading a field of an event is also reading that event, so a declared
		// event dependency is satisfied by any kind of read.
		byEvent[r.Event] = true
		if r.Kind == checker.ReadOrder {
			// Only a followed_by judgement satisfies an ordering dependency. A
			// field read of the same event does not: in a short-circuited
			// expression the ordering half may never have run.
			byOrder[r.Event] = true
		}
		if r.Kind == checker.ReadField {
			byField[fieldKey(r.Event, r.Path, r.Err)] = true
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
		case DepOrdering:
			if byOrder[d.Event] {
				d.Origin = OriginObserved
			}
		case DepField, DepFact:
			if byField[fieldKey(d.Event, d.Path, d.ErrObject)] {
				d.Origin = OriginObserved
			}
		case DepUnresolved:
			if byBarePath[pathKey(d.Path)] {
				d.Origin = OriginObserved
			}
		}
	}
}

func pathKey(path []string) string {
	k := ""
	for _, s := range path {
		k += "\x00" + s
	}
	return k
}

func fieldKey(event string, path []string, isErr bool) string {
	k := event
	if isErr {
		// The error object and the data object are different places: a contract
		// that reads both must not mark the other one used.
		k += "\x00err"
	}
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
	byCheck := make(map[string][]checker.ObservedRead, len(deps.Checks))
	for _, r := range reads {
		byCheck[r.Check] = append(byCheck[r.Check], r)
	}
	for i := range deps.Checks {
		ObserveIn(deps.Checks[i].Deps, byCheck[deps.Checks[i].ID])
	}
	// Facts and predicates are evaluated inside whichever check first needs them,
	// so they are marked from every read: their dependency is the contract's, not
	// one check's.
	ObserveIn(deps.Facts, reads)
	ObserveIn(deps.Predicates, reads)
	return deps, nil
}
