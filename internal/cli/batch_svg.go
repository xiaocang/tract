package cli

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/xiaocang/tract/internal/batch"
	"github.com/xiaocang/tract/internal/dialect"
	"github.com/xiaocang/tract/internal/graph"
)

type svgManifestEntry struct {
	Contract string `json:"contract"`
	Evidence string `json:"evidence"`
	SVG      string `json:"svg"`
}
type svgPlan struct {
	entry svgManifestEntry
	input graph.Input
}

// planBatchSVG performs all name and input guards before any output is written.
func planBatchSVG(dir string, results []batch.ContractResult, dialects []*dialect.Dialect, inputs []string) ([]svgPlan, string, error) {
	manifest := filepath.Join(dir, "manifest.json")
	targets := map[string]bool{}
	var targetFiles []os.FileInfo
	plans := []svgPlan{}
	check := func(path string) error {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		if targets[absolute] {
			return fmt.Errorf("duplicate output path %q", path)
		}
		targets[absolute] = true
		if err := checkOutputGuard(path, inputs); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if fi, err := os.Stat(path); err == nil {
			if fi.IsDir() {
				return fmt.Errorf("output %q is a directory", path)
			}
			for _, prior := range targetFiles {
				if os.SameFile(fi, prior) {
					return fmt.Errorf("output %q aliases another output", path)
				}
			}
			targetFiles = append(targetFiles, fi)
		} else if !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := check(manifest); err != nil {
		return nil, "", err
	}
	for i, result := range results {
		for _, item := range result.Evidence {
			if !item.Matched {
				continue
			}
			cp, err := filepath.Abs(result.Input.Path)
			if err != nil {
				return nil, "", err
			}
			cp, err = filepath.EvalSymlinks(cp)
			if err != nil {
				return nil, "", err
			}
			ep, err := filepath.Abs(item.Input.Path)
			if err != nil {
				return nil, "", err
			}
			ep, err = filepath.EvalSymlinks(ep)
			if err != nil {
				return nil, "", err
			}
			sum := sha256.Sum256([]byte(cp + "\x00" + ep))
			name := safeSVGName(filepath.Base(result.Input.Path)) + "--" + safeSVGName(filepath.Base(item.Input.Path)) + "--" + hex.EncodeToString(sum[:12]) + ".svg"
			path := filepath.Join(dir, name)
			if err := check(path); err != nil {
				return nil, "", err
			}
			sources := buildSources(item.Input.Evidence, parseAnchors(result.Input.Contract, dialects[i]))
			plans = append(plans, svgPlan{svgManifestEntry{result.Input.Path, item.Input.Path, path}, graph.Input{Path: item.Input.Path, Evidence: item.Input.Evidence, Report: item.Report, Contract: result.Input.Contract, Sources: sources}})
		}
	}
	return plans, manifest, nil
}
func safeSVGName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
		if b.Len() >= 48 {
			break
		}
	}
	s := strings.Trim(b.String(), ".")
	if s == "" {
		return "input"
	}
	return s
}
func writeAtomic(path string, data []byte, prior *os.FileMode) (err error) {
	if prior == nil {
		if info, statErr := os.Stat(path); statErr == nil {
			mode := info.Mode().Perm()
			prior = &mode
		} else if !os.IsNotExist(statErr) {
			return statErr
		}
	}
	var f *os.File
	for i := 0; i < 100; i++ {
		var nonce [16]byte
		if _, err = rand.Read(nonce[:]); err != nil {
			return err
		}
		temp := filepath.Join(filepath.Dir(path), ".tract-"+hex.EncodeToString(nonce[:]))
		f, err = os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		break
	}
	if f == nil {
		return fmt.Errorf("cannot create temporary output")
	}
	defer os.Remove(f.Name())
	if prior != nil {
		err = f.Chmod(*prior)
	}
	if err == nil {
		_, err = f.Write(data)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func writeBatchSVG(dir string, plans []svgPlan, manifest string) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	var manifestMode *os.FileMode
	if info, err := os.Stat(manifest); err == nil {
		mode := info.Mode().Perm()
		manifestMode = &mode
	} else if !os.IsNotExist(err) {
		return err
	}
	// Do not leave an earlier manifest claiming that an interrupted run completed.
	if err := os.Remove(manifest); err != nil && !os.IsNotExist(err) {
		return err
	}
	entries := make([]svgManifestEntry, 0, len(plans))
	for _, p := range plans {
		data, err := graph.Render([]graph.Input{p.input}, graph.ViewEvents)
		if err != nil {
			return err
		}
		if err := writeAtomic(p.entry.SVG, data, nil); err != nil {
			return err
		}
		entries = append(entries, p.entry)
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeAtomic(manifest, data, manifestMode)
}
