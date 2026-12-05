package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/maxdubrinsky/hologramctl/internal/hologram"
)

type recorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *recorder) add(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, s)
}

func (r *recorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

// connect starts a server against a fake Hologram API and returns a client
// session plus a record of every request the fake received.
func connect(t *testing.T, opts Options) (*mcp.ClientSession, *recorder) {
	t.Helper()
	rec := &recorder{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/1") + "?" + r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"success":true,"data":[{"id":1,"name":"pinger"}]}`)
	}))
	t.Cleanup(api.Close)

	server := New(hologram.New("test-key", api.URL+"/api/1"), opts)
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := server.Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("connecting server: %v", err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connecting client: %v", err)
	}
	t.Cleanup(func() { session.Close() })
	return session, rec
}

func callTool(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

func TestExposesThreeTools(t *testing.T) {
	session, _ := connect(t, Options{})
	res, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	if strings.Join(names, ",") != "hologram_call,hologram_describe_operation,hologram_list_operations" {
		t.Errorf("tools = %v", names)
	}
}

func TestReadsWorkReadOnly(t *testing.T) {
	session, rec := connect(t, Options{DefaultOrgID: "77"})
	out, isErr := callTool(t, session, "hologram_call", map[string]any{
		"operation": "getDevices",
		"params":    map[string]any{"limit": 5},
	})
	if isErr {
		t.Fatalf("read refused: %s", out)
	}
	if !strings.Contains(out, "pinger") {
		t.Errorf("result = %s", out)
	}
	calls := rec.list()
	if len(calls) != 1 || !strings.Contains(calls[0], "orgid=77") || !strings.Contains(calls[0], "limit=5") {
		t.Errorf("calls = %v (want default orgid applied)", calls)
	}
}

// Every refusal must happen before anything reaches Hologram.
func TestPolicy(t *testing.T) {
	cases := []struct {
		name    string
		opts    Options
		op      string
		params  map[string]any
		allowed bool
	}{
		{"read-only refuses writes", Options{}, "updateDeviceTagName", map[string]any{"tagId": 1, "name": "x"}, false},
		{"read-only refuses pause", Options{}, "changeDeviceStateSingle", map[string]any{"deviceId": 1, "state": "pause"}, false},
		{"writes allow pause", Options{AllowWrites: true}, "changeDeviceStateSingle", map[string]any{"deviceId": 1, "state": "pause"}, true},
		{"writes refuse resume", Options{AllowWrites: true}, "changeDeviceStateSingle", map[string]any{"deviceId": 1, "state": "live"}, false},
		{"writes refuse deactivate", Options{AllowWrites: true}, "changeDeviceStateSingle", map[string]any{"deviceId": 1, "state": "deactivate"}, false},
		{"writes refuse unknown state", Options{AllowWrites: true}, "createDeviceChangeStateTasks", map[string]any{"deviceids": []any{1}, "state": "resume"}, false},
		{"writes refuse SMS", Options{AllowWrites: true}, "sendOutboundSMS", map[string]any{"body": "hi", "destinationphonenumber": "+15555550100"}, false},
		{"billable allows resume", Options{AllowBillable: true}, "changeDeviceStateSingle", map[string]any{"deviceId": 1, "state": "live"}, true},
		{"billable allows plan change", Options{AllowBillable: true}, "changeDevicePlanSingle", map[string]any{"deviceId": 1, "planid": 2, "zone": "global", "orgid": 3}, true},
		{"API key never readable", Options{AllowBillable: true}, "getAPIKey", nil, false},
		{"API key never rotatable", Options{AllowBillable: true}, "generateAPIKey", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			session, rec := connect(t, c.opts)
			args := map[string]any{"operation": c.op}
			if c.params != nil {
				args["params"] = c.params
			}
			out, isErr := callTool(t, session, "hologram_call", args)
			if c.allowed {
				if isErr {
					t.Fatalf("refused: %s", out)
				}
				if len(rec.list()) != 1 {
					t.Errorf("calls = %v", rec.list())
				}
				return
			}
			if !isErr {
				t.Fatalf("allowed: %s", out)
			}
			if !strings.Contains(out, "hologramctl ") {
				t.Errorf("refusal does not name the CLI command: %s", out)
			}
			if calls := rec.list(); len(calls) != 0 {
				t.Errorf("refused call still reached the API: %v", calls)
			}
		})
	}
}

func TestValidationBeforeSend(t *testing.T) {
	session, rec := connect(t, Options{})
	out, isErr := callTool(t, session, "hologram_call", map[string]any{
		"operation": "getDevices",
		"params":    map[string]any{"limt": 5},
	})
	if !isErr || !strings.Contains(out, "unknown parameter") {
		t.Errorf("got %v %s", isErr, out)
	}
	if len(rec.list()) != 0 {
		t.Errorf("invalid call reached the API")
	}
}

func TestDescribeShowsValueRules(t *testing.T) {
	session, _ := connect(t, Options{AllowWrites: true})
	out, isErr := callTool(t, session, "hologram_describe_operation", map[string]any{"operation": "changeDeviceStateSingle"})
	if isErr {
		t.Fatal(out)
	}
	var d struct {
		Rules []struct {
			When    string `json:"when"`
			Allowed bool   `json:"allowed"`
		} `json:"classification_by_value"`
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{}
	for _, r := range d.Rules {
		allowed[r.When] = r.Allowed
	}
	if !allowed["state=pause"] || allowed["state=live"] || allowed["state=deactivate"] {
		t.Errorf("rules = %+v", d.Rules)
	}
}

func TestListGroups(t *testing.T) {
	session, _ := connect(t, Options{})
	out, isErr := callTool(t, session, "hologram_list_operations", nil)
	if isErr || !strings.Contains(out, `"sims"`) {
		t.Errorf("got %v %s", isErr, out)
	}
	out, _ = callTool(t, session, "hologram_list_operations", map[string]any{"search": "usage"})
	if !strings.Contains(out, "getDailyUsage") {
		t.Errorf("search: %s", out)
	}
}

// Every tool must send all four annotation hints as explicit booleans, and
// hologram_call's must follow the server's mode.
func TestAllHintsExplicit(t *testing.T) {
	for _, opts := range []Options{{}, {AllowWrites: true}, {AllowBillable: true}} {
		session, _ := connect(t, opts)
		res, err := session.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range res.Tools {
			blob, _ := json.Marshal(tool.Annotations)
			var hints map[string]any
			_ = json.Unmarshal(blob, &hints)
			for _, h := range []string{"readOnlyHint", "destructiveHint", "idempotentHint", "openWorldHint"} {
				if _, ok := hints[h].(bool); !ok {
					t.Errorf("%+v %s: %s missing or not a boolean in %s", opts, tool.Name, h, blob)
				}
			}
			if tool.Name == "hologram_call" {
				writes := opts.AllowWrites || opts.AllowBillable
				if hints["readOnlyHint"] != !writes || hints["destructiveHint"] != writes || hints["idempotentHint"] != false || hints["openWorldHint"] != true {
					t.Errorf("%+v hologram_call hints = %s", opts, blob)
				}
			} else if hints["readOnlyHint"] != true || hints["destructiveHint"] != false || hints["openWorldHint"] != false {
				t.Errorf("%s hints = %s", tool.Name, blob)
			}
		}
	}
}
