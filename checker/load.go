package checker

import (
	"bytes"
	"fmt"
	"io"
	"os"

	"gopkg.in/yaml.v3"
)

// LoadContract parses one *.tract.yaml file.
//
// This loader exists so the checker can be tested on its own. In the CLI it is
// expected to be replaced by the parser owned by the CLI side; the struct in
// types.go is the shared boundary and must stay stable.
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
	if err := validate(&c); err != nil {
		return nil, err
	}
	return &c, nil
}
