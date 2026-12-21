package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/xiaocang/tract/internal/coverage"
)

type refsDocument struct {
	Schema     string     `json:"schema"`
	References []refsItem `json:"references"`
}

type refsItem struct {
	Contract string `json:"contract"`
	Raw      string `json:"raw"`
	Path     string `json:"path"`
	Rule     string `json:"rule"`
}

// refsCommand reports the files each executable contract's behavior_ref
// entries resolve to. It uses the same YAML decoding (including merge keys)
// and contract-relative path resolution as coverage, and does not require the
// referenced file to exist: resolving is not validating.
func refsCommand(args []string, output io.Writer) (int, error) {
	if len(args) == 0 {
		return 3, fmt.Errorf("refs needs at least one executable contract\n%s", usage)
	}
	document := refsDocument{Schema: "tract-refs/0.1", References: []refsItem{}}
	for _, contract := range args {
		raws, err := coverage.ContractBehaviorReferences(contract)
		if err != nil {
			return 3, err
		}
		for _, raw := range raws {
			path, rule, err := coverage.BehaviorReferencePath(contract, raw)
			if err != nil {
				return 3, err
			}
			document.References = append(document.References, refsItem{
				Contract: contract,
				Raw:      raw,
				Path:     path,
				Rule:     rule,
			})
		}
	}
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(document); err != nil {
		return 3, err
	}
	return 0, nil
}
