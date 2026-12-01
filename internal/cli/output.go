package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/maxdubrinsky/hologramctl/internal/hologram"
)

// render writes a response as JSON or a table, optionally narrowed to a subset
// of fields. Non-JSON responses (billing statement CSVs) are written as-is.
func render(w io.Writer, opts *options, resp *hologram.Response) error {
	if resp.Text != nil {
		_, err := w.Write(resp.Text)
		return err
	}

	payload, order := project(resp.Data, opts.fields)
	if opts.envelope {
		env := map[string]any{"data": payload}
		for k, v := range resp.Extra {
			var val any
			if json.Unmarshal(v, &val) == nil {
				env[k] = val
			}
		}
		payload = env
	}

	switch opts.output {
	case "json":
		return writeJSON(w, payload)
	case "table":
		if opts.envelope {
			return writeJSON(w, payload)
		}
		return renderTable(w, order, payload)
	default:
		return fmt.Errorf("unknown output format %q (want json or table)", opts.output)
	}
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// project decodes the data and, when fields are given, keeps only those keys.
// It also returns the preferred column order: the requested fields, or the key
// order of the first record as it appeared in the JSON.
func project(data json.RawMessage, fields []string) (any, []string) {
	var payload any
	if len(data) > 0 {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		_ = dec.Decode(&payload)
	}

	order := fields
	if len(order) == 0 {
		order = keyOrder(data)
	}
	if len(fields) == 0 {
		return payload, order
	}

	switch v := payload.(type) {
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			out = append(out, pick(item, fields))
		}
		return out, order
	default:
		return pick(payload, fields), order
	}
}

// pick keeps the named fields. A dotted name reaches into nested objects, so
// --fields id,lastsession.active works on SIM records.
func pick(item any, fields []string) any {
	obj, ok := item.(map[string]any)
	if !ok {
		return item
	}
	out := make(map[string]any, len(fields))
	for _, f := range fields {
		if v, ok := lookup(obj, f); ok {
			out[f] = v
		}
	}
	return out
}

func lookup(obj map[string]any, path string) (any, bool) {
	if v, ok := obj[path]; ok {
		return v, true
	}
	head, rest, found := strings.Cut(path, ".")
	if !found {
		return nil, false
	}
	switch next := obj[head].(type) {
	case map[string]any:
		return lookup(next, rest)
	case []any:
		// SIMs carry their profiles as a list; reach into the first.
		if len(next) > 0 {
			if m, ok := next[0].(map[string]any); ok {
				return lookup(m, rest)
			}
		}
	}
	return nil, false
}

// keyOrder returns the keys of the first JSON object found in raw, in document
// order. Decoding into a map loses that order, and it is the only sensible
// column order for a table.
func keyOrder(raw []byte) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil
		}
		delim, ok := tok.(json.Delim)
		if !ok {
			continue
		}
		if delim == '{' {
			break
		}
		if delim == '[' {
			depth++
			if depth > 2 {
				return nil
			}
		}
	}

	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return keys
		}
		key, ok := tok.(string)
		if !ok {
			return keys
		}
		keys = append(keys, key)
		if err := skipValue(dec); err != nil {
			return keys
		}
	}
	return keys
}

func skipValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok || (delim != '{' && delim != '[') {
		return nil
	}
	for dec.More() {
		if err := skipValue(dec); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

func renderTable(w io.Writer, order []string, payload any) error {
	rows, ok := tabular(payload)
	if !ok {
		// Not a list of records; JSON is the only honest rendering.
		return writeJSON(w, payload)
	}
	if len(rows) == 0 {
		fmt.Fprintln(w, "(no results)")
		return nil
	}

	columns := columnsFor(rows, order)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(columns, "\t"))
	for _, row := range rows {
		cells := make([]string, len(columns))
		for i, c := range columns {
			cells[i] = cell(row[c])
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	return tw.Flush()
}

// tabular reports whether the payload is a list of records, accepting both
// JSON arrays and the id-keyed objects some endpoints return.
func tabular(payload any) ([]map[string]any, bool) {
	var items []any
	switch v := payload.(type) {
	case []any:
		items = v
	case map[string]any:
		if len(v) == 0 {
			return nil, false
		}
		for _, k := range sortedKeys(v) {
			items = append(items, v[k])
		}
	default:
		return nil, false
	}

	rows := make([]map[string]any, 0, len(items))
	for _, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		rows = append(rows, obj)
	}
	return rows, true
}

func columnsFor(rows []map[string]any, order []string) []string {
	present := map[string]bool{}
	for _, row := range rows {
		for k := range row {
			present[k] = true
		}
	}

	var columns []string
	seen := map[string]bool{}
	for _, k := range order {
		if present[k] && !seen[k] {
			columns, seen[k] = append(columns, k), true
		}
	}

	var rest []string
	for k := range present {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	return append(columns, rest...)
}

func cell(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return strings.Join(strings.Fields(t), " ")
	case json.Number:
		return t.String()
	case bool:
		return fmt.Sprintf("%t", t)
	default:
		b, err := json.Marshal(t)
		if err != nil {
			return fmt.Sprint(t)
		}
		return string(b)
	}
}
