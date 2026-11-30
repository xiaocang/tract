package checker

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// LoadContract parses one *.tract.yaml file.
func LoadContract(path string) (*Contract, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseContract(b)
}

// ParseContract parses contract YAML from memory.
func ParseContract(b []byte) (*Contract, error) {
	var c Contract
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true) // an unknown key is a typo, not a no-op
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse contract: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err != nil {
			return nil, fmt.Errorf("parse contract: %w", err)
		}
		return nil, fmt.Errorf("parse contract: multiple YAML documents are not supported")
	}
	if _, err := prepareContract(&c); err != nil {
		return nil, err
	}
	return &c, nil
}

// UnmarshalYAML enforces strict invariant keys, rejects duplicate keys and
// merge keys, and rejects explicit null, blank scalar, or empty sequence values
// with the offending key name and source line.
func (inv *Invariant) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.AliasNode && n.Alias != nil {
		n = n.Alias
	}
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: invariant must be a YAML mapping", n.Line)
	}
	const (
		bitID uint32 = 1 << iota
		bitWhen
		bitRequires
		bitForbids
		bitPrecedes
		bitPreserve
		bitFrom
		bitTo
		bitCount
		bitBound
		bitOnError
		bitAsyncFrom
		bitTarget
		bitAssert
	)
	var seen uint32
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i]
		v := n.Content[i+1]
		if k.Kind != yaml.ScalarNode || (k.Tag != "" && k.Tag != "!!str") {
			return fmt.Errorf("line %d: unknown invariant key %q", k.Line, k.Value)
		}
		var bit uint32
		switch k.Value {
		case "id":
			bit = bitID
		case "when":
			bit = bitWhen
		case "requires":
			bit = bitRequires
		case "forbids":
			bit = bitForbids
		case "precedes":
			bit = bitPrecedes
		case "preserve":
			bit = bitPreserve
		case "from":
			bit = bitFrom
		case "to":
			bit = bitTo
		case "count":
			bit = bitCount
		case "bound":
			bit = bitBound
		case "on_error":
			bit = bitOnError
		case "async_from":
			bit = bitAsyncFrom
		case "target":
			bit = bitTarget
		case "assert":
			bit = bitAssert
		default:
			return fmt.Errorf("line %d: unknown invariant key %q", k.Line, k.Value)
		}
		if seen&bit != 0 {
			return fmt.Errorf("line %d: duplicate invariant key %q", k.Line, k.Value)
		}
		seen |= bit

		val := v
		if val.Kind == yaml.AliasNode && val.Alias != nil {
			val = val.Alias
		}
		if val.Kind == yaml.ScalarNode {
			if val.Tag == "!!null" {
				return fmt.Errorf("line %d: invariant field %q must not be null", val.Line, k.Value)
			}
			if strings.TrimSpace(val.Value) == "" {
				return fmt.Errorf("line %d: invariant field %q must not be blank", val.Line, k.Value)
			}
		} else if val.Kind == yaml.SequenceNode {
			if len(val.Content) == 0 {
				return fmt.Errorf("line %d: invariant field %q must not be empty", val.Line, k.Value)
			}
			for _, elem := range val.Content {
				ev := elem
				if ev.Kind == yaml.AliasNode && ev.Alias != nil {
					ev = ev.Alias
				}
				if ev.Kind == yaml.ScalarNode && (ev.Tag == "!!null" || strings.TrimSpace(ev.Value) == "") {
					return fmt.Errorf("line %d: invariant field %q must not contain null or blank items", ev.Line, k.Value)
				}
			}
		}
	}
	type invariantFields Invariant
	var decoded invariantFields
	if err := n.Decode(&decoded); err != nil {
		return err
	}
	*inv = Invariant(decoded)
	return nil
}
