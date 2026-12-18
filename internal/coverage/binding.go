package coverage

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/xiaocang/tract/internal/lint"
	"gopkg.in/yaml.v3"
)

type Reference struct {
	Contract string `json:"contract"`
	File     string `json:"file"`
	ID       string `json:"id"`
}

func identity(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(absolute)
}

// ContractBehaviorReferences decodes the exact effective behavior_ref list
// used by coverage, including YAML merges. Target paths are not read here.
func ContractBehaviorReferences(contract string) ([]string, error) {
	data, err := os.ReadFile(contract)
	if err != nil {
		return nil, fmt.Errorf("contract %s: %w", contract, err)
	}
	var metadata struct {
		BehaviorRef []string `yaml:"behavior_ref"`
	}
	if err := yaml.Unmarshal(data, &metadata); err != nil {
		return nil, fmt.Errorf("contract %s: %w", contract, err)
	}
	return metadata.BehaviorRef, nil
}

// BehaviorReferencePath resolves the contract-relative path but leaves its
// symlinks intact so callers can inspect the same path coverage will resolve.
func BehaviorReferencePath(contract, raw string) (string, string, error) {
	file, rule, _ := strings.Cut(raw, "#")
	file, rule = strings.TrimSpace(file), strings.TrimSpace(rule)
	if file == "" || rule == "" {
		return "", "", fmt.Errorf("contract %s: invalid behavior_ref %q", contract, raw)
	}
	if !filepath.IsAbs(file) {
		file = filepath.Join(filepath.Dir(contract), file)
	}
	return file, rule, nil
}

func LoadBindings(behaviorPaths, contractPaths []string) ([]Behavior, map[string][]Behavior, []Reference, error) {
	if len(behaviorPaths) == 0 {
		return nil, nil, nil, fmt.Errorf("at least one --behavior is required")
	}
	universe := map[Behavior]bool{}
	seenFiles := map[string]bool{}
	fileInfos := map[string]os.FileInfo{}
	var behaviors []Behavior
	loadBehavior := func(path string) ([]Behavior, error) {
		report, err := lint.File(path)
		if err != nil {
			return nil, err
		}
		if report.Errors() != 0 {
			for _, finding := range report.Findings {
				if finding.Severity == lint.Error {
					return nil, fmt.Errorf("%s", finding.String())
				}
			}
		}
		items := make([]Behavior, 0, len(report.IDs))
		for _, id := range report.IDs {
			items = append(items, Behavior{File: path, ID: id})
		}
		return items, nil
	}
	for _, path := range behaviorPaths {
		canonical, err := identity(path)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("behavior %s: %w", path, err)
		}
		if seenFiles[canonical] {
			return nil, nil, nil, fmt.Errorf("duplicate behavior %s", path)
		}
		info, err := os.Stat(canonical)
		if err != nil {
			return nil, nil, nil, err
		}
		for previous, previousInfo := range fileInfos {
			if os.SameFile(previousInfo, info) {
				return nil, nil, nil, fmt.Errorf("duplicate behavior %s and %s", path, previous)
			}
		}
		fileInfos[canonical] = info
		seenFiles[canonical] = true
		items, err := loadBehavior(canonical)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("behavior %s: %w", path, err)
		}
		for _, item := range items {
			universe[item] = true
			behaviors = append(behaviors, item)
		}
	}
	bindings := map[string][]Behavior{}
	var excluded []Reference
	cache := map[string]map[string]bool{}
	for _, contract := range contractPaths {
		references, err := ContractBehaviorReferences(contract)
		if err != nil {
			return nil, nil, nil, err
		}
		seen := map[Behavior]bool{}
		for _, raw := range references {
			path, rule, err := BehaviorReferencePath(contract, raw)
			if err != nil {
				return nil, nil, nil, err
			}
			canonical, err := identity(path)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("contract %s: behavior_ref %q: %w", contract, raw, err)
			}
			info, err := os.Stat(canonical)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("contract %s: behavior_ref %q: %w", contract, raw, err)
			}
			for previous, previousInfo := range fileInfos {
				if os.SameFile(previousInfo, info) {
					canonical = previous
					break
				}
			}
			if _, exists := fileInfos[canonical]; !exists {
				fileInfos[canonical] = info
			}
			ids, loaded := cache[canonical]
			if !loaded {
				items, err := loadBehavior(canonical)
				if err != nil {
					return nil, nil, nil, fmt.Errorf("contract %s: behavior_ref %q: %w", contract, raw, err)
				}
				ids = map[string]bool{}
				for _, item := range items {
					ids[item.ID] = true
				}
				cache[canonical] = ids
			}
			if !ids[rule] {
				return nil, nil, nil, fmt.Errorf("contract %s: behavior_ref %q: rule does not exist", contract, raw)
			}
			item := Behavior{File: canonical, ID: rule}
			if seen[item] {
				continue
			}
			seen[item] = true
			if universe[item] {
				bindings[contract] = append(bindings[contract], item)
			} else {
				excluded = append(excluded, Reference{Contract: contract, File: canonical, ID: rule})
			}
		}
	}
	sort.Slice(excluded, func(left, right int) bool {
		if excluded[left].Contract != excluded[right].Contract {
			return excluded[left].Contract < excluded[right].Contract
		}
		if excluded[left].File != excluded[right].File {
			return excluded[left].File < excluded[right].File
		}
		return excluded[left].ID < excluded[right].ID
	})
	return behaviors, bindings, excluded, nil
}
