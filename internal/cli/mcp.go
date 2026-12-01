package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/maxdubrinsky/hologramctl/internal/mcpserver"
)

func mcpCommand(version string) *cobra.Command {
	var opts mcpserver.Options

	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Run the MCP server on stdio",
		Long: strings.TrimSpace(`
Run the MCP server on stdio.

The server exposes three tools: hologram_list_operations,
hologram_describe_operation and hologram_call. Every catalogued operation is
reachable through hologram_call without each one costing space in the model's
context.

It is read-only unless told otherwise, so a model can inspect the account but
cannot change or spend anything by accident. Operations that read or rotate
the API key are never available over MCP.

  hologramctl mcp                                  read-only
  hologramctl mcp --allow-writes                   may rename, tag, pause, set limits
  hologramctl mcp --allow-writes --allow-billable  may also activate, resume, change plans, send SMS

Example client configuration:

  {
    "mcpServers": {
      "hologram": {
        "command": "hologramctl",
        "args": ["mcp"],
        "env": { "HOLOGRAM_API_KEY": "your-api-key" }
      }
    }
  }`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, cfg, err := loadClient()
			if err != nil {
				return err
			}
			if opts.AllowBillable {
				opts.AllowWrites = true
			}
			opts.Version = version
			opts.DefaultOrgID = cfg.OrgID

			// stdout is the MCP transport, so status goes to stderr.
			fmt.Fprintf(os.Stderr, "hologramctl mcp: serving on stdio (%s)\n", mode(opts))

			// Run returns once the client hangs up, which is the normal end of
			// a stdio session, so it is not an error exit.
			if err := mcpserver.New(c, opts).Run(cmd.Context(), &mcp.StdioTransport{}); err != nil {
				fmt.Fprintf(os.Stderr, "hologramctl mcp: session ended: %v\n", err)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&opts.AllowWrites, "allow-writes", false, "permit operations that change configuration")
	cmd.Flags().BoolVar(&opts.AllowBillable, "allow-billable", false, "permit operations that can cost money; implies --allow-writes")
	return cmd
}

func mode(opts mcpserver.Options) string {
	switch {
	case opts.AllowBillable:
		return "writes and billable calls allowed"
	case opts.AllowWrites:
		return "writes allowed, billable calls refused"
	default:
		return "read-only"
	}
}
