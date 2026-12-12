package analysis

import (
	"os"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/internal/dialect"
)

// LoadContractFile reads a contract the way `tract check` does: desugar dialect
// sugar first when the file declares a dialect, then hand the result to the
// strict parser. dialectDir plays the part of --dialect-dir and may be empty.
//
// This exists so callers outside the CLI can analyse a contract without
// re-implementing the load pipeline. A second copy of that pipeline is how gate
// C's coverage would quietly diverge from what the CLI actually parses, so the
// CLI and this function are compared directly in internal/cli's tests.
func LoadContractFile(path, dialectDir string) (*checker.Contract, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	needs, err := dialect.HasDialectMeta(data)
	if err != nil {
		return nil, err
	}
	if !needs {
		return checker.ParseContract(data)
	}
	set, err := dialect.Load(dialectDir)
	if err != nil {
		return nil, err
	}
	expanded, lines, err := checker.ExpandInvariantGroups(data)
	if err != nil {
		return nil, err
	}
	result, err := dialect.Desugar(expanded, set)
	if err != nil {
		return nil, checker.RemapContractLines(err, lines)
	}
	return checker.ParseContract(result.Data)
}
