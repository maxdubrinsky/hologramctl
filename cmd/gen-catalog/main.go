// Command gen-catalog keeps the embedded API catalogue in step with Hologram's
// published OpenAPI document.
//
//	go run ./cmd/gen-catalog              regenerate the catalogue from api/openapi.json
//	go run ./cmd/gen-catalog -fetch       download the live spec first, then regenerate
//	go run ./cmd/gen-catalog -check       fail if the catalogue is stale or unreviewed
//	go run ./cmd/gen-catalog -diff old.json
//	                                      report what changed for this tool between
//	                                      an older spec and api/openapi.json
//	go run ./cmd/gen-catalog -repaired out.json
//	                                      write -spec with known upstream defects
//	                                      fixed, for tools like oasdiff that cannot
//	                                      load it as published
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/maxdubrinsky/hologramctl/internal/spec"
)

const liveSpec = "https://dashboard.hologram.io/api/1/docs/openapi.json"

func main() {
	var (
		specPath = flag.String("spec", "api/openapi.json", "OpenAPI document to read")
		outPath  = flag.String("out", "internal/catalog/operations.json", "catalogue to write")
		fetch    = flag.Bool("fetch", false, "download the live spec to -spec before generating")
		url      = flag.String("url", liveSpec, "where -fetch downloads from")
		check    = flag.Bool("check", false, "verify the catalogue matches -spec and every operation is reviewed; write nothing")
		diff     = flag.String("diff", "", "older spec to compare -spec against; prints a Markdown report")
		repaired = flag.String("repaired", "", "write -spec with known defects repaired to this path, and exit")
	)
	flag.Parse()

	if *repaired != "" {
		if err := writeRepaired(*specPath, *repaired); err != nil {
			fmt.Fprintln(os.Stderr, "gen-catalog:", err)
			os.Exit(1)
		}
		return
	}

	if err := run(*specPath, *outPath, *fetch, *url, *check, *diff); err != nil {
		fmt.Fprintln(os.Stderr, "gen-catalog:", err)
		os.Exit(1)
	}
}

func run(specPath, outPath string, fetch bool, url string, check bool, diffBase string) error {
	if fetch {
		if err := download(url, specPath); err != nil {
			return err
		}
	}

	raw, err := os.ReadFile(specPath)
	if err != nil {
		return err
	}

	if diffBase != "" {
		oldRaw, err := os.ReadFile(diffBase)
		if err != nil {
			return err
		}
		oldOps, err := generate(oldRaw, false)
		if err != nil {
			return fmt.Errorf("%s: %w", diffBase, err)
		}
		newOps, err := generate(raw, false)
		if err != nil {
			return fmt.Errorf("%s: %w", specPath, err)
		}
		r := compare(oldOps, newOps)
		fmt.Print(r.Markdown())
		return nil
	}

	ops, err := generate(raw, true)
	if err != nil {
		return err
	}
	blob, err := encode(ops)
	if err != nil {
		return err
	}

	if check {
		current, err := os.ReadFile(outPath)
		if err != nil {
			return err
		}
		if !bytes.Equal(current, blob) {
			return fmt.Errorf("%s is out of date with %s; run: go run ./cmd/gen-catalog", outPath, specPath)
		}
		fmt.Fprintf(os.Stderr, "gen-catalog: %d operations, catalogue up to date\n", len(ops))
		return nil
	}

	if err := os.WriteFile(outPath, blob, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "gen-catalog: wrote %d operations to %s\n", len(ops), outPath)
	return nil
}

// download fetches the spec and writes it in canonical form: sorted keys,
// two-space indent. Hologram's file is minified with unstable key order, and a
// canonical copy is what makes the drift check's git diff readable.
func download(url, path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "hologramctl-gen-catalog")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetching %s: HTTP %d", url, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	canonical, err := canonicalJSON(body)
	if err != nil {
		return fmt.Errorf("%s is not valid JSON: %w", url, err)
	}
	return os.WriteFile(path, canonical, 0o644)
}

func writeRepaired(specPath, out string) error {
	raw, err := os.ReadFile(specPath)
	if err != nil {
		return err
	}
	fixed, notes, err := spec.Repair(raw)
	if err != nil {
		return err
	}
	for _, n := range notes {
		fmt.Fprintf(os.Stderr, "gen-catalog: repaired %s\n", n)
	}
	canonical, err := canonicalJSON(fixed)
	if err != nil {
		return err
	}
	return os.WriteFile(out, canonical, 0o644)
}

func canonicalJSON(b []byte) ([]byte, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func encode(v any) ([]byte, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
