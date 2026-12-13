package batch

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/xiaocang/tract/checker"
)

type EvidenceInput struct {
	Path     string
	Evidence *checker.Evidence
}

type ContractInput struct {
	Path     string
	Contract *checker.Contract
}

type EvidenceResult struct {
	Input   EvidenceInput
	Report  *checker.Report
	Matched bool
}

type ContractResult struct {
	Input       ContractInput
	Evidence    []EvidenceResult
	ScopeAbsent bool
}

type scopeIdentity struct {
	runID   string
	scopeID string
}

type scopeSource struct {
	path    string
	traceID string
}

func Evaluate(contracts []ContractInput, evidence []EvidenceInput, opts checker.Options) ([]ContractResult, error) {
	if err := validateEvidence(evidence); err != nil {
		return nil, err
	}
	results := make([]ContractResult, 0, len(contracts))
	for _, contract := range contracts {
		if contract.Contract == nil {
			return nil, fmt.Errorf("contract %q is nil", contract.Path)
		}
		result := ContractResult{Input: contract, ScopeAbsent: true}
		for _, input := range evidence {
			matched := false
			for _, subtree := range input.Evidence.Subtrees {
				if subtree != nil && subtree.Root != nil && subtree.Root.Name == contract.Contract.Scope {
					matched = true
					break
				}
			}
			report, err := checker.CheckWithOptions(contract.Contract, input.Evidence, opts)
			if err != nil {
				return nil, fmt.Errorf("contract %q, evidence %q: %w", contract.Path, input.Path, err)
			}
			result.Evidence = append(result.Evidence, EvidenceResult{Input: input, Report: report, Matched: matched})
			if matched {
				result.ScopeAbsent = false
			}
		}
		results = append(results, result)
	}
	return results, nil
}

func validateEvidence(inputs []EvidenceInput) error {
	scopes := make(map[scopeIdentity]scopeSource)
	paths := make(map[string]string)
	var files []os.FileInfo
	var filePaths []string
	for _, input := range inputs {
		if input.Path == "" || input.Evidence == nil || input.Evidence.Meta == nil {
			return fmt.Errorf("evidence %q has no path or metadata", input.Path)
		}
		path, err := filepath.Abs(input.Path)
		if err != nil {
			return fmt.Errorf("evidence %q: %w", input.Path, err)
		}
		if previous, ok := paths[path]; ok {
			return fmt.Errorf("evidence %q repeats %q", input.Path, previous)
		}
		paths[path] = input.Path
		if info, err := os.Stat(input.Path); err == nil {
			for index, previous := range files {
				if os.SameFile(previous, info) {
					return fmt.Errorf("evidence %q repeats %q", input.Path, filePaths[index])
				}
			}
			files = append(files, info)
			filePaths = append(filePaths, input.Path)
		}
		for _, subtree := range input.Evidence.Subtrees {
			if subtree == nil {
				continue
			}
			key := scopeIdentity{runID: input.Evidence.Meta.RunID, scopeID: subtree.ScopeID}
			if previous, ok := scopes[key]; ok {
				return fmt.Errorf("run %q scope %q occurs in %q (trace %q) and %q (trace %q)", key.runID, key.scopeID, previous.path, previous.traceID, input.Path, subtree.TraceID)
			}
			scopes[key] = scopeSource{path: input.Path, traceID: subtree.TraceID}
		}
	}
	return nil
}
