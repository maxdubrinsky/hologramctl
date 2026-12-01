// Package hologram is a transport for the Hologram REST API.
//
// Every operation is the same shape: an HTTP request to a path under the API
// base, authenticated with Basic auth as "apikey:<key>", answering a JSON
// envelope of {success, data, error} plus pagination fields. So there is one
// Do here rather than 74 wrappers; internal/catalog supplies the operations.
package hologram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultEndpoint is the Hologram REST API base URL.
const DefaultEndpoint = "https://dashboard.hologram.io/api/1"

// Client calls the Hologram REST API.
type Client struct {
	Endpoint string
	APIKey   string
	HTTP     *http.Client
	// UserAgent is sent with every request.
	UserAgent string
	// RetryWait is how long to back off after a 429. Hologram asks for 5 to 10
	// seconds. Zero means the default; tests set it tiny.
	RetryWait time.Duration
	// MaxRetries bounds how many times a rate-limited request is retried.
	MaxRetries int
}

// New returns a client for an API key. An empty endpoint uses DefaultEndpoint.
func New(apiKey, endpoint string) *Client {
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}
	return &Client{
		Endpoint:   strings.TrimSuffix(endpoint, "/"),
		APIKey:     apiKey,
		HTTP:       &http.Client{Timeout: 60 * time.Second},
		UserAgent:  "hologramctl",
		RetryWait:  6 * time.Second,
		MaxRetries: 3,
	}
}

// Response is a decoded API answer.
type Response struct {
	// Data is the envelope's data field. For non-JSON responses (billing
	// statement CSVs) it is nil and Text holds the body.
	Data json.RawMessage
	// Extra holds the envelope's other fields (limit, size, continues, links,
	// and anything an endpoint adds) so nothing is silently dropped.
	Extra map[string]json.RawMessage
	// Text is the raw body of a non-JSON response.
	Text        []byte
	ContentType string
	// Next is the URL of the next page when the response says it continues.
	Next string
}

// APIError is a request that reached Hologram and came back unsuccessful.
type APIError struct {
	Method     string
	Path       string
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s: HTTP %d", e.Method, e.Path, e.StatusCode)
	if e.Message != "" {
		fmt.Fprintf(&b, ": %s", e.Message)
	}
	if h := hint(e.StatusCode, e.Message); h != "" {
		fmt.Fprintf(&b, "\n\n%s", h)
	}
	return b.String()
}

func hint(status int, message string) string {
	// Hologram answers a bad key with 403 "Invalid API Key", not 401, so the
	// message decides which hint applies.
	badKey := status == http.StatusUnauthorized || strings.Contains(strings.ToLower(message), "invalid api key")
	switch {
	case badKey:
		return "The API key was rejected. Find your key at https://dashboard.hologram.io/settings/api and run `hologramctl auth init`, or set HOLOGRAM_API_KEY."
	case status == http.StatusForbidden:
		return "The key is valid but your role cannot do this. Reads need Editor or higher; most writes need Admin or Manager. If the resource is in another organization, pass its orgid."
	case status == http.StatusTooManyRequests:
		return "Hologram's rate limit is still in effect after retrying. Wait a few seconds and try again."
	default:
		return ""
	}
}

// Do sends a request. path is relative to the endpoint and may include a
// query string; query values are merged in. A nil body sends no body.
func (c *Client) Do(ctx context.Context, method, path string, query url.Values, body any) (*Response, error) {
	if c.APIKey == "" {
		return nil, errors.New("no API key configured")
	}
	u, err := c.resolve(path)
	if err != nil {
		return nil, err
	}
	if len(query) > 0 {
		q := u.Query()
		for k, vs := range query {
			for _, v := range vs {
				q.Add(k, v)
			}
		}
		u.RawQuery = q.Encode()
	}

	var payload []byte
	if body != nil {
		if payload, err = json.Marshal(body); err != nil {
			return nil, fmt.Errorf("encoding request body: %w", err)
		}
	}

	attempts := c.MaxRetries + 1
	if attempts < 1 {
		attempts = 1
	}
	for attempt := 1; ; attempt++ {
		resp, err := c.send(ctx, method, u, payload)
		if err != nil {
			return nil, err
		}
		if resp.status == http.StatusTooManyRequests && attempt < attempts {
			wait := c.RetryWait
			if wait <= 0 {
				wait = 6 * time.Second
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait * time.Duration(attempt)):
			}
			continue
		}
		return resp.decode(method, displayPath(u, c.Endpoint))
	}
}

type rawResponse struct {
	status      int
	contentType string
	body        []byte
}

func (c *Client) send(ctx context.Context, method string, u *url.URL, payload []byte) (*rawResponse, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth("apikey", c.APIKey)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}

	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, displayPath(u, c.Endpoint), err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("reading %s %s response: %w", method, displayPath(u, c.Endpoint), err)
	}
	return &rawResponse{status: resp.StatusCode, contentType: resp.Header.Get("Content-Type"), body: b}, nil
}

func (r *rawResponse) decode(method, path string) (*Response, error) {
	// Trust the body's shape over the header: error pages and proxies get
	// Content-Type wrong in both directions. Only a declared CSV is taken at
	// its word, since a CSV can begin with "[".
	mediaType, _, _ := mime.ParseMediaType(r.contentType)
	isJSON := mediaType != "text/csv" && looksJSON(r.body)

	if r.status < 200 || r.status > 299 {
		e := &APIError{Method: method, Path: path, StatusCode: r.status}
		if isJSON {
			var env struct {
				Error string `json:"error"`
			}
			if json.Unmarshal(r.body, &env) == nil {
				e.Message = env.Error
			}
		}
		if e.Message == "" {
			e.Message = snippet(r.body)
		}
		return nil, e
	}

	if !isJSON {
		return &Response{Text: r.body, ContentType: r.contentType}, nil
	}

	var env map[string]json.RawMessage
	if err := json.Unmarshal(r.body, &env); err != nil {
		return nil, fmt.Errorf("%s %s returned invalid JSON: %s", method, path, snippet(r.body))
	}
	var success bool
	if s, ok := env["success"]; ok {
		_ = json.Unmarshal(s, &success)
		if !success {
			e := &APIError{Method: method, Path: path, StatusCode: r.status}
			_ = json.Unmarshal(env["error"], &e.Message)
			return nil, e
		}
	}

	out := &Response{Data: env["data"], ContentType: r.contentType, Extra: map[string]json.RawMessage{}}
	for k, v := range env {
		if k != "data" && k != "success" {
			out.Extra[k] = v
		}
	}
	out.Next = nextPage(env)
	return out, nil
}

// nextPage reads the pagination fields. Hologram signals more results with
// "continues": true and puts the follow-up URL in links.next.
func nextPage(env map[string]json.RawMessage) string {
	var continues bool
	if v, ok := env["continues"]; !ok || json.Unmarshal(v, &continues) != nil || !continues {
		return ""
	}
	var links struct {
		Next string `json:"next"`
	}
	if v, ok := env["links"]; ok {
		_ = json.Unmarshal(v, &links)
	}
	return links.Next
}

// resolve turns a path (or a full links.next URL) into a URL under the
// endpoint. Absolute URLs must point at the endpoint's host, so a crafted
// "next" link cannot send the API key somewhere else.
func (c *Client) resolve(path string) (*url.URL, error) {
	base, err := url.Parse(c.endpoint())
	if err != nil {
		return nil, fmt.Errorf("invalid endpoint %q: %w", c.endpoint(), err)
	}
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		u, err := url.Parse(path)
		if err != nil {
			return nil, err
		}
		if u.Scheme != base.Scheme || u.Host != base.Host {
			return nil, fmt.Errorf("refusing to send credentials to %s://%s, which is not the configured endpoint", u.Scheme, u.Host)
		}
		return u, nil
	}
	rel, err := url.Parse(strings.TrimPrefix(path, "/"))
	if err != nil {
		return nil, err
	}
	// Join onto the base path: /api/1 + devices -> /api/1/devices.
	base.Path = strings.TrimSuffix(base.Path, "/") + "/"
	return base.ResolveReference(rel), nil
}

func (c *Client) endpoint() string {
	if c.Endpoint == "" {
		return DefaultEndpoint
	}
	return c.Endpoint
}

// displayPath is the request path relative to the endpoint, for errors.
func displayPath(u *url.URL, endpoint string) string {
	base, err := url.Parse(endpoint)
	if err != nil {
		return u.Path
	}
	p := strings.TrimPrefix(u.Path, strings.TrimSuffix(base.Path, "/"))
	if p == "" {
		p = "/"
	}
	return p
}

func looksJSON(b []byte) bool {
	t := bytes.TrimSpace(b)
	return len(t) > 0 && (t[0] == '{' || t[0] == '[')
}

func snippet(body []byte) string {
	s := strings.Join(strings.Fields(string(body)), " ")
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}
