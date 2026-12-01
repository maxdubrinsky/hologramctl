package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/maxdubrinsky/hologramctl/internal/config"
)

func authCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Configure and verify the API key",
	}
	cmd.AddCommand(authInitCommand(), authCheckCommand())
	return cmd
}

func authInitCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Write the config file",
		Long: strings.TrimSpace(`
Write ~/.config/hologramctl/config.toml with owner-only permissions.

Find your API key in the Hologram dashboard under Settings > API:

  https://dashboard.hologram.io/settings/api

The key reaches every organization you belong to. Optionally set a default
organization ID, which is applied to operations that filter by orgid when you
do not pass one.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			key, err := promptSecret(out, "API key: ")
			if err != nil {
				return err
			}
			if key == "" {
				return fmt.Errorf("an API key is required")
			}
			org, err := prompt(out, "Default organization ID (optional, Enter to skip): ")
			if err != nil {
				return err
			}

			path, err := config.Save(&config.Config{APIKey: key, OrgID: org})
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "\nWrote %s\nNow run: hologramctl auth check\n", path)
			return nil
		},
	}
}

func authCheckCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "check",
		Short: "Verify the API key and show the organizations it reaches",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			c, cfg, err := loadClient()
			if err != nil {
				return err
			}
			path, _ := config.Path()
			fmt.Fprintf(out, "config:   %s\n", path)

			me, err := c.Do(cmd.Context(), "GET", "/users/me", nil, nil)
			if err != nil {
				return err
			}
			var user struct {
				ID    json.Number `json:"id"`
				Email string      `json:"email"`
				First string      `json:"first"`
				Last  string      `json:"last"`
				Role  string      `json:"role"`
			}
			_ = json.Unmarshal(me.Data, &user)
			role := ""
			if user.Role != "" {
				role = ", role " + user.Role
			}
			fmt.Fprintf(out, "user:     %s %s <%s> (id %s%s)\n", user.First, user.Last, user.Email, user.ID, role)

			orgs, err := c.Do(cmd.Context(), "GET", "/organizations", nil, nil)
			if err != nil {
				fmt.Fprintf(out, "\nThe key works, but listing organizations failed: %v\n", err)
				return nil
			}
			var list []struct {
				ID   json.Number `json:"id"`
				Name string      `json:"name"`
			}
			_ = json.Unmarshal(orgs.Data, &list)
			fmt.Fprintf(out, "orgs:     %d\n", len(list))
			for _, o := range list {
				marker := ""
				if cfg.OrgID != "" && o.ID.String() == cfg.OrgID {
					marker = "  (default)"
				}
				fmt.Fprintf(out, "  %-10s %s%s\n", o.ID, o.Name, marker)
			}
			fmt.Fprintf(out, "\nAPI access is working.\n")
			return nil
		},
	}
}

func prompt(out io.Writer, label string) (string, error) {
	fmt.Fprint(out, label)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		if err == io.EOF {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func promptSecret(out io.Writer, label string) (string, error) {
	fmt.Fprint(out, label)
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return prompt(out, "")
	}
	secret, err := term.ReadPassword(fd)
	fmt.Fprintln(out)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(secret)), nil
}
