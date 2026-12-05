// Package mcpserver exposes the Hologram API to MCP clients.
//
// The API has 74 operations, too many to advertise as individual tools without
// swamping a model's context. Instead there are three: one to list the
// catalogue, one to describe an operation, and one to invoke it. Discovery
// costs a tool call rather than a permanent context tax.
package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/maxdubrinsky/hologramctl/internal/catalog"
	"github.com/maxdubrinsky/hologramctl/internal/hologram"
)

// Options control which operations the server is willing to invoke.
type Options struct {
	// AllowWrites permits operations that create, update or delete things.
	AllowWrites bool
	// AllowBillable permits operations that spend money or restart billing,
	// and implies AllowWrites.
	AllowBillable bool
	// DefaultOrgID fills the orgid query filter when a call omits it.
	DefaultOrgID string
	// Version is reported to MCP clients.
	Version string
}

// Server serves the Hologram catalogue over MCP.
type Server struct {
	client *hologram.Client
	opts   Options
}

// New builds an MCP server backed by client.
func New(client *hologram.Client, opts Options) *mcp.Server {
	if opts.AllowBillable {
		opts.AllowWrites = true
	}
	s := &Server{client: client, opts: opts}

	version := opts.Version
	if version == "" {
		version = "dev"
	}
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "hologramctl",
		Version: version,
		Title:   "Hologram",
	}, &mcp.ServerOptions{
		Instructions: strings.TrimSpace(`
Manage Hologram cellular IoT SIMs: list and inspect SIMs, pause and resume
them, set usage limits, change plans, read data and SMS usage, events,
organizations, balances and plans.

In Hologram's API a "device" is a SIM; device ID and SIM ID mean the same
thing. All times are UTC.

Start with hologram_list_operations to find the operation you need, then
hologram_describe_operation to see its parameters, then hologram_call to run
it. List operations return at most "limit" records; when a result says
"continues", pass all=true or page with startafter.
` + "\n" + s.policyLine()),
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:  "hologram_list_operations",
		Title: "List Hologram API operations",
		Description: strings.TrimSpace(`
List the Hologram API operations available through hologram_call.

With no arguments it returns the groups and their sizes, which is the cheapest
way to orient. Pass group or search to list actual operations.`),
		Annotations: catalogueHints(),
	}, s.listOperations)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "hologram_describe_operation",
		Title:       "Describe a Hologram API operation",
		Description: "Show an operation's parameters (where each goes, its type, whether it is required), and whether calling it changes anything or costs money.",
		Annotations: catalogueHints(),
	}, s.describeOperation)

	mcp.AddTool(srv, &mcp.Tool{
		Name:  "hologram_call",
		Title: "Call a Hologram API operation",
		Description: strings.TrimSpace(`
Call a Hologram API operation by its operationId and return the JSON response.

Parameters are validated against the documented signature first, so check
hologram_describe_operation when unsure. Path, query and body parameters all
go in params by name. ` + s.policyLine()),
		Annotations: callHints(opts),
	}, s.call)

	return srv
}

// catalogueHints describes the discovery tools, which only read the embedded
// catalogue: no side effects, same answer every time, and no network. All
// four hints are set explicitly because some directories reject a tool that
// leaves any of them to the protocol default.
func catalogueHints() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		ReadOnlyHint:    true,
		DestructiveHint: ptr(false),
		IdempotentHint:  true,
		OpenWorldHint:   ptr(false),
	}
}

// callHints describes hologram_call for the mode the server runs in. It is
// read-only only when the policy refuses every write. With writes allowed it
// can deactivate SIMs or delete tags, so it is destructive. It is never
// idempotent: sending an SMS or resuming a SIM twice is not the same as once.
// It always reaches Hologram's API, so it is open-world.
func callHints(opts Options) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		ReadOnlyHint:    !opts.AllowWrites,
		DestructiveHint: ptr(opts.AllowWrites),
		IdempotentHint:  false,
		OpenWorldHint:   ptr(true),
	}
}

func (s *Server) policyLine() string {
	switch {
	case s.opts.AllowBillable:
		return "This server is running with writes and billable calls enabled: it can activate SIMs, change plans, resume SIMs and send SMS."
	case s.opts.AllowWrites:
		return "This server may change configuration but refuses calls that can cost money, such as activating or resuming SIMs, changing plans, or sending SMS."
	default:
		return "This server is read-only: calls that change anything or cost money are refused."
	}
}

type listArgs struct {
	Group  string `json:"group,omitempty" jsonschema:"list operations in this group; omit to get the group index instead"`
	Search string `json:"search,omitempty" jsonschema:"list operations whose name, path or summary contains this text"`
}

type opRow struct {
	Name    string `json:"name"`
	Group   string `json:"group"`
	Kind    string `json:"kind"`
	Request string `json:"request"`
	Summary string `json:"summary,omitempty"`
	Allowed bool   `json:"allowed"`
}

type groupRow struct {
	Group      string `json:"group"`
	Operations int    `json:"operations"`
}

func (s *Server) listOperations(_ context.Context, _ *mcp.CallToolRequest, args listArgs) (*mcp.CallToolResult, any, error) {
	if args.Group == "" && args.Search == "" {
		groups := catalog.Groups()
		rows := make([]groupRow, 0, len(groups))
		for _, g := range groups {
			rows = append(rows, groupRow{Group: g, Operations: len(catalog.InGroup(g))})
		}
		return jsonResult(map[string]any{
			"groups": rows,
			"hint":   "call again with group or search to list the operations themselves",
		})
	}

	ops := catalog.All()
	if args.Group != "" {
		if ops = catalog.InGroup(args.Group); ops == nil {
			return nil, nil, fmt.Errorf("unknown group %q; known groups: %s", args.Group, strings.Join(catalog.Groups(), ", "))
		}
	}
	if args.Search != "" {
		keep := map[string]bool{}
		for _, o := range catalog.Search(args.Search) {
			keep[o.Name] = true
		}
		var filtered []catalog.Operation
		for _, o := range ops {
			if keep[o.Name] {
				filtered = append(filtered, o)
			}
		}
		ops = filtered
	}

	rows := make([]opRow, 0, len(ops))
	for _, o := range ops {
		rows = append(rows, opRow{
			Name:    o.Name,
			Group:   o.Group,
			Kind:    kindLabel(o),
			Request: o.Method + " " + o.Path,
			Summary: o.Summary,
			Allowed: s.permitted(o) == nil,
		})
	}
	return jsonResult(map[string]any{"operations": rows, "count": len(rows)})
}

type describeArgs struct {
	Operation string `json:"operation" jsonschema:"the operationId, for example getDevices"`
}

func (s *Server) describeOperation(_ context.Context, _ *mcp.CallToolRequest, args describeArgs) (*mcp.CallToolResult, any, error) {
	o, ok := catalog.Lookup(args.Operation)
	if !ok {
		return nil, nil, unknownOperation(args.Operation)
	}
	out := map[string]any{
		"name":        o.Name,
		"group":       o.Group,
		"request":     o.Method + " " + o.Path,
		"kind":        o.Kind,
		"billable":    o.Billable,
		"summary":     o.Summary,
		"description": o.Desc,
		"parameters":  o.Params,
		"required":    o.Required(),
		"allowed":     s.permitted(o) == nil,
	}
	if len(o.AnyOf) > 0 {
		out["needs_at_least_one_of"] = o.AnyOf
	}
	if len(o.ByValue) > 0 {
		var rules []map[string]any
		for _, r := range o.ByValue {
			eff := o.Effective(map[string]any{r.Param: r.Value})
			rules = append(rules, map[string]any{
				"when":     fmt.Sprintf("%s=%s", r.Param, r.Value),
				"kind":     eff.Kind,
				"billable": eff.Billable,
				"allowed":  s.permitted(eff) == nil,
			})
		}
		out["classification_by_value"] = rules
		out["classification_note"] = "kind and billable above are for the mildest value; any value not listed is treated as the most severe"
	}
	if o.Deprecated {
		out["deprecated"] = true
	}
	return jsonResult(out)
}

type callArgs struct {
	Operation string         `json:"operation" jsonschema:"the operationId, for example getDevices"`
	Params    map[string]any `json:"params,omitempty" jsonschema:"the operation's parameters by name: path, query and body alike. Lists may be JSON arrays or comma-separated strings"`
	All       bool           `json:"all,omitempty" jsonschema:"follow pagination and return every page of a list (up to 100 pages)"`
}

func (s *Server) call(ctx context.Context, _ *mcp.CallToolRequest, args callArgs) (*mcp.CallToolResult, any, error) {
	o, ok := catalog.Lookup(args.Operation)
	if !ok {
		return nil, nil, unknownOperation(args.Operation)
	}
	params := map[string]any{}
	for k, v := range args.Params {
		params[k] = v
	}
	if s.opts.DefaultOrgID != "" {
		if p, ok := o.Param("orgid"); ok && p.In == catalog.InQuery {
			if _, set := params["orgid"]; !set {
				params["orgid"] = s.opts.DefaultOrgID
			}
		}
	}

	// Policy first, on the classification these particular arguments earn,
	// so a refused call is refused before anything is validated or sent.
	if err := s.permitted(o.Effective(params)); err != nil {
		return nil, nil, err
	}
	req, err := o.Build(params)
	if err != nil {
		return nil, nil, err
	}
	resp, err := s.client.Run(ctx, req, args.All, 100)
	if err != nil {
		return nil, nil, err
	}

	if resp.Text != nil {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: string(resp.Text)}},
		}, nil, nil
	}

	out := map[string]any{}
	var data any
	if len(resp.Data) > 0 {
		_ = json.Unmarshal(resp.Data, &data)
	}
	out["data"] = data
	for k, v := range resp.Extra {
		if k == "links" {
			continue
		}
		var val any
		if json.Unmarshal(v, &val) == nil {
			out[k] = val
		}
	}
	if resp.Next != "" {
		out["hint"] = "more results are available: call again with all=true, or pass startafter with the last record's id"
	}
	return jsonResult(out)
}

// permitted applies the safety policy: sensitive operations never run here,
// billable ones need --allow-billable, and anything that is not a read needs
// --allow-writes.
func (s *Server) permitted(o catalog.Operation) error {
	if o.Sensitive {
		return fmt.Errorf("%s reads or rotates the API key this server runs on, so it is never available over MCP; run `%s` yourself if you need it", o.Name, cliEquivalent(o))
	}
	if o.Billable && !s.opts.AllowBillable {
		return fmt.Errorf("%s can cost money and this server was started without --allow-billable; ask the operator to restart it with that flag, or run `%s` directly", o.Name, cliEquivalent(o))
	}
	if !o.ReadOnly() && !s.opts.AllowWrites {
		return fmt.Errorf("%s is a %s operation and this server is read-only; ask the operator to restart it with --allow-writes, or run `%s` directly", o.Name, o.Kind, cliEquivalent(o))
	}
	return nil
}

func cliEquivalent(o catalog.Operation) string {
	return fmt.Sprintf("hologramctl %s %s", o.Group, o.Command())
}

func kindLabel(o catalog.Operation) string {
	s := string(o.Kind)
	if o.Billable {
		s += ",billable"
	}
	if o.Escalates() {
		s += ",escalates-by-value"
	}
	if o.Sensitive {
		s += ",sensitive"
	}
	return s
}

func unknownOperation(name string) error {
	near := catalog.Search(name)
	if len(near) == 0 {
		return fmt.Errorf("unknown operation %q; use hologram_list_operations to find it", name)
	}
	names := make([]string, 0, 5)
	for _, o := range near {
		if names = append(names, o.Name); len(names) == 5 {
			break
		}
	}
	sort.Strings(names)
	return fmt.Errorf("unknown operation %q; did you mean: %s", name, strings.Join(names, ", "))
}

func jsonResult(v any) (*mcp.CallToolResult, any, error) {
	blob, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(blob)}},
	}, nil, nil
}

func ptr[T any](v T) *T { return &v }
