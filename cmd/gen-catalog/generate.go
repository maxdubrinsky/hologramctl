package main

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/maxdubrinsky/hologramctl/internal/catalog"
	"github.com/maxdubrinsky/hologramctl/internal/spec"
)

// generate turns an OpenAPI document into catalogue operations. When strict is
// set, every operation must have a reviewed policy entry and every policy entry
// must match an operation; the diff report runs non-strict so it can describe a
// spec that has not been reviewed yet.
func generate(raw []byte, strict bool) ([]catalog.Operation, error) {
	doc, notes, err := spec.Load(raw)
	if err != nil {
		return nil, err
	}
	if strict {
		for _, n := range notes {
			fmt.Fprintf(os.Stderr, "gen-catalog: repaired spec defect at %s\n", n)
		}
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		// Hologram's document has had validation warnings before; they do not
		// stop it describing the API, so report and carry on.
		if strict {
			fmt.Fprintf(os.Stderr, "gen-catalog: warning: spec does not validate cleanly: %v\n", err)
		}
	}

	var (
		ops        []catalog.Operation
		seen       = map[string]bool{}
		unreviewed []string
	)
	for _, path := range doc.Paths.InMatchingOrder() {
		item := doc.Paths.Value(path)
		for method, op := range item.Operations() {
			if op.OperationID == "" {
				return nil, fmt.Errorf("%s %s has no operationId", method, path)
			}
			if seen[op.OperationID] {
				return nil, fmt.Errorf("operationId %s is used twice", op.OperationID)
			}
			seen[op.OperationID] = true

			o := catalog.Operation{
				Name:       op.OperationID,
				Group:      groupFor(path),
				Method:     strings.ToUpper(method),
				Path:       path,
				Deprecated: op.Deprecated,
				Summary:    clean(op.Summary),
				Desc:       clean(op.Description),
			}

			r, ok := policy[op.OperationID]
			if !ok {
				unreviewed = append(unreviewed, fmt.Sprintf("%s (%s %s)", op.OperationID, o.Method, path))
				r = inferred(o.Method)
			}
			o.Kind = catalog.Kind(r.kind)
			o.Billable = r.billable
			o.Sensitive = r.sensitive
			for _, v := range r.values {
				o.ByValue = append(o.ByValue, catalog.ValueRule{
					Param: v.param, Value: v.value, Kind: catalog.Kind(v.kind), Billable: v.billable,
				})
			}

			params, err := parameters(item.Parameters, op.Parameters)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", op.OperationID, err)
			}
			body, anyOf := requestBody(op)
			o.Params = append(params, body...)
			o.AnyOf = anyOf
			o.Produces = produces(op)
			for _, v := range o.ByValue {
				if _, ok := o.Param(v.Param); !ok && strict {
					return nil, fmt.Errorf("policy.go: %s has a value rule on %q, which is not one of its parameters", o.Name, v.Param)
				}
			}

			ops = append(ops, o)
		}
	}

	if strict {
		var stale []string
		for name := range policy {
			if !seen[name] {
				stale = append(stale, name)
			}
		}
		sort.Strings(stale)
		sort.Strings(unreviewed)
		var problems []string
		if len(unreviewed) > 0 {
			problems = append(problems, "operations with no entry in cmd/gen-catalog/policy.go (decide read/write/destructive and whether it is billable):\n  "+strings.Join(unreviewed, "\n  "))
		}
		if len(stale) > 0 {
			problems = append(problems, "policy.go entries for operations no longer in the spec (remove them):\n  "+strings.Join(stale, "\n  "))
		}
		if len(problems) > 0 {
			return nil, fmt.Errorf("%s", strings.Join(problems, "\n"))
		}
	}

	sort.Slice(ops, func(i, j int) bool {
		if ops[i].Group != ops[j].Group {
			return ops[i].Group < ops[j].Group
		}
		return ops[i].Name < ops[j].Name
	})
	return ops, nil
}

// inferred is the guess for an unreviewed operation, used only by the diff
// report: GETs read, DELETEs destroy, and anything else is assumed to write and
// spend until a person says otherwise.
func inferred(method string) rule {
	switch method {
	case "GET":
		return read
	case "DELETE":
		return destructive
	default:
		return billable
	}
}

func parameters(levels ...openapi3.Parameters) ([]catalog.Param, error) {
	byName := map[string]catalog.Param{}
	var order []string
	for _, level := range levels {
		for _, ref := range level {
			p := ref.Value
			if p == nil {
				continue
			}
			var in catalog.Location
			switch p.In {
			case "path":
				in = catalog.InPath
			case "query":
				in = catalog.InQuery
			default:
				// Header and cookie parameters are not part of this API's
				// documented surface; skip rather than invent a flag.
				continue
			}
			cp := catalog.Param{
				Name:     p.Name,
				In:       in,
				Desc:     clean(p.Description),
				Required: p.Required || in == catalog.InPath,
			}
			if p.Schema != nil && p.Schema.Value != nil {
				cp.Type, cp.Items = typeOf(p.Schema.Value)
				cp.Enum = enum(p.Schema.Value)
			}
			if _, dup := byName[p.Name]; !dup {
				order = append(order, p.Name)
			}
			byName[p.Name] = cp
		}
	}
	out := make([]catalog.Param, 0, len(order))
	for _, name := range order {
		out = append(out, byName[name])
	}
	return out, nil
}

// requestBody flattens the JSON body schema into top-level parameters, merging
// allOf and following $refs, and lifts "anyOf: [{required: [x]}, ...]" into
// at-least-one-of sets.
func requestBody(op *openapi3.Operation) ([]catalog.Param, [][]string) {
	if op.RequestBody == nil || op.RequestBody.Value == nil {
		return nil, nil
	}
	mt := op.RequestBody.Value.Content.Get("application/json")
	if mt == nil || mt.Schema == nil || mt.Schema.Value == nil {
		return nil, nil
	}

	props := map[string]*openapi3.Schema{}
	required := map[string]bool{}
	var order []string
	var anyOf [][]string
	collect(mt.Schema.Value, props, required, &order, &anyOf, 0)

	out := make([]catalog.Param, 0, len(order))
	for _, name := range order {
		s := props[name]
		cp := catalog.Param{
			Name:     name,
			In:       catalog.InBody,
			Desc:     clean(s.Description),
			Required: required[name],
		}
		cp.Type, cp.Items = typeOf(s)
		cp.Enum = enum(s)
		out = append(out, cp)
	}
	return out, anyOf
}

func collect(s *openapi3.Schema, props map[string]*openapi3.Schema, required map[string]bool, order *[]string, anyOf *[][]string, depth int) {
	if s == nil || depth > 8 {
		return
	}
	for _, sub := range s.AllOf {
		if sub.Value != nil {
			collect(sub.Value, props, required, order, anyOf, depth+1)
		}
	}
	names := make([]string, 0, len(s.Properties))
	for name := range s.Properties {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		ref := s.Properties[name]
		if ref.Value == nil {
			continue
		}
		if _, ok := props[name]; !ok {
			*order = append(*order, name)
		}
		props[name] = ref.Value
	}
	for _, name := range s.Required {
		required[name] = true
	}
	if set := requiredAlternatives(s.AnyOf); len(set) > 0 {
		*anyOf = append(*anyOf, set)
	}
	if set := requiredAlternatives(s.OneOf); len(set) > 0 {
		*anyOf = append(*anyOf, set)
	}
}

// requiredAlternatives recognises the "one of these fields must be present"
// idiom: a list of subschemas that each only require a single field.
func requiredAlternatives(alts openapi3.SchemaRefs) []string {
	var names []string
	for _, alt := range alts {
		if alt.Value == nil || len(alt.Value.Required) != 1 || len(alt.Value.Properties) > 0 {
			return nil
		}
		names = append(names, alt.Value.Required[0])
	}
	return names
}

func typeOf(s *openapi3.Schema) (string, string) {
	t := schemaType(s)
	if t == "" && len(s.AllOf) == 1 && s.AllOf[0].Value != nil {
		t = schemaType(s.AllOf[0].Value)
	}
	if t == "" && len(s.Properties) > 0 {
		t = "object"
	}
	var items string
	if t == "array" && s.Items != nil && s.Items.Value != nil {
		items = schemaType(s.Items.Value)
	}
	return t, items
}

func schemaType(s *openapi3.Schema) string {
	if s.Type == nil {
		return ""
	}
	for _, t := range s.Type.Slice() {
		if t != "null" {
			return t
		}
	}
	return ""
}

func enum(s *openapi3.Schema) []string {
	if len(s.Enum) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.Enum))
	for _, v := range s.Enum {
		if v == nil {
			continue
		}
		out = append(out, fmt.Sprint(v))
	}
	return out
}

func produces(op *openapi3.Operation) string {
	if op.Responses == nil {
		return ""
	}
	ok := op.Responses.Status(200)
	if ok == nil || ok.Value == nil {
		return ""
	}
	for ct := range ok.Value.Content {
		if ct != "application/json" {
			return ct
		}
	}
	return ""
}

// groupFor buckets operations by what they are about, using the path rather
// than the spec's tags: nearly everything is tagged "SIMs (Devices)", which is
// too coarse to navigate. Paths that match nothing below fall back to their
// first segment, so a new area of the API still gets a sensible group.
func groupFor(path string) string {
	p := strings.TrimSuffix(path, "/")
	switch {
	case strings.HasPrefix(p, "/devices/tags"):
		return "tags"
	case strings.HasPrefix(p, "/devices"), strings.HasPrefix(p, "/links/cellular"), strings.HasPrefix(p, "/reports/devices"):
		return "sims"
	case strings.HasPrefix(p, "/usage"):
		return "usage"
	case strings.HasPrefix(p, "/sms"):
		return "sms"
	case strings.HasPrefix(p, "/tunnelkeys"):
		return "tunnels"
	case strings.HasPrefix(p, "/simcards"):
		return "sim-config"
	case strings.HasPrefix(p, "/csr"):
		return "events"
	case strings.HasPrefix(p, "/asyncchangerequests"):
		return "async"
	case strings.HasPrefix(p, "/plans"), strings.HasSuffix(p, "/devices/plans"):
		return "plans"
	case strings.HasPrefix(p, "/users/me"):
		return "account"
	case strings.Contains(p, "/statements"), strings.Contains(p, "/balance"), strings.HasSuffix(p, "/billing"):
		return "billing"
	case strings.HasPrefix(p, "/organizations"), strings.HasPrefix(p, "/users"):
		return "orgs"
	}
	seg := strings.Split(strings.TrimPrefix(p, "/"), "/")[0]
	if seg == "" {
		return "other"
	}
	return seg
}

func clean(s string) string {
	return strings.TrimSpace(s)
}
