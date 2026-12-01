package catalog

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

func TestKebab(t *testing.T) {
	cases := map[string]string{
		"getDevices":                       "get-devices",
		"getSIMsCurrentBillingPeriodUsage": "get-sims-current-billing-period-usage",
		"getAPIKey":                        "get-api-key",
		"sendOutboundSMS":                  "send-outbound-sms",
		"getSMSUsage":                      "get-sms-usage",
		"deviceId":                         "device-id",
		"orgid":                            "orgid",
	}
	for in, want := range cases {
		if got := Kebab(in); got != want {
			t.Errorf("Kebab(%q) = %q, want %q", in, got, want)
		}
	}
}

var pathParam = regexp.MustCompile(`\{([^}]+)\}`)

// TestCatalogueInvariants guards what the CLI and MCP server assume about the
// generated data.
func TestCatalogueInvariants(t *testing.T) {
	if len(All()) < 50 {
		t.Fatalf("catalogue has %d operations; expected the full API", len(All()))
	}
	commands := map[string]string{}
	for _, o := range All() {
		if o.Group == "" || o.Method == "" || o.Path == "" {
			t.Errorf("%s: missing group, method or path", o.Name)
		}
		switch o.Kind {
		case KindRead, KindWrite, KindDestructive:
		default:
			t.Errorf("%s: unknown kind %q", o.Name, o.Kind)
		}
		if o.Method == "GET" && o.Kind != KindRead {
			t.Errorf("%s: GET classified as %s", o.Name, o.Kind)
		}
		if o.Method != "GET" && o.Kind == KindRead && !o.Sensitive {
			t.Errorf("%s: %s classified as read", o.Name, o.Method)
		}

		key := o.Group + " " + o.Command()
		if prev, dup := commands[key]; dup {
			t.Errorf("%s and %s both map to command %q", prev, o.Name, key)
		}
		commands[key] = o.Name

		// Every {param} in the path must be a documented, required path
		// parameter, or Build can never fill it.
		for _, m := range pathParam.FindAllStringSubmatch(o.Path, -1) {
			p, ok := o.Param(m[1])
			if !ok || p.In != InPath || !p.Required {
				t.Errorf("%s: path placeholder {%s} has no required path parameter", o.Name, m[1])
			}
		}

		seen := map[string]bool{}
		for _, p := range o.Params {
			if seen[p.Name] {
				t.Errorf("%s: parameter %s appears twice", o.Name, p.Name)
			}
			seen[p.Name] = true
		}
		for _, r := range o.ByValue {
			if _, ok := o.Param(r.Param); !ok {
				t.Errorf("%s: value rule on unknown parameter %s", o.Name, r.Param)
			}
		}
	}
}

// The operations most likely to cost money or lose data must stay classified
// that way, whatever happens to the policy table.
func TestRiskyOperationsStayGated(t *testing.T) {
	billable := []string{"bulkClaimCellularLinks", "changeDevicePlanSingle", "changeDevicePlanBulk", "sendOutboundSMS", "postDeviceMessage"}
	for _, name := range billable {
		o, ok := Lookup(name)
		if !ok {
			t.Errorf("%s missing from catalogue", name)
			continue
		}
		if !o.Billable {
			t.Errorf("%s is not billable", name)
		}
	}
	for _, name := range []string{"getAPIKey", "generateAPIKey"} {
		if o, _ := Lookup(name); !o.Sensitive {
			t.Errorf("%s is not sensitive", name)
		}
	}
	if o, _ := Lookup("deleteDeviceTag"); o.Kind != KindDestructive {
		t.Errorf("deleteDeviceTag is %s", o.Kind)
	}
}

func TestLookup(t *testing.T) {
	for _, name := range []string{"getDevices", "getdevices", "get-devices", "GET-DEVICES"} {
		if o, ok := Lookup(name); !ok || o.Name != "getDevices" {
			t.Errorf("Lookup(%q) = %q, %v", name, o.Name, ok)
		}
	}
	if _, ok := Lookup("nope"); ok {
		t.Error("Lookup(nope) succeeded")
	}
}

func mustOp(t *testing.T, name string) Operation {
	t.Helper()
	o, ok := Lookup(name)
	if !ok {
		t.Fatalf("%s not in catalogue", name)
	}
	return o
}

func TestBuildPathQueryAndBody(t *testing.T) {
	req, err := mustOp(t, "getDevice").Build(map[string]any{"deviceId": "42"})
	if err != nil {
		t.Fatal(err)
	}
	if req.Method != "GET" || req.Path != "/devices/42" || req.Body != nil {
		t.Errorf("got %s %s body=%v", req.Method, req.Path, req.Body)
	}

	req, err = mustOp(t, "getDevices").Build(map[string]any{"limit": "5", "slim": "true", "states": "LIVE,PAUSED-USER"})
	if err != nil {
		t.Fatal(err)
	}
	if got := req.Query.Get("slim"); got != "1" {
		t.Errorf("slim = %q, want 1", got)
	}
	if got := req.Query.Get("states"); got != "LIVE,PAUSED-USER" {
		t.Errorf("states = %q", got)
	}

	req, err = mustOp(t, "changeDeviceUsageLimitBulk").Build(map[string]any{"deviceids": "1, 2,3", "smslimit": "50"})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(req.Body)
	if string(body) != `{"deviceids":[1,2,3],"smslimit":50}` {
		t.Errorf("body = %s", body)
	}

	// Native JSON values from MCP pass through with the right types.
	req, err = mustOp(t, "changeDeviceUsageLimitBulk").Build(map[string]any{"deviceids": []any{float64(7)}, "datathreshold": float64(1000)})
	if err != nil {
		t.Fatal(err)
	}
	body, _ = json.Marshal(req.Body)
	if string(body) != `{"datathreshold":1000,"deviceids":[7]}` {
		t.Errorf("body = %s", body)
	}

	// Path values are escaped, so an ID cannot walk the path.
	req, err = mustOp(t, "getPlan").Build(map[string]any{"planId": "../users/me"})
	if err == nil && strings.Contains(req.Path, "../") {
		t.Errorf("path not escaped: %s", req.Path)
	}
}

func TestBuildRejects(t *testing.T) {
	cases := []struct {
		op   string
		args map[string]any
		want string
	}{
		{"getDevices", map[string]any{"limt": "5"}, "unknown parameter"},
		{"getDevice", map[string]any{}, "missing required parameter(s) deviceId"},
		{"changeDeviceUsageLimitBulk", map[string]any{"deviceids": "1"}, "at least one of"},
		{"changeDeviceStateSingle", map[string]any{"deviceId": "1", "state": "explode"}, "must be one of"},
		{"changeDeviceUsageLimitBulk", map[string]any{"deviceids": "1,x", "smslimit": "1"}, "want an integer"},
		{"getDevices", map[string]any{"limit": "ten"}, "want an integer"},
		{"getDevices", map[string]any{"slim": "maybe"}, "want a boolean"},
	}
	for _, c := range cases {
		_, err := mustOp(t, c.op).Build(c.args)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %v: err = %v, want %q", c.op, c.args, err, c.want)
		}
	}
}

func TestEffectiveStateChange(t *testing.T) {
	o := mustOp(t, "changeDeviceStateSingle")
	cases := []struct {
		state    any
		kind     Kind
		billable bool
	}{
		{"pause", KindWrite, false},
		{"PAUSE", KindWrite, false},
		{"live", KindWrite, true},
		{"deactivate", KindDestructive, true},
		// Missing or unrecognised values are treated as the worst case.
		{nil, KindDestructive, true},
		{"terminate", KindDestructive, true},
	}
	for _, c := range cases {
		args := map[string]any{"deviceId": "1"}
		if c.state != nil {
			args["state"] = c.state
		}
		eff := o.Effective(args)
		if eff.Kind != c.kind || eff.Billable != c.billable {
			t.Errorf("state=%v: got %s billable=%v, want %s billable=%v", c.state, eff.Kind, eff.Billable, c.kind, c.billable)
		}
	}
	// The batch variant has no enum in the spec; only named values are safe.
	batch := mustOp(t, "createDeviceChangeStateTasks")
	if eff := batch.Effective(map[string]any{"state": "pause"}); eff.Billable || eff.Kind != KindWrite {
		t.Errorf("batch pause: %s billable=%v", eff.Kind, eff.Billable)
	}
	if eff := batch.Effective(map[string]any{"state": "resume"}); !eff.Billable || eff.Kind != KindDestructive {
		t.Errorf("batch unknown value: %s billable=%v", eff.Kind, eff.Billable)
	}
}
