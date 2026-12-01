package spec

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Repair fixes defects in Hologram's published document that stop a strict
// OpenAPI 3.0 parser from loading it, and returns a note for each one. The
// committed api/openapi.json keeps the defects (it is only reformatted);
// repairs happen in memory, so the drift check still sees what Hologram
// actually serves.
//
// Each repair is narrow and reported, so a fix upstream simply makes its note
// disappear.
func Repair(raw []byte) ([]byte, []string, error) {
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, nil, err
	}
	var notes []string
	walk(doc, "", func(path string, obj map[string]any) {
		// "items": [] (or a list of schemas) is JSON Schema tuple syntax,
		// which OpenAPI 3.0 does not allow. Treat it as an untyped array.
		if items, ok := obj["items"].([]any); ok {
			if len(items) > 0 {
				obj["items"] = items[0]
			} else {
				obj["items"] = map[string]any{}
			}
			notes = append(notes, fmt.Sprintf("%s: \"items\" is a list, which OpenAPI 3.0 does not allow", path))
		}
	})
	out, err := json.Marshal(doc)
	return out, notes, err
}

func walk(v any, path string, visit func(string, map[string]any)) {
	switch t := v.(type) {
	case map[string]any:
		visit(path, t)
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			walk(t[k], path+"/"+strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1"), visit)
		}
	case []any:
		for i, item := range t {
			walk(item, fmt.Sprintf("%s/%d", path, i), visit)
		}
	}
}
