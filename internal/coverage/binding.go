package coverage

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/xiaocang/tract/internal/lint"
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
		data, err := os.ReadFile(contract)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("contract %s: %w", contract, err)
		}
		refs, err := lint.ParseReferences(contract, data)
		if err != nil {
			return nil, nil, nil, err
		}
		seen := map[Behavior]bool{}
		for _, ref := range refs {
			if ref.File == "" || ref.Rule == "" {
				return nil, nil, nil, fmt.Errorf("contract %s: invalid behavior_ref %q", contract, ref.Raw)
			}
			path := ref.File
			if !filepath.IsAbs(path) {
				path = filepath.Join(filepath.Dir(contract), path)
			}
			canonical, err := identity(path)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("contract %s: behavior_ref %q: %w", contract, ref.Raw, err)
			}
			info, err := os.Stat(canonical)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("contract %s: behavior_ref %q: %w", contract, ref.Raw, err)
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
					return nil, nil, nil, fmt.Errorf("contract %s: behavior_ref %q: %w", contract, ref.Raw, err)
				}
				ids = map[string]bool{}
				for _, item := range items {
					ids[item.ID] = true
				}
				cache[canonical] = ids
			}
			if !ids[ref.Rule] {
				return nil, nil, nil, fmt.Errorf("contract %s: behavior_ref %q: rule does not exist", contract, ref.Raw)
			}
			item := Behavior{File: canonical, ID: ref.Rule}
			if seen[item] {
				continue
			}
			seen[item] = true
			if universe[item] {
				bindings[contract] = append(bindings[contract], item)
			} else {
				excluded = append(excluded, Reference{Contract: contract, File: canonical, ID: ref.Rule})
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
