package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/maxdubrinsky/hologramctl/internal/catalog"
)

// The committed catalogue must be exactly what the committed spec generates,
// and every operation must be reviewed. This is the same check CI runs with
// -check, kept here so `go test ./...` catches it too.
func TestCatalogueMatchesSpec(t *testing.T) {
	raw, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	ops, err := generate(raw, true)
	if err != nil {
		t.Fatal(err)
	}
	want, err := encode(ops)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../../internal/catalog/operations.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("internal/catalog/operations.json is stale; run: go run ./cmd/gen-catalog")
	}
}

func TestUnreviewedOperationFailsStrict(t *testing.T) {
	spec := `{"openapi":"3.0.0","info":{"title":"t","version":"1"},"paths":{
		"/widgets":{"post":{"operationId":"createWidget","responses":{"200":{"description":"ok"}}}}}}`
	_, err := generate([]byte(spec), true)
	if err == nil || !strings.Contains(err.Error(), "createWidget") {
		t.Errorf("err = %v", err)
	}
	// Non-strict (the diff report) still describes it, guessing the worst.
	ops, err := generate([]byte(spec), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 || !ops[0].Billable {
		t.Errorf("ops = %+v", ops)
	}
}

func TestRepairListItems(t *testing.T) {
	spec := `{"openapi":"3.0.0","info":{"title":"t","version":"1"},"paths":{
		"/devices":{"get":{"operationId":"getDevices","responses":{"200":{"description":"ok",
		"content":{"application/json":{"schema":{"type":"object","properties":{"ids":{"type":"array","items":[]}}}}}}}}}}}`
	ops, err := generate([]byte(spec), false)
	if err != nil {
		t.Fatalf("defective spec did not load: %v", err)
	}
	if len(ops) != 1 {
		t.Errorf("ops = %d", len(ops))
	}
}

func op(name string, params ...catalog.Param) catalog.Operation {
	return catalog.Operation{Name: name, Method: "GET", Path: "/" + name, Kind: catalog.KindRead, Params: params}
}

func TestCompare(t *testing.T) {
	old := []catalog.Operation{
		op("gone"),
		op("getDevices",
			catalog.Param{Name: "limit", In: catalog.InQuery, Type: "integer"},
			catalog.Param{Name: "ids", In: catalog.InQuery, Type: "string"},
			catalog.Param{Name: "state", In: catalog.InQuery, Type: "string", Enum: []string{"a", "b"}},
		),
	}
	newer := []catalog.Operation{
		op("getDevices",
			catalog.Param{Name: "limit", In: catalog.InQuery, Type: "string"},
			catalog.Param{Name: "state", In: catalog.InQuery, Type: "string", Enum: []string{"a"}},
			catalog.Param{Name: "orgid", In: catalog.InQuery, Type: "integer", Required: true},
			catalog.Param{Name: "slim", In: catalog.InQuery, Type: "boolean"},
		),
		op("brandNewThing"),
	}
	r := compare(old, newer)
	md := r.Markdown()
	for _, want := range []string{
		"`gone` (GET /gone) was removed",
		"`getDevices`: query parameter `ids` was removed",
		"`getDevices`: parameter `limit` changed type from integer to string",
		"`getDevices`: parameter `state` no longer accepts b",
		"`getDevices`: new required query parameter `orgid`",
		"`getDevices`: new optional query parameter `slim`",
		"`brandNewThing`",
		"Needs classification",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("report missing %q:\n%s", want, md)
		}
	}
	if len(r.Breaking) != 5 {
		t.Errorf("breaking = %d: %v", len(r.Breaking), r.Breaking)
	}
}
