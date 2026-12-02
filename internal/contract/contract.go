// Package contract checks the live Hologram API against its published spec.
//
// The spec says what each endpoint returns; this package calls read-only
// endpoints with a real key and validates the answers against the response
// schemas, so a field that changes type, disappears, or turns null shows up
// as a failed check rather than as a bug report from a user.
package contract

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"

	"github.com/maxdubrinsky/hologramctl/internal/catalog"
)

// Probe is one read-only request to check. Path may contain {name}
// placeholders, filled from values learned by earlier probes.
type Probe struct {
	Operation string
	Path      string
	Query     url.Values
	// Learn extracts values from the response data for later probes, e.g.
	// the first device's ID.
	Learn func(data any, into map[string]string)
	// Needs lists learned values the probe requires even though its path
	// does not use them, for endpoints that misbehave on an empty account.
	Needs []string
}

// Result is the outcome of one probe.
type Result struct {
	Operation string
	Request   string
	Status    int
	// Skipped explains why the probe did not run, e.g. a value it needed
	// was not found because the account has no SIMs.
	Skipped string
	// Problems lists every way the response departs from the spec.
	Problems []string
}

// OK reports whether the response matched the spec.
func (r Result) OK() bool { return r.Skipped == "" && len(r.Problems) == 0 }

// Checker validates live responses against a spec.
type Checker struct {
	doc    *openapi3.T
	router routers.Router
	// specBase is the server URL from the spec, used to route requests to
	// their operation regardless of which endpoint they were actually sent
	// to.
	specBase *url.URL
	// Endpoint is the API base URL requests go to.
	Endpoint string
	APIKey   string
	// OrgID scopes the sweep to one organization: it is sent as the orgid
	// filter on every probe whose operation takes one, and seeds {orgId}.
	// Without it the API answers for the key owner's personal organization,
	// which may hold no SIMs at all.
	OrgID string
	HTTP  *http.Client
}

// New builds a checker for a loaded spec.
func New(doc *openapi3.T, endpoint, apiKey string) (*Checker, error) {
	if len(doc.Servers) == 0 {
		return nil, fmt.Errorf("spec has no servers entry to route against")
	}
	specBase, err := url.Parse(doc.Servers[0].URL)
	if err != nil {
		return nil, err
	}
	router, err := gorillamux.NewRouter(doc)
	if err != nil {
		return nil, fmt.Errorf("building router: %w", err)
	}
	return &Checker{
		doc:      doc,
		router:   router,
		specBase: specBase,
		Endpoint: strings.TrimSuffix(endpoint, "/"),
		APIKey:   apiKey,
		HTTP:     http.DefaultClient,
	}, nil
}

// Run executes the probes in order and validates each response.
func (c *Checker) Run(ctx context.Context, probes []Probe) []Result {
	learned := map[string]string{}
	if c.OrgID != "" {
		learned["orgId"] = c.OrgID
	}
	var out []Result
	for _, p := range probes {
		out = append(out, c.run(ctx, p, learned))
	}
	return out
}

func (c *Checker) run(ctx context.Context, p Probe, learned map[string]string) Result {
	res := Result{Operation: p.Operation}
	for _, name := range p.Needs {
		if _, ok := learned[name]; !ok {
			res.Skipped = fmt.Sprintf("needs a %s, and earlier probes found none", name)
			return res
		}
	}

	path := p.Path
	for {
		start := strings.Index(path, "{")
		if start < 0 {
			break
		}
		end := strings.Index(path[start:], "}")
		if end < 0 {
			break
		}
		name := path[start+1 : start+end]
		v, ok := learned[name]
		if !ok {
			res.Skipped = fmt.Sprintf("no %s learned from earlier probes", name)
			return res
		}
		path = path[:start] + url.PathEscape(v) + path[start+end+1:]
	}
	query := url.Values{}
	for k, vs := range p.Query {
		query[k] = vs
	}
	if c.OrgID != "" && query.Get("orgid") == "" {
		if o, ok := catalog.Lookup(p.Operation); ok {
			if prm, ok := o.Param("orgid"); ok && prm.In == catalog.InQuery {
				query.Set("orgid", c.OrgID)
			}
		}
	}

	target := c.Endpoint + path
	if q := query.Encode(); q != "" {
		target += "?" + q
	}
	res.Request = "GET " + path
	if q := query.Encode(); q != "" {
		res.Request += "?" + q
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		res.Problems = append(res.Problems, err.Error())
		return res
	}
	req.SetBasicAuth("apikey", c.APIKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "hologramctl-contract")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		res.Problems = append(res.Problems, fmt.Sprintf("request failed: %v", err))
		return res
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	resp.Body.Close()
	if err != nil {
		res.Problems = append(res.Problems, fmt.Sprintf("reading body: %v", err))
		return res
	}
	res.Status = resp.StatusCode
	if resp.StatusCode != http.StatusOK {
		res.Problems = append(res.Problems, fmt.Sprintf("HTTP %d: %s", resp.StatusCode, snippet(body)))
		return res
	}

	res.Problems = append(res.Problems, c.validate(ctx, path, query, resp.StatusCode, resp.Header, body)...)

	if p.Learn != nil {
		var env struct {
			Data any `json:"data"`
		}
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		if dec.Decode(&env) == nil {
			p.Learn(env.Data, learned)
		}
	}
	return res
}

// validate checks a response against the operation's documented schema for
// that status code.
func (c *Checker) validate(ctx context.Context, path string, query url.Values, status int, header http.Header, body []byte) []string {
	// Route against the spec's own server URL, whatever endpoint the request
	// actually went to.
	routed := *c.specBase
	routed.Path = strings.TrimSuffix(routed.Path, "/") + path
	routed.RawQuery = query.Encode()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, routed.String(), nil)
	if err != nil {
		return []string{err.Error()}
	}
	route, params, err := c.router.FindRoute(httpReq)
	if err != nil {
		return []string{fmt.Sprintf("no operation in the spec matches GET %s: %v", path, err)}
	}

	input := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{
			Request:    httpReq,
			PathParams: params,
			Route:      route,
		},
		Status: status,
		Header: header,
		Body:   io.NopCloser(bytes.NewReader(body)),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
			MultiError:            true,
		},
	}
	err = openapi3filter.ValidateResponse(ctx, input)
	if err == nil {
		return nil
	}
	return flatten(err)
}

func flatten(err error) []string {
	var out []string
	var walk func(error)
	walk = func(e error) {
		switch t := e.(type) {
		case openapi3.MultiError:
			for _, inner := range t {
				walk(inner)
			}
		case *openapi3filter.ResponseError:
			if t.Err != nil {
				walk(t.Err)
				return
			}
			out = append(out, t.Error())
		case *openapi3.SchemaError:
			ptr := "/" + strings.Join(t.JSONPointer(), "/")
			out = append(out, fmt.Sprintf("%s: %s", ptr, t.Reason))
		default:
			out = append(out, oneLine(e.Error()))
		}
	}
	walk(err)
	return out
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func snippet(b []byte) string {
	s := oneLine(string(b))
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}
