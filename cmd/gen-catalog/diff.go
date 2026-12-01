package main

import (
	"fmt"
	"sort"
	"strings"

	"github.com/maxdubrinsky/hologramctl/internal/catalog"
)

// report is what changed between two catalogues, from the point of view of
// someone calling the API: which calls stop working, which start needing more,
// and which are new.
type report struct {
	Breaking []string
	Changed  []string
	Added    []string
	// Unreviewed lists new operations whose kind is only a guess from the HTTP
	// method, so a person must classify them in policy.go.
	Unreviewed []string
}

func (r report) Empty() bool {
	return len(r.Breaking)+len(r.Changed)+len(r.Added) == 0
}

func compare(oldOps, newOps []catalog.Operation) report {
	var r report
	oldBy := index(oldOps)
	newBy := index(newOps)

	for _, name := range sortedNames(oldBy) {
		o := oldBy[name]
		n, ok := newBy[name]
		if !ok {
			r.Breaking = append(r.Breaking, fmt.Sprintf("`%s` (%s %s) was removed", name, o.Method, o.Path))
			continue
		}
		compareOp(&r, o, n)
	}

	for _, name := range sortedNames(newBy) {
		if _, ok := oldBy[name]; ok {
			continue
		}
		n := newBy[name]
		line := fmt.Sprintf("`%s` (%s %s): %s", name, n.Method, n.Path, n.Summary)
		r.Added = append(r.Added, line)
		if _, reviewed := policy[name]; !reviewed {
			r.Unreviewed = append(r.Unreviewed, fmt.Sprintf("`%s` (%s %s), guessed as %s%s", name, n.Method, n.Path, n.Kind, billableNote(n)))
		}
	}
	return r
}

func compareOp(r *report, o, n catalog.Operation) {
	name := o.Name
	if o.Method != n.Method || o.Path != n.Path {
		r.Breaking = append(r.Breaking, fmt.Sprintf("`%s` moved from %s %s to %s %s", name, o.Method, o.Path, n.Method, n.Path))
	}
	if !o.Deprecated && n.Deprecated {
		r.Changed = append(r.Changed, fmt.Sprintf("`%s` is now deprecated", name))
	}
	if o.Produces != n.Produces {
		r.Breaking = append(r.Breaking, fmt.Sprintf("`%s` response type changed from %s to %s", name, orJSON(o.Produces), orJSON(n.Produces)))
	}

	oldP := paramIndex(o.Params)
	newP := paramIndex(n.Params)
	for _, pn := range sortedParamNames(oldP) {
		op := oldP[pn]
		np, ok := newP[pn]
		if !ok {
			r.Breaking = append(r.Breaking, fmt.Sprintf("`%s`: %s parameter `%s` was removed", name, op.In, pn))
			continue
		}
		if op.In != np.In {
			r.Breaking = append(r.Breaking, fmt.Sprintf("`%s`: parameter `%s` moved from %s to %s", name, pn, op.In, np.In))
		}
		if op.Type != np.Type || op.Items != np.Items {
			r.Breaking = append(r.Breaking, fmt.Sprintf("`%s`: parameter `%s` changed type from %s to %s", name, pn, typeLabel(op), typeLabel(np)))
		}
		if !op.Required && np.Required {
			r.Breaking = append(r.Breaking, fmt.Sprintf("`%s`: parameter `%s` is now required", name, pn))
		}
		if op.Required && !np.Required {
			r.Changed = append(r.Changed, fmt.Sprintf("`%s`: parameter `%s` is now optional", name, pn))
		}
		if removed := missingFrom(op.Enum, np.Enum); len(op.Enum) > 0 && len(removed) > 0 {
			r.Breaking = append(r.Breaking, fmt.Sprintf("`%s`: parameter `%s` no longer accepts %s", name, pn, strings.Join(removed, ", ")))
		}
	}
	for _, pn := range sortedParamNames(newP) {
		if _, ok := oldP[pn]; ok {
			continue
		}
		np := newP[pn]
		if np.Required {
			r.Breaking = append(r.Breaking, fmt.Sprintf("`%s`: new required %s parameter `%s`", name, np.In, pn))
		} else {
			r.Changed = append(r.Changed, fmt.Sprintf("`%s`: new optional %s parameter `%s`", name, np.In, pn))
		}
	}
	if fmt.Sprint(o.AnyOf) != fmt.Sprint(n.AnyOf) {
		r.Changed = append(r.Changed, fmt.Sprintf("`%s`: at-least-one-of rule changed from %v to %v", name, o.AnyOf, n.AnyOf))
	}
}

// Markdown renders the report as the body of a drift pull request.
func (r report) Markdown() string {
	var b strings.Builder
	if r.Empty() {
		b.WriteString("No changes to operations or request parameters. Any differences are in descriptions or response schemas; see the oasdiff report.\n")
		return b.String()
	}
	section := func(title string, lines []string) {
		if len(lines) == 0 {
			return
		}
		fmt.Fprintf(&b, "### %s\n\n", title)
		for _, l := range lines {
			fmt.Fprintf(&b, "- %s\n", l)
		}
		b.WriteString("\n")
	}
	section("Breaking for callers", r.Breaking)
	section("Changed", r.Changed)
	section("Added", r.Added)
	if len(r.Unreviewed) > 0 {
		b.WriteString("### Needs classification\n\n")
		b.WriteString("These operations have no entry in `cmd/gen-catalog/policy.go`, so CI fails until each is classified as read, write or destructive, and marked billable or sensitive where it applies. The MCP server's safety gates depend on this.\n\n")
		for _, l := range r.Unreviewed {
			fmt.Fprintf(&b, "- %s\n", l)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func index(ops []catalog.Operation) map[string]catalog.Operation {
	m := make(map[string]catalog.Operation, len(ops))
	for _, o := range ops {
		m[o.Name] = o
	}
	return m
}

func paramIndex(ps []catalog.Param) map[string]catalog.Param {
	m := make(map[string]catalog.Param, len(ps))
	for _, p := range ps {
		m[p.Name] = p
	}
	return m
}

func sortedNames(m map[string]catalog.Operation) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedParamNames(m map[string]catalog.Param) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func missingFrom(a, b []string) []string {
	keep := map[string]bool{}
	for _, v := range b {
		keep[v] = true
	}
	var out []string
	for _, v := range a {
		if !keep[v] {
			out = append(out, v)
		}
	}
	return out
}

func typeLabel(p catalog.Param) string {
	t := p.Type
	if t == "" {
		t = "untyped"
	}
	if p.Items != "" {
		t += " of " + p.Items
	}
	return t
}

func orJSON(s string) string {
	if s == "" {
		return "application/json"
	}
	return s
}

func billableNote(o catalog.Operation) string {
	if o.Billable {
		return " and billable"
	}
	return ""
}
