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

	failed := 0
	for _, r := range c.Run(context.Background(), Probes()) {
		switch {
		case r.Skipped != "":
			t.Logf("SKIP %s: %s", r.Operation, r.Skipped)
		case r.OK():
			t.Logf("ok   %s (%s)", r.Operation, r.Request)
		default:
			failed++
			t.Errorf("FAIL %s (%s): response does not match the spec:\n  %s", r.Operation, r.Request, strings.Join(r.Problems, "\n  "))
		}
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
