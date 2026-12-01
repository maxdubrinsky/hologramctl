package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/maxdubrinsky/hologramctl/internal/catalog"
)

// Every operation's flags must be buildable without colliding with each other
// or with the global flags; cobra panics on a duplicate, so this would
// otherwise only show up as a crash for whoever runs that one command.
func TestEveryOperationBuildsFlags(t *testing.T) {
	global := map[string]bool{"output": true, "fields": true, "dry-run": true, "all": true, "max-pages": true, "envelope": true, "help": true, "json": true}
	for _, o := range catalog.All() {
		seen := map[string]string{}
		for _, p := range o.Params {
			f := flagName(p.Name)
			if global[f] {
				t.Errorf("%s: parameter %s collides with global flag --%s", o.Name, p.Name, f)
			}
			if prev, dup := seen[f]; dup {
				t.Errorf("%s: parameters %s and %s both become --%s", o.Name, prev, p.Name, f)
			}
			seen[f] = p.Name
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s: building command panicked: %v", o.Name, r)
				}
			}()
			operationCommand(o, &options{})
		}()
	}
}

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOLOGRAM_API_KEY", "")
	t.Setenv("HOLOGRAM_ORGID", "")
	var out bytes.Buffer
	root := &cobra.Command{Use: "hologramctl", SilenceErrors: true, SilenceUsage: true}
	opts := &options{}
	root.PersistentFlags().StringVarP(&opts.output, "output", "o", "json", "")
	root.PersistentFlags().BoolVar(&opts.dryRun, "dry-run", false, "")
	root.PersistentFlags().BoolVar(&opts.all, "all", false, "")
	root.AddCommand(callCommand(opts))
	for _, g := range catalog.Groups() {
		root.AddCommand(groupCommand(g, opts))
	}
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	return out.String(), err
}

func TestDryRunFlagSpellings(t *testing.T) {
	for _, flag := range []string{"--device-id", "--deviceId", "--deviceid"} {
		out, err := run(t, "sims", "get-device", flag, "42", "--dry-run")
		if flag == "--deviceid" {
			// Lowercased camelCase is not a spelling the docs use.
			if err == nil {
				t.Errorf("%s accepted", flag)
			}
			continue
		}
		if err != nil || strings.TrimSpace(out) != "GET /devices/42" {
			t.Errorf("%s: %q %v", flag, out, err)
		}
	}
}

func TestDryRunBody(t *testing.T) {
	out, err := run(t, "sims", "change-device-state-single", "--device-id", "9", "--state", "pause", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "POST /devices/9/state") || !strings.Contains(out, `"state": "pause"`) {
		t.Errorf("out = %s", out)
	}

	out, err = run(t, "call", "changeDeviceUsageLimitBulk", "-p", "deviceids=1,2", "-p", "smslimit=5", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"smslimit": 5`) {
		t.Errorf("out = %s", out)
	}
}

func TestMissingKey(t *testing.T) {
	_, err := run(t, "sims", "get-devices")
	if err == nil || !strings.Contains(err.Error(), "auth init") {
		t.Errorf("err = %v", err)
	}
}
