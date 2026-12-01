package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/maxdubrinsky/hologramctl/internal/catalog"
)

func operationsCommand() *cobra.Command {
	var group, search string

	cmd := &cobra.Command{
		Use:     "operations",
		Aliases: []string{"ops"},
		Short:   "List the API operations this tool knows about",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ops := catalog.All()
			if group != "" {
				if ops = catalog.InGroup(group); ops == nil {
					return fmt.Errorf("unknown group %q; known groups: %s", group, strings.Join(catalog.Groups(), ", "))
				}
			}
			if search != "" {
				ops = intersect(ops, catalog.Search(search))
			}
			if len(ops) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "(no matching operations)")
				return nil
			}

			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "OPERATION\tGROUP\tKIND\tREQUEST")
			for _, o := range ops {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s %s\n", o.Name, o.Group, kindLabel(o), o.Method, o.Path)
			}
			return tw.Flush()
		},
	}

	cmd.Flags().StringVarP(&group, "group", "g", "", "only operations in this group: "+strings.Join(catalog.Groups(), ", "))
	cmd.Flags().StringVarP(&search, "search", "s", "", "only operations whose name, path or summary matches")
	return cmd
}

func describeCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "describe <operation>",
		Short: "Show an operation's parameters and effects",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o, ok := catalog.Lookup(args[0])
			if !ok {
				return unknownOperation(args[0])
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "%s\n", o.Name)
			if o.Summary != "" {
				fmt.Fprintf(out, "\n%s\n", o.Summary)
			}
			if o.Desc != "" && o.Desc != o.Summary {
				fmt.Fprintf(out, "\n%s\n", wrap(o.Desc, 78))
			}
			fmt.Fprintf(out, "\nrequest: %s %s\ngroup:   %s\nkind:    %s\ncommand: hologramctl %s %s\n",
				o.Method, o.Path, o.Group, kindLabel(o), o.Group, o.Command())
			for _, set := range o.AnyOf {
				fmt.Fprintf(out, "needs at least one of: %s\n", strings.Join(set, ", "))
			}
			if len(o.ByValue) > 0 {
				fmt.Fprintf(out, "\nclassification by value (any other value counts as the most severe):\n")
				for _, r := range o.ByValue {
					eff := o.Effective(map[string]any{r.Param: r.Value})
					fmt.Fprintf(out, "  %-22s %s\n", r.Param+"="+r.Value, kindLabel(catalog.Operation{Kind: eff.Kind, Billable: eff.Billable}))
				}
			}

			if len(o.Params) == 0 {
				fmt.Fprintf(out, "\nNo documented parameters.\n")
				return nil
			}
			fmt.Fprintf(out, "\nparameters:\n")
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			for _, p := range o.Params {
				required := "optional"
				if p.Required {
					required = "required"
				}
				typ := p.Type
				if p.Items != "" {
					typ += "<" + p.Items + ">"
				}
				fmt.Fprintf(tw, "  --%s\t%s\t%s\t%s\t%s\n", flagName(p.Name), p.In, typ, required, truncate(oneLine(p.Desc), 80))
			}
			return tw.Flush()
		},
	}
}

func kindLabel(o catalog.Operation) string {
	s := string(o.Kind)
	if o.Billable {
		s += ",billable"
	}
	if o.Sensitive {
		s += ",sensitive"
	}
	if o.Escalates() {
		s += ",escalates-by-value"
	}
	if o.Deprecated {
		s += ",deprecated"
	}
	return s
}

func unknownOperation(name string) error {
	if near := catalog.Search(name); len(near) > 0 {
		names := make([]string, 0, 5)
		for _, o := range near {
			if names = append(names, o.Name); len(names) == 5 {
				break
			}
		}
		return fmt.Errorf("unknown operation %q; did you mean: %s", name, strings.Join(names, ", "))
	}
	return fmt.Errorf("unknown operation %q; run `hologramctl operations` to list them, or `hologramctl api` for an uncatalogued path", name)
}

func intersect(a, b []catalog.Operation) []catalog.Operation {
	keep := make(map[string]bool, len(b))
	for _, o := range b {
		keep[o.Name] = true
	}
	var out []catalog.Operation
	for _, o := range a {
		if keep[o.Name] {
			out = append(out, o)
		}
	}
	return out
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-3] + "..."
}
