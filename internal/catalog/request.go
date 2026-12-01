package catalog

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// Request is an operation call resolved into its HTTP parts.
type Request struct {
	Method string
	// Path is relative to the API base URL, with path parameters substituted.
	Path  string
	Query url.Values
	// Body is the JSON request body, or nil when the operation takes none.
	Body map[string]any
}

// Build validates args against the operation's documented signature and
// resolves them into a request. Values may be native JSON values (from MCP) or
// strings (from CLI flags); strings are converted to the parameter's
// documented type, so --deviceids 1,2,3 becomes [1,2,3] in the body.
//
// Unknown parameters are rejected, so that a typo surfaces here rather than as
// a silently ignored filter on a live call.
func (o Operation) Build(args map[string]any) (*Request, error) {
	if err := o.check(args); err != nil {
		return nil, err
	}

	req := &Request{Method: o.Method, Path: o.Path, Query: url.Values{}}
	if o.HasBody() {
		req.Body = map[string]any{}
	}

	for _, name := range sortedKeys(args) {
		v := args[name]
		p, _ := o.Param(name)
		switch p.In {
		case InPath:
			s, err := scalarString(v)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			if strings.TrimSpace(s) == "" {
				return nil, fmt.Errorf("path parameter %s cannot be empty", name)
			}
			req.Path = strings.ReplaceAll(req.Path, "{"+name+"}", url.PathEscape(s))
		case InQuery:
			s, err := queryString(p, v)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			req.Query.Set(name, s)
		case InBody:
			val, err := Coerce(p, v)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			req.Body[name] = val
		}
	}

	if strings.Contains(req.Path, "{") {
		return nil, fmt.Errorf("%s: path %s still has unfilled parameters", o.Name, req.Path)
	}
	return req, nil
}

func (o Operation) check(args map[string]any) error {
	var unknown []string
	for k := range args {
		if _, ok := o.Param(k); !ok {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		known := make([]string, len(o.Params))
		for i, p := range o.Params {
			known[i] = p.Name
		}
		if len(known) == 0 {
			return fmt.Errorf("%s takes no parameters, got %s", o.Name, strings.Join(unknown, ", "))
		}
		return fmt.Errorf("unknown parameter(s) %s for %s; documented parameters: %s",
			strings.Join(unknown, ", "), o.Name, strings.Join(known, ", "))
	}

	var missing []string
	for _, p := range o.Params {
		if p.Required && empty(args[p.Name]) {
			missing = append(missing, p.Name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required parameter(s) %s for %s", strings.Join(missing, ", "), o.Name)
	}

	for _, set := range o.AnyOf {
		ok := false
		for _, name := range set {
			if !empty(args[name]) {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf("%s needs at least one of: %s", o.Name, strings.Join(set, ", "))
		}
	}

	for _, p := range o.Params {
		v, ok := args[p.Name]
		if !ok || len(p.Enum) == 0 {
			continue
		}
		s, err := scalarString(v)
		if err != nil {
			continue
		}
		if !contains(p.Enum, s) {
			return fmt.Errorf("%s must be one of %s, got %q", p.Name, strings.Join(p.Enum, ", "), s)
		}
	}
	return nil
}

// Coerce converts v to the parameter's documented JSON type. Native values of
// the right shape pass through; strings are parsed.
func Coerce(p Param, v any) (any, error) {
	s, isString := v.(string)
	if !isString {
		return coerceNative(p, v)
	}
	s = strings.TrimSpace(s)

	switch p.Type {
	case "integer":
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("want an integer, got %q", s)
		}
		return n, nil
	case "number":
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, fmt.Errorf("want a number, got %q", s)
		}
		return json.Number(s), checkFinite(f)
	case "boolean":
		b, err := parseBool(s)
		if err != nil {
			return nil, err
		}
		return b, nil
	case "array":
		if strings.HasPrefix(s, "[") {
			var out []any
			if err := json.Unmarshal([]byte(s), &out); err != nil {
				return nil, fmt.Errorf("invalid JSON array: %w", err)
			}
			return coerceItems(p, out)
		}
		if s == "" {
			return []any{}, nil
		}
		parts := strings.Split(s, ",")
		items := make([]any, len(parts))
		for i, part := range parts {
			items[i] = strings.TrimSpace(part)
		}
		return coerceItems(p, items)
	case "object", "":
		// Untyped or object parameters take JSON; a bare string that is not
		// JSON is sent as a string, which is what an untyped field usually
		// wants.
		var out any
		if err := json.Unmarshal([]byte(s), &out); err == nil {
			if _, isObj := out.(map[string]any); isObj || p.Type == "" {
				return out, nil
			}
		}
		if p.Type == "object" {
			return nil, fmt.Errorf("want a JSON object, got %q", s)
		}
		return s, nil
	default:
		return s, nil
	}
}

func coerceNative(p Param, v any) (any, error) {
	switch p.Type {
	case "integer":
		switch n := v.(type) {
		case float64:
			if n != float64(int64(n)) {
				return nil, fmt.Errorf("want an integer, got %v", n)
			}
			return int64(n), nil
		case int, int64, json.Number:
			return n, nil
		}
		return nil, fmt.Errorf("want an integer, got %T", v)
	case "number":
		switch v.(type) {
		case float64, int, int64, json.Number:
			return v, nil
		}
		return nil, fmt.Errorf("want a number, got %T", v)
	case "boolean":
		switch b := v.(type) {
		case bool:
			return b, nil
		case float64:
			return b != 0, nil
		}
		return nil, fmt.Errorf("want a boolean, got %T", v)
	case "array":
		switch a := v.(type) {
		case []any:
			return coerceItems(p, a)
		case float64, int, int64, bool:
			// A single value where a list is expected: one device ID is a
			// list of one.
			return coerceItems(p, []any{a})
		}
		return nil, fmt.Errorf("want an array, got %T", v)
	}
	return v, nil
}

func coerceItems(p Param, items []any) ([]any, error) {
	if p.Items == "" {
		return items, nil
	}
	out := make([]any, len(items))
	for i, item := range items {
		v, err := Coerce(Param{Type: p.Items}, item)
		if err != nil {
			return nil, fmt.Errorf("item %d: %w", i, err)
		}
		out[i] = v
	}
	return out, nil
}

// queryString renders a query value. Booleans are normalised so that "yes",
// "1" and true all mean the same thing; lists become comma-separated, which is
// what the API's list filters (ids, states, tagids) expect.
func queryString(p Param, v any) (string, error) {
	if p.Type == "boolean" {
		var b bool
		switch t := v.(type) {
		case bool:
			b = t
		case string:
			parsed, err := parseBool(t)
			if err != nil {
				return "", err
			}
			b = parsed
		case float64:
			b = t != 0
		default:
			return "", fmt.Errorf("want a boolean, got %T", v)
		}
		if b {
			return "1", nil
		}
		return "0", nil
	}
	if list, ok := v.([]any); ok {
		parts := make([]string, len(list))
		for i, item := range list {
			s, err := scalarString(item)
			if err != nil {
				return "", err
			}
			parts[i] = s
		}
		return strings.Join(parts, ","), nil
	}
	if p.Type == "integer" {
		if s, ok := v.(string); ok {
			if _, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err != nil {
				return "", fmt.Errorf("want an integer, got %q", s)
			}
		}
	}
	return scalarString(v)
}

func scalarString(v any) (string, error) {
	switch t := v.(type) {
	case string:
		return t, nil
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), nil
	case int:
		return strconv.Itoa(t), nil
	case int64:
		return strconv.FormatInt(t, 10), nil
	case json.Number:
		return t.String(), nil
	case bool:
		return strconv.FormatBool(t), nil
	default:
		return "", fmt.Errorf("want a single value, got %T", v)
	}
}

func parseBool(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	}
	return false, fmt.Errorf("want a boolean, got %q", s)
}

func checkFinite(f float64) error {
	if f != f || f > 1e308 || f < -1e308 {
		return fmt.Errorf("number out of range")
	}
	return nil
}

func empty(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(t) == ""
	case []any:
		return len(t) == 0
	}
	return false
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
