// Command coverage-inputs discovers coverage's real behavior paths for the
// experimental OMP extension. Build it from the same revision as tract.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/xiaocang/tract/internal/coverage"
)

type paths []string

func (p *paths) String() string     { return fmt.Sprint([]string(*p)) }
func (p *paths) Set(s string) error { *p = append(*p, s); return nil }

type reference struct {
	Contract string `json:"contract"`
	Raw      string `json:"raw"`
	Path     string `json:"path"`
}

type document struct {
	Schema     string      `json:"schema"`
	Behaviors  []string    `json:"behaviors"`
	Contracts  []string    `json:"contracts"`
	References []reference `json:"references"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
}

func run() error {
	var behaviors, contracts paths
	flag.Var(&behaviors, "behavior", "behavior file, may be repeated")
	flag.Var(&contracts, "contract", "executable contract, may be repeated")
	flag.Parse()
	if flag.NArg() != 0 || len(behaviors) == 0 || len(contracts) == 0 {
		return fmt.Errorf("one or more --behavior and --contract values are required")
	}
	// Use coverage itself to validate every selected and referenced behavior.
	if _, _, _, err := coverage.LoadBindings(behaviors, contracts); err != nil {
		return err
	}
	out := document{Schema: "tract-omp-coverage-inputs/1", Behaviors: behaviors, Contracts: contracts, References: []reference{}}
	for _, contract := range contracts {
		refs, err := coverage.ContractBehaviorReferences(contract)
		if err != nil {
			return err
		}
		for _, raw := range refs {
			path, _, err := coverage.BehaviorReferencePath(contract, raw)
			if err != nil {
				return err
			}
			out.References = append(out.References, reference{Contract: contract, Raw: raw, Path: path})
		}
	}
	return json.NewEncoder(os.Stdout).Encode(out)
}
