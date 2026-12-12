package cli

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/xiaocang/tract/internal/analysis"
)

// TestAnalysisLoaderMatchesCheckLoader keeps gate C honest.
//
// Gate C analyses every example contract by desugaring it the way `tract check`
// does. If that pipeline and the CLI's own loader drift apart, gate C keeps
// passing while covering less than it claims. Comparing the two products
// directly turns that drift into a test failure instead of a silent gap.
func TestAnalysisLoaderMatchesCheckLoader(t *testing.T) {
	cases := []struct {
		path       string
		dialectDir string
	}{
		{"../../examples/order.tract.yaml", ""},
		{"../../examples/self-check.tract.yaml", ""},
		{"../../examples/patterns/dialect-granularity/macro.tract.yaml", "../../examples/patterns/dialect-granularity/local"},
		{"../../examples/self-check/contracts/check-pipeline.tract.yaml", "../../examples/self-check/dialects"},
	}
	for _, tc := range cases {
		fromCLI, _, err := loadContract(tc.path, tc.dialectDir, nil)
		if err != nil {
			t.Fatalf("%s: cli loader: %v", tc.path, err)
		}
		fromAnalysis, err := analysis.LoadContractFile(tc.path, tc.dialectDir)
		if err != nil {
			t.Fatalf("%s: analysis loader: %v", tc.path, err)
		}
		if !reflect.DeepEqual(fromCLI, fromAnalysis) {
			t.Errorf("%s: the two contract loaders disagree; gate C is no longer measuring what tract check parses",
				filepath.Clean(tc.path))
		}
	}
}
