package contract

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/maxdubrinsky/hologramctl/internal/catalog"
	"github.com/maxdubrinsky/hologramctl/internal/hologram"
	"github.com/maxdubrinsky/hologramctl/internal/spec"
)

func loadChecker(t *testing.T, endpoint, key string) *Checker {
	t.Helper()
	raw, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, _, err := spec.Load(raw)
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(doc, endpoint, key)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestLive validates real responses from the Hologram API against the spec.
// It needs a key, so it skips unless HOLOGRAM_API_KEY is set; CI runs it on a
// schedule with a repository secret.
func TestLive(t *testing.T) {
	key := os.Getenv("HOLOGRAM_API_KEY")
	if key == "" {
		t.Skip("HOLOGRAM_API_KEY not set; skipping the live contract check")
	}
	endpoint := os.Getenv("HOLOGRAM_ENDPOINT")
	if endpoint == "" {
		endpoint = hologram.DefaultEndpoint
	}
	c := loadChecker(t, endpoint, key)
	c.OrgID = os.Getenv("HOLOGRAM_ORGID")
	if c.OrgID != "" {
		t.Logf("scoped to organization %s", c.OrgID)
	}

	results := c.Run(context.Background(), Probes())
	failed := 0
	for _, r := range results {
		switch {
		case r.Skipped != "":
			t.Logf("SKIP %s: %s", r.Operation, r.Skipped)
		case len(r.New()) > 0:
			failed++
			t.Errorf("FAIL %s (%s): response does not match the spec:\n  %s", r.Operation, r.Request, strings.Join(r.New(), "\n  "))
		case len(r.KnownProblems()) > 0:
			t.Logf("KNOWN %s (%s):\n  %s", r.Operation, r.Request, strings.Join(r.KnownProblems(), "\n  "))
		default:
			t.Logf("ok   %s (%s)", r.Operation, r.Request)
		}
	}
	for _, d := range Unseen(results) {
		t.Errorf("STALE known deviation for %s no longer occurs; remove it from internal/contract/known.go: %s", d.Operation, d.Note)
	}
	if failed > 0 {
		t.Logf("%d operation(s) answered differently from their documented schema", failed)
	}
}

// Every probe must be a catalogued read, so the sweep can never change an
// account, and its path must match the operation's.
func TestProbesAreReads(t *testing.T) {
	for _, p := range Probes() {
		o, ok := catalog.Lookup(p.Operation)
		if !ok {
			t.Errorf("probe %s is not in the catalogue", p.Operation)
			continue
		}
		if o.Kind != catalog.KindRead || o.Method != "GET" || o.Sensitive {
			t.Errorf("probe %s is %s %s; probes must be plain reads", p.Operation, o.Method, o.Kind)
		}
		if o.Path != p.Path {
			t.Errorf("probe %s path %s, catalogue says %s", p.Operation, p.Path, o.Path)
		}
	}
}

// The validator itself must catch drift: a response whose field has the wrong
// type fails, a matching one passes.
func TestCatchesSchemaDrift(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/1/devices/count":
			fmt.Fprint(w, `{"success":true,"data":"lots"}`)
		case "/api/1/devices/tags":
			fmt.Fprint(w, `{"success":true,"data":{"tags":[]}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer api.Close()

	c := loadChecker(t, api.URL+"/api/1", "k")
	results := c.Run(context.Background(), []Probe{
		{Operation: "getDeviceCount", Path: "/devices/count"},
		{Operation: "getDeviceTags", Path: "/devices/tags"},
		{Operation: "getDevice", Path: "/devices/{deviceId}"},
	})

	if results[0].OK() {
		t.Errorf("a string where the spec documents a count passed validation")
	}
	if !results[1].OK() {
		t.Errorf("valid tags response failed: %v", results[1].Problems)
	}
	if results[2].Skipped == "" {
		t.Errorf("probe with an unlearned placeholder ran anyway")
	}
}

// HOLOGRAM_ORGID must reach every probe that filters by org, and seed the
// {orgId} path placeholder ahead of whatever listOrganizations returns first.
func TestOrgScoping(t *testing.T) {
	var seen []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path+"?"+r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/1/organizations" {
			fmt.Fprint(w, `{"success":true,"data":[{"id":1}]}`)
			return
		}
		fmt.Fprint(w, `{"success":true,"data":[]}`)
	}))
	defer api.Close()

	c := loadChecker(t, api.URL+"/api/1", "k")
	c.OrgID = "42"
	c.Run(context.Background(), []Probe{
		{Operation: "listOrganizations", Path: "/organizations", Learn: firstID("orgId")},
		{Operation: "getOrganization", Path: "/organizations/{orgId}"},
		{Operation: "getDevices", Path: "/devices"},
		{Operation: "getPlans", Path: "/plans"},
	})
	want := map[string]bool{
		"/api/1/organizations/42?": true,
		"/api/1/devices?orgid=42":  true,
	}
	for _, s := range seen {
		delete(want, s)
	}
	if len(want) > 0 {
		t.Errorf("missing requests %v; saw %v", want, seen)
	}
}

func TestKnownDeviations(t *testing.T) {
	r := Result{Operation: "getCurrentUser", Problems: []string{
		`/data/registered: string doesn't match the format "date-time" (pattern ...)`,
		`/data/id: value must be an integer`,
	}}
	if got := r.New(); len(got) != 1 || !strings.Contains(got[0], "/data/id") {
		t.Errorf("new = %v", got)
	}
	if len(r.KnownProblems()) != 1 {
		t.Errorf("known = %v", r.KnownProblems())
	}
	// A known deviation that stops happening is flagged as stale.
	clean := []Result{{Operation: "getCurrentUser"}}
	if len(Unseen(clean)) != 1 {
		t.Errorf("stale deviation not reported")
	}
	if len(Unseen([]Result{r})) != 0 {
		t.Errorf("occurring deviation reported as stale")
	}
}
