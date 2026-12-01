// Package catalog describes the Hologram REST API surface: every operation, the
// group it belongs to, its HTTP method and path, its documented parameters, and
// whether calling it changes anything, costs money, or exposes a secret.
//
// The data is generated from Hologram's published OpenAPI document by
// cmd/gen-catalog and embedded here, so the CLI and the MCP server expose the
// same surface without either one hand-maintaining an endpoint list.
package catalog

import (
	_ "embed"
	"encoding/json"
	"sort"
	"strings"
)

//go:embed operations.json
var operationsJSON []byte

// Kind describes what an operation does to the account.
type Kind string

const (
	// KindRead only retrieves data.
	KindRead Kind = "read"
	// KindWrite creates or updates something.
	KindWrite Kind = "write"
	// KindDestructive deletes something or cannot be undone.
	KindDestructive Kind = "destructive"
)

// Location says where a parameter travels in the request.
type Location string

const (
	InPath  Location = "path"
	InQuery Location = "query"
	InBody  Location = "body"
)

// Param is a documented operation parameter. Body parameters are the top-level
// properties of the JSON request body.
type Param struct {
	Name     string   `json:"name"`
	In       Location `json:"in"`
	Type     string   `json:"type,omitempty"`
	Items    string   `json:"items,omitempty"`
	Desc     string   `json:"desc,omitempty"`
	Required bool     `json:"required,omitempty"`
	Enum     []string `json:"enum,omitempty"`
}

// Operation is a single Hologram API operation.
type Operation struct {
	// Name is the OpenAPI operationId, e.g. getDevices.
	Name   string `json:"name"`
	Group  string `json:"group"`
	Method string `json:"method"`
	Path   string `json:"path"`
	Kind   Kind   `json:"kind"`
	// Billable marks operations that spend money or start billing: activating
	// SIMs, changing plans, resuming SIMs, sending SMS and cloud messages.
	Billable bool `json:"billable,omitempty"`
	// Sensitive marks operations that read or rotate the API key itself. The
	// MCP server never runs them.
	Sensitive bool `json:"sensitive,omitempty"`
	// ByValue escalates Kind and Billable for particular parameter values.
	// Kind and Billable describe the least risky call; see Effective.
	ByValue    []ValueRule `json:"by_value,omitempty"`
	Deprecated bool        `json:"deprecated,omitempty"`
	Summary    string      `json:"summary,omitempty"`
	Desc       string      `json:"desc,omitempty"`
	// AnyOf lists body parameter sets of which at least one must be supplied,
	// e.g. usage limit updates need one of datathreshold, overagelimit or
	// smslimit.
	AnyOf    [][]string `json:"any_of,omitempty"`
	Params   []Param    `json:"params,omitempty"`
	Produces string     `json:"produces,omitempty"`
}

// ValueRule raises an operation's classification when a parameter has a
// given value: changeDeviceStateSingle is a write with state=pause, billable
// with state=live, and destructive with state=deactivate.
type ValueRule struct {
	Param    string `json:"param"`
	Value    string `json:"value"`
	Kind     Kind   `json:"kind"`
	Billable bool   `json:"billable,omitempty"`
}

// Effective returns the operation as classified for these arguments. Only
// values a rule names are trusted: a governed parameter that is missing, or
// has any other value, is treated as the most severe rule. That includes
// values the spec's enum lists, so a new state Hologram adds later is never
// mistaken for the mild case.
func (o Operation) Effective(args map[string]any) Operation {
	if len(o.ByValue) == 0 {
		return o
	}
	out := o
	governed := map[string]bool{}
	for _, r := range o.ByValue {
		governed[r.Param] = true
	}
	for param := range governed {
		got, _ := scalarString(args[param])
		got = strings.ToLower(strings.TrimSpace(got))
		matched := false
		for _, r := range o.ByValue {
			if r.Param == param && strings.ToLower(r.Value) == got {
				matched = true
				out = out.raise(r)
			}
		}
		if !matched {
			for _, r := range o.ByValue {
				if r.Param == param {
					out = out.raise(r)
				}
			}
		}
	}
	return out
}

// Escalates reports whether some parameter values make the call riskier than
// its base classification.
func (o Operation) Escalates() bool {
	for _, r := range o.ByValue {
		if severity(r.Kind) > severity(o.Kind) || (r.Billable && !o.Billable) {
			return true
		}
	}
	return false
}

func (o Operation) raise(r ValueRule) Operation {
	if severity(r.Kind) > severity(o.Kind) {
		o.Kind = r.Kind
	}
	o.Billable = o.Billable || r.Billable
	return o
}

func severity(k Kind) int {
	switch k {
	case KindRead:
		return 0
	case KindWrite:
		return 1
	default:
		return 2
	}
}

// ReadOnly reports whether the operation only retrieves data.
func (o Operation) ReadOnly() bool { return o.Kind == KindRead }

// Command is the CLI subcommand name, e.g. "get-devices".
func (o Operation) Command() string { return Kebab(o.Name) }

// Param returns the named parameter.
func (o Operation) Param(name string) (Param, bool) {
	for _, p := range o.Params {
		if p.Name == name {
			return p, true
		}
	}
	return Param{}, false
}

// Required returns the names of the operation's required parameters.
func (o Operation) Required() []string {
	var out []string
	for _, p := range o.Params {
		if p.Required {
			out = append(out, p.Name)
		}
	}
	return out
}

// HasBody reports whether the operation takes a JSON request body.
func (o Operation) HasBody() bool {
	for _, p := range o.Params {
		if p.In == InBody {
			return true
		}
	}
	return o.Method == "POST" || o.Method == "PUT" || o.Method == "PATCH"
}

var (
	operations []Operation
	byName     = map[string]Operation{}
	byLower    = map[string]string{}
	groups     []string
)

func init() {
	if err := json.Unmarshal(operationsJSON, &operations); err != nil {
		panic("catalog: embedded operations.json is invalid: " + err.Error())
	}
	seen := map[string]bool{}
	for _, o := range operations {
		byName[o.Name] = o
		byLower[strings.ToLower(o.Name)] = o.Name
		byLower[o.Command()] = o.Name
		if !seen[o.Group] {
			seen[o.Group] = true
			groups = append(groups, o.Group)
		}
	}
	sort.Strings(groups)
}

// All returns every catalogued operation, ordered by group then name.
func All() []Operation { return operations }

// Groups returns the sorted list of operation groups.
func Groups() []string { return groups }

// Lookup finds an operation by operationId, CLI command name, or any casing of
// either, so "getDevices", "getdevices" and "get-devices" all resolve.
func Lookup(name string) (Operation, bool) {
	if o, ok := byName[name]; ok {
		return o, true
	}
	if canonical, ok := byLower[strings.ToLower(name)]; ok {
		return byName[canonical], true
	}
	return Operation{}, false
}

// InGroup returns the operations in a group.
func InGroup(group string) []Operation {
	var out []Operation
	for _, o := range operations {
		if o.Group == group {
			out = append(out, o)
		}
	}
	return out
}

// Search returns operations whose name, path or summary contains q,
// case-insensitively.
func Search(q string) []Operation {
	q = strings.ToLower(q)
	var out []Operation
	for _, o := range operations {
		if strings.Contains(strings.ToLower(o.Name), q) ||
			strings.Contains(strings.ToLower(o.Path), q) ||
			strings.Contains(strings.ToLower(o.Summary), q) {
			out = append(out, o)
		}
	}
	return out
}

// Kebab converts a camelCase operationId to a CLI-friendly command name. An
// acronym's plural "s" stays attached, so getSIMsCurrentBillingPeriodUsage
// becomes get-sims-current-billing-period-usage.
func Kebab(s string) string {
	var b strings.Builder
	for i, r := range s {
		if i > 0 && isUpper(r) && boundary(s, i) {
			b.WriteByte('-')
		}
		b.WriteRune(toLower(r))
	}
	return b.String()
}

func boundary(s string, i int) bool {
	prev := rune(s[i-1])
	if !isUpper(prev) {
		return true
	}
	// Uppercase run ending: split before the last capital only when a real word
	// follows (APIKey -> api-key), not a plural suffix (SIMs).
	if i+1 < len(s) && isLower(rune(s[i+1])) {
		return !(s[i+1] == 's' && (i+2 == len(s) || isUpper(rune(s[i+2]))))
	}
	return false
}

func isUpper(r rune) bool { return r >= 'A' && r <= 'Z' }
func isLower(r rune) bool { return r >= 'a' && r <= 'z' }

func toLower(r rune) rune {
	if isUpper(r) {
		return r + ('a' - 'A')
	}
	return r
}
