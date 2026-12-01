package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/maxdubrinsky/hologramctl/internal/catalog"
)

// callCommand invokes a catalogued operation by its operationId, taking
// parameters as name=value pairs. It is what the MCP server's refusals point
// people to, and handy in scripts.
func callCommand(opts *options) *cobra.Command {
	var params []string
	var rawJSON string

	cmd := &cobra.Command{
		Use:   "call <operation> [-p name=value ...]",
		Short: "Call an operation by its operationId",
		Long: strings.TrimSpace(`
Call an operation by its operationId, with parameters as name=value pairs.

Values are converted to each parameter's documented type, so list parameters
take comma-separated values or a JSON array.

  hologramctl call getDevices -p limit=5 -p states=LIVE
  hologramctl call changeDeviceUsageLimitBulk -p deviceids=1,2 -p smslimit=50

For an endpoint Hologram has added since the catalogue was generated, use
'hologramctl api'.`),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o, ok := catalog.Lookup(args[0])
			if !ok {
				return unknownOperation(args[0])
			}
			parsed, err := parseParams(params)
			if err != nil {
				return err
			}
			if rawJSON != "" {
				var body map[string]any
				if err := json.Unmarshal([]byte(rawJSON), &body); err != nil {
					return fmt.Errorf("--json must be a JSON object: %w", err)
				}
				for k, v := range body {
					if _, set := parsed[k]; !set {
						parsed[k] = v
					}
				}
			}
			return invoke(cmd, o, parsed, opts)
		},
	}

	cmd.Flags().StringArrayVarP(&params, "param", "p", nil, "parameter as name=value, repeatable")
	cmd.Flags().StringVar(&rawJSON, "json", "", "body fields as a JSON object; -p values override them")
	return cmd
}

// apiCommand is the escape hatch: a raw request to any path, like `gh api`.
// It reaches endpoints the catalogue does not know about yet.
func apiCommand(opts *options) *cobra.Command {
	var (
		method  string
		query   []string
		rawJSON string
	)

	cmd := &cobra.Command{
		Use:   "api <path>",
		Short: "Send a raw request to any API path",
		Long: strings.TrimSpace(`
Send a raw request to any path under the API base, for endpoints the catalogue
does not cover yet. Nothing is validated.

  hologramctl api /devices -q limit=1
  hologramctl api /devices/1234/state -X POST --json '{"state":"pause"}'`),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			parsed, err := parseParams(query)
			if err != nil {
				return err
			}
			q := url.Values{}
			for k, v := range parsed {
				q.Set(k, fmt.Sprint(v))
			}
			req := &catalog.Request{Method: strings.ToUpper(method), Path: args[0], Query: q}
			if rawJSON != "" {
				if err := json.Unmarshal([]byte(rawJSON), &req.Body); err != nil {
					return fmt.Errorf("--json must be a JSON object: %w", err)
				}
				if !cmd.Flags().Changed("method") {
					req.Method = "POST"
				}
			}
			if opts.dryRun {
				return printRequest(cmd, req)
			}
			c, _, err := loadClient()
			if err != nil {
				return err
			}
			resp, err := c.Run(cmd.Context(), req, opts.all, opts.maxPages)
			if err != nil {
				return err
			}
			return render(cmd.OutOrStdout(), opts, resp)
		},
	}

	cmd.Flags().StringVarP(&method, "method", "X", "GET", "HTTP method")
	cmd.Flags().StringArrayVarP(&query, "query", "q", nil, "query parameter as name=value, repeatable")
	cmd.Flags().StringVar(&rawJSON, "json", "", "JSON request body; implies POST unless -X is given")
	return cmd
}

func parseParams(raw []string) (map[string]any, error) {
	out := make(map[string]any, len(raw))
	for _, kv := range raw {
		name, value, ok := strings.Cut(kv, "=")
		if !ok {
			return nil, fmt.Errorf("parameter %q must be name=value", kv)
		}
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, fmt.Errorf("parameter %q has an empty name", kv)
		}
		out[name] = value
	}
	return out, nil
}
