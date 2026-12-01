// Package spec loads Hologram's OpenAPI document.
package spec

import (
	"fmt"

	"github.com/getkin/kin-openapi/openapi3"
)

// Load parses the document after repairing known upstream defects, returning
// a note for each repair made.
func Load(raw []byte) (*openapi3.T, []string, error) {
	fixed, notes, err := Repair(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("parsing spec: %w", err)
	}
	loader := openapi3.NewLoader()
	doc, err := loader.LoadFromData(fixed)
	if err != nil {
		return nil, notes, fmt.Errorf("parsing spec: %w", err)
	}
	return doc, notes, nil
}
