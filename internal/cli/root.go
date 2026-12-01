// Package cli implements the hologramctl command line interface. The
// per-operation commands are generated from internal/catalog at startup, so the
// CLI and the MCP server always expose the same API surface.
package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/maxdubrinsky/hologramctl/internal/catalog"
	"github.com/maxdubrinsky/hologramctl/internal/config"
	"github.com/maxdubrinsky/hologramctl/internal/hologram"
)

type options struct {
	output   string
	fields   []string
	dryRun   bool
	all      bool
	maxPages int
	envelope bool
}

// Execute runs the CLI.
func Execute(ctx context.Context, version string) error {
	opts := &options{}

	root := &cobra.Command{
		Use:               "hologramctl",
		Short:             "Manage Hologram SIMs from the command line or over MCP",
		Version:           version,
		SilenceUsage:      true,
		SilenceErrors:     true,
		CompletionOptions: cobra.CompletionOptions{HiddenDefaultCmd: true},
		Long: strings.TrimSpace(`
Manage Hologram SIMs, usage, plans and organizations from the command line or
over MCP.

Commands are generated from Hologram's published OpenAPI document, so every
documented operation is reachable: operations are grouped by area, and each
takes its API parameters as flags.

  hologramctl sims get-devices --limit 10 --output table --fields id,name,state
  hologramctl sims change-device-state-single --device-id 1234 --state pause
  hologramctl usage get-daily-usage --deviceid 1234
  hologramctl operations --search usage
  hologramctl describe getDevices

The API key comes from ~/.config/hologramctl/config.toml, or from
HOLOGRAM_API_KEY which takes precedence. Run 'hologramctl auth check' to
confirm it works.`),
	}

	pf := root.PersistentFlags()
	pf.StringVarP(&opts.output, "output", "o", "json", "output format: json or table")
	pf.StringSliceVar(&opts.fields, "fields", nil, "restrict output to these response fields")
	pf.BoolVar(&opts.dryRun, "dry-run", false, "print the request that would be sent, without calling the API")
	pf.BoolVar(&opts.all, "all", false, "follow pagination and return every page")
	pf.IntVar(&opts.maxPages, "max-pages", 100, "page limit for --all")
	pf.BoolVar(&opts.envelope, "envelope", false, "print the whole response envelope (limit, size, continues, links), not just data")

	root.AddCommand(
		authCommand(),
		operationsCommand(),
		describeCommand(),
		callCommand(opts),
		apiCommand(opts),
		mcpCommand(version),
	)
	for _, group := range catalog.Groups() {
		root.AddCommand(groupCommand(group, opts))
	}

	return root.ExecuteContext(ctx)
}

// loadClient builds an API client from config, failing with setup guidance
// when the key is missing.
func loadClient() (*hologram.Client, *config.Config, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, nil, err
	}
	return hologram.New(cfg.APIKey, cfg.Endpoint), cfg, nil
}

// groupCommand builds the parent command for an operation group.
func groupCommand(group string, opts *options) *cobra.Command {
	ops := catalog.InGroup(group)
	cmd := &cobra.Command{
		Use:   group,
		Short: fmt.Sprintf("%s (%d operations)", groupSummary(group), len(ops)),
	}
	for _, o := range ops {
		cmd.AddCommand(operationCommand(o, opts))
	}
	return cmd
}

// operationCommand builds the command for one operation, with one flag per
// documented parameter.
func operationCommand(o catalog.Operation, opts *options) *cobra.Command {
	values := make(map[string]*string, len(o.Params))
	var rawJSON string

	cmd := &cobra.Command{
		Use:     o.Command(),
		Aliases: []string{o.Name},
		Short:   short(o),
		Long:    longHelp(o),
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			args := map[string]any{}
			if rawJSON != "" {
				var body map[string]any
				if err := json.Unmarshal([]byte(rawJSON), &body); err != nil {
					return fmt.Errorf("--json must be a JSON object: %w", err)
				}
				for k, v := range body {
					args[k] = v
				}
			}
			for name, v := range values {
				if cmd.Flags().Changed(flagName(name)) {
					args[name] = *v
				}
			}
			return invoke(cmd, o, args, opts)
		},
	}

	// Parameter names in the spec mix camelCase (deviceId) and snake_case
	// (configuration_id). Flags are kebab-case, and the spellings from the
	// docs work too.
	cmd.Flags().SetNormalizeFunc(func(_ *pflag.FlagSet, name string) pflag.NormalizedName {
		return pflag.NormalizedName(flagName(name))
	})

	for _, p := range o.Params {
		values[p.Name] = cmd.Flags().String(flagName(p.Name), "", paramUsage(p))
	}
	if o.HasBody() {
		cmd.Flags().StringVar(&rawJSON, "json", "", "request body as a JSON object; flags override its fields")
	}
	return cmd
}

// invoke validates and runs a call, then renders the response.
func invoke(cmd *cobra.Command, o catalog.Operation, args map[string]any, opts *options) error {
	var (
		c   *hologram.Client
		cfg = &config.Config{}
		err error
	)
	if !opts.dryRun {
		if c, cfg, err = loadClient(); err != nil {
			return err
		}
	} else if loaded, lerr := config.Load(); lerr == nil {
		cfg = loaded
	}

	applyOrgDefault(o, args, cfg.OrgID)
	req, err := o.Build(args)
	if err != nil {
		return err
	}

	if opts.dryRun {
		return printRequest(cmd, req)
	}

	resp, err := c.Run(cmd.Context(), req, opts.all, opts.maxPages)
	if err != nil {
		return err
	}
	if resp.Next != "" && !opts.envelope {
		fmt.Fprintln(cmd.ErrOrStderr(), "note: more results are available; pass --all, or page with --startafter")
	}
	return render(cmd.OutOrStdout(), opts, resp)
}

// applyOrgDefault fills the orgid query parameter from config when the
// operation takes one and the call did not set it. Only the query filter is
// filled: a body orgid is a destination (transfer, change plan) and must
// always be chosen explicitly.
func applyOrgDefault(o catalog.Operation, args map[string]any, orgID string) {
	if orgID == "" {
		return
	}
	p, ok := o.Param("orgid")
	if !ok || p.In != catalog.InQuery {
		return
	}
	if _, set := args["orgid"]; !set {
		args["orgid"] = orgID
	}
}

func printRequest(cmd *cobra.Command, req *catalog.Request) error {
	out := cmd.OutOrStdout()
	target := req.Path
	if q := req.Query.Encode(); q != "" {
		target += "?" + q
	}
	fmt.Fprintf(out, "%s %s\n", req.Method, target)
	if req.Body != nil {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(req.Body)
	}
	return nil
}

// flagName renders an API parameter name as a CLI flag name.
func flagName(param string) string {
	return catalog.Kebab(strings.ReplaceAll(param, "_", "-"))
}

func paramUsage(p catalog.Param) string {
	var parts []string
	if p.Required {
		parts = append(parts, "(required)")
	}
	switch {
	case p.Type == "array" && p.Items != "":
		parts = append(parts, fmt.Sprintf("[%s list, comma-separated]", p.Items))
	case p.Type == "object":
		parts = append(parts, "[JSON object]")
	case p.Type != "" && p.Type != "string":
		parts = append(parts, "["+p.Type+"]")
	}
	if len(p.Enum) > 0 {
		parts = append(parts, "one of: "+strings.Join(p.Enum, ", ")+".")
	}
	if p.Desc != "" {
		parts = append(parts, oneLine(p.Desc))
	}
	return strings.Join(parts, " ")
}

func short(o catalog.Operation) string {
	s := o.Summary
	if s == "" {
		s = o.Name
	}
	s = strings.TrimSuffix(oneLine(s), ".")
	if len(s) > 80 {
		s = s[:77] + "..."
	}
	var tags []string
	if o.Billable {
		tags = append(tags, "billable")
	} else if o.Escalates() {
		tags = append(tags, "billable for some values")
	}
	if o.Kind == catalog.KindDestructive {
		tags = append(tags, "destructive")
	}
	if o.Deprecated {
		tags = append(tags, "deprecated")
	}
	if len(tags) > 0 {
		s += " [" + strings.Join(tags, ", ") + "]"
	}
	return s
}

func longHelp(o catalog.Operation) string {
	var b strings.Builder
	if o.Summary != "" {
		b.WriteString(o.Summary + "\n\n")
	}
	if o.Desc != "" && o.Desc != o.Summary {
		b.WriteString(wrap(o.Desc, 78) + "\n\n")
	}
	fmt.Fprintf(&b, "Operation: %s (%s)\nRequest:   %s %s\n", o.Name, o.Kind, o.Method, o.Path)
	for _, set := range o.AnyOf {
		fmt.Fprintf(&b, "Needs at least one of: %s\n", strings.Join(set, ", "))
	}
	if o.Billable {
		b.WriteString("\nThis call can incur charges on the account.\n")
	}
	return b.String()
}

func groupSummary(group string) string {
	switch group {
	case "account":
		return "Your user, email and API key"
	case "async":
		return "Background change requests and their progress"
	case "billing":
		return "Balance, balance history and statements"
	case "events":
		return "Device events (CSR data) and event tags"
	case "orgs":
		return "Organizations and users"
	case "plans":
		return "Data plans, pricing and plan inventory"
	case "sim-config":
		return "Conductor SIM configurations"
	case "sims":
		return "SIMs: list, activate, pause, resume, limits, plans, locations"
	case "sms":
		return "Send SMS from or to SIMs"
	case "tags":
		return "SIM tags"
	case "tunnels":
		return "Spacebridge tunnel keys"
	case "usage":
		return "Data and SMS usage"
	default:
		return group
	}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func wrap(s string, width int) string {
	var out []string
	for _, para := range strings.Split(s, "\n\n") {
		var b strings.Builder
		col := 0
		for i, word := range strings.Fields(para) {
			if col+len(word)+1 > width && i > 0 {
				b.WriteByte('\n')
				col = 0
			} else if i > 0 {
				b.WriteByte(' ')
				col++
			}
			b.WriteString(word)
			col += len(word)
		}
		out = append(out, b.String())
	}
	return strings.Join(out, "\n\n")
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Fail prints an error and exits non-zero.
func Fail(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
