package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/internal/batch"
)

func isBatchCheck(args []string) bool {
	for _, arg := range args {
		if arg == "--contract" || arg == "--evidence" {
			return true
		}
	}
	return false
}

type batchDocument struct {
	Contracts []batchContractDocument `json:"contracts"`
	Code      int                     `json:"code"`
}

type batchContractDocument struct {
	Contract    string                  `json:"contract"`
	ScopeAbsent bool                    `json:"scope_absent"`
	Evidence    []batchEvidenceDocument `json:"evidence"`
}

type batchEvidenceDocument struct {
	Path    string          `json:"path"`
	Matched bool            `json:"matched"`
	Report  *checker.Report `json:"report"`
}

func batchCheckCommand(args []string, output io.Writer, obs *stageObserver) (int, error) {
	var contractPaths, evidencePaths []string
	format, dialectDir := "text", ""
	opts := checker.Options{}
	for index := 0; index < len(args); index++ {
		switch args[index] {
		case "--contract", "--evidence", "--format", "--dialect-dir":
			flag := args[index]
			index++
			if index >= len(args) || args[index] == "" {
				return 3, fmt.Errorf("%s requires a value", flag)
			}
			switch flag {
			case "--contract":
				contractPaths = append(contractPaths, args[index])
			case "--evidence":
				evidencePaths = append(evidencePaths, args[index])
			case "--format":
				format = args[index]
			case "--dialect-dir":
				dialectDir = args[index]
			}
		case "--show-values":
			opts.ShowValues = true
		default:
			return 3, fmt.Errorf("unknown batch check argument %q", args[index])
		}
	}
	if len(contractPaths) == 0 || len(evidencePaths) == 0 {
		return 3, fmt.Errorf("batch check requires --contract and --evidence")
	}
	if format != "text" && format != "json" {
		return 3, fmt.Errorf("batch check format must be text or json")
	}
	contracts := make([]batch.ContractInput, 0, len(contractPaths))
	for _, path := range contractPaths {
		contract, _, err := loadContract(path, dialectDir, obs)
		if err != nil {
			return 3, fmt.Errorf("contract %s: %w", path, err)
		}
		contracts = append(contracts, batch.ContractInput{Path: path, Contract: contract})
	}
	evidence := make([]batch.EvidenceInput, 0, len(evidencePaths))
	for _, path := range evidencePaths {
		input, err := checker.LoadEvidence(path)
		if err != nil {
			return 3, fmt.Errorf("evidence %s: %w", path, err)
		}
		evidence = append(evidence, batch.EvidenceInput{Path: path, Evidence: input})
	}
	results, err := batch.Evaluate(contracts, evidence, opts)
	if err != nil {
		return 3, err
	}
	document := batchDocument{Contracts: make([]batchContractDocument, 0, len(results))}
	for _, result := range results {
		entry := batchContractDocument{Contract: result.Input.Path, ScopeAbsent: result.ScopeAbsent, Evidence: make([]batchEvidenceDocument, 0, len(result.Evidence))}
		if result.ScopeAbsent && document.Code == 0 {
			document.Code = 2
		}
		for _, item := range result.Evidence {
			entry.Evidence = append(entry.Evidence, batchEvidenceDocument{Path: item.Input.Path, Matched: item.Matched, Report: item.Report})
			if item.Matched {
				if item.Report.Code == 1 {
					document.Code = 1
				} else if item.Report.Code == 2 && document.Code == 0 {
					document.Code = 2
				}
			}
		}
		document.Contracts = append(document.Contracts, entry)
	}
	if format == "json" {
		err = json.NewEncoder(output).Encode(document)
	} else {
		var text bytes.Buffer
		for _, contract := range document.Contracts {
			fmt.Fprintf(&text, "contract %s\n", contract.Contract)
			if contract.ScopeAbsent {
				fmt.Fprintln(&text, "  target scope absent from all evidence")
			}
			for _, item := range contract.Evidence {
				fmt.Fprintf(&text, "  evidence %s (matched: %t)\n", item.Path, item.Matched)
				writeVerdicts(&text, item.Report)
			}
		}
		_, err = io.Copy(output, &text)
	}
	if err != nil {
		return 3, err
	}
	return document.Code, nil
}
