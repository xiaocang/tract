package checker

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

func ExpandInvariantGroups(data []byte) ([]byte, map[int]int, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return data, nil, nil
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err != io.EOF {
		return data, nil, nil
	}
	if len(document.Content) == 0 || document.Content[0].Kind != yaml.MappingNode {
		return data, nil, nil
	}
	root := document.Content[0]
	changed := false
	groupedLines := map[*yaml.Node]int{}
	for index := 0; index+1 < len(root.Content); index += 2 {
		if root.Content[index].Value != "invariants" || root.Content[index+1].Kind != yaml.SequenceNode {
			continue
		}
		sequence := root.Content[index+1]
		var expanded []*yaml.Node
		for _, item := range sequence.Content {
			if item.Kind != yaml.MappingNode {
				expanded = append(expanded, item)
				continue
			}
			var condition, children *yaml.Node
			hasID := false
			for field := 0; field+1 < len(item.Content); field += 2 {
				switch item.Content[field].Value {
				case "when":
					condition = item.Content[field+1]
				case "rules":
					children = item.Content[field+1]
				case "id":
					hasID = true
				}
			}
			if children == nil {
				expanded = append(expanded, item)
				continue
			}
			if hasID && children.Kind == yaml.MappingNode {
				expanded = append(expanded, item)
				continue
			}
			changed = true
			if len(item.Content) != 4 || condition == nil {
				return nil, nil, fmt.Errorf("line %d: invariant group requires only when and rules", item.Line)
			}
			if condition.Kind != yaml.ScalarNode || condition.Tag != "!!str" || strings.TrimSpace(condition.Value) == "" {
				return nil, nil, fmt.Errorf("line %d: invariant group when must be a nonempty string", condition.Line)
			}
			if children.Kind != yaml.SequenceNode || len(children.Content) == 0 {
				return nil, nil, fmt.Errorf("line %d: invariant group rules must be a nonempty sequence", children.Line)
			}
			for _, child := range children.Content {
				if child.Kind != yaml.MappingNode {
					return nil, nil, fmt.Errorf("line %d: grouped invariant must be a mapping", child.Line)
				}
				hasID := false
				hasWhen := false
				for field := 0; field+1 < len(child.Content); field += 2 {
					switch child.Content[field].Value {
					case "id":
						hasID = true
					case "when":
						hasWhen = true
					case "rules":
						return nil, nil, fmt.Errorf("line %d: nested invariant groups are not allowed", child.Line)
					}
				}
				if hasWhen {
					return nil, nil, fmt.Errorf("line %d: grouped invariant must not declare when", child.Line)
				}
				if !hasID {
					return nil, nil, fmt.Errorf("line %d: grouped invariant requires id", child.Line)
				}
				var markGrouped func(*yaml.Node)
				markGrouped = func(node *yaml.Node) {
					groupedLines[node] = child.Line
					for _, descendant := range node.Content {
						markGrouped(descendant)
					}
				}
				markGrouped(child)
				child.Content = append(child.Content,
					&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "when", Line: child.Line},
					&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: condition.Value, Line: child.Line})
				expanded = append(expanded, child)
			}
		}
		sequence.Content = expanded
	}
	if !changed {
		return data, nil, nil
	}
	var output bytes.Buffer
	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(2)
	if err := encoder.Encode(&document); err != nil {
		return nil, nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, nil, err
	}
	var encoded yaml.Node
	if err := yaml.Unmarshal(output.Bytes(), &encoded); err != nil {
		return nil, nil, err
	}
	lines := map[int]int{}
	var mapLines func(*yaml.Node, *yaml.Node)
	mapLines = func(original, generated *yaml.Node) {
		if original.Line > 0 && generated.Line > 0 {
			line := original.Line
			if groupedLine, ok := groupedLines[original]; ok {
				line = groupedLine
			}
			lines[generated.Line] = line
		}
		if len(original.Content) != len(generated.Content) {
			return
		}
		for index := range original.Content {
			mapLines(original.Content[index], generated.Content[index])
		}
	}
	mapLines(&document, &encoded)
	return output.Bytes(), lines, nil
}

var contractLinePattern = regexp.MustCompile(`\bline ([0-9]+)`)

func RemapContractLines(err error, lines map[int]int) error {
	if err == nil || len(lines) == 0 {
		return err
	}
	message := contractLinePattern.ReplaceAllStringFunc(err.Error(), func(match string) string {
		number, _ := strconv.Atoi(strings.TrimPrefix(match, "line "))
		if original, ok := lines[number]; ok {
			return fmt.Sprintf("line %d", original)
		}
		return match
	})
	return fmt.Errorf("%s", message)
}
