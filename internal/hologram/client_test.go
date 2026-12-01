package hologram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maxdubrinsky/hologramctl/internal/catalog"
)

func newTestClient(t *testing.T, h http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := New("test-key", srv.URL+"/api/1")
	c.RetryWait = time.Millisecond
	return c, srv
}

func TestAuthAndEnvelope(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "apikey" || pass != "test-key" {
			t.Errorf("basic auth = %q %q %v", user, pass, ok)
		}
		if r.URL.Path != "/api/1/devices/42" {
			t.Errorf("path = %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"success":true,"data":{"id":42},"limit":1}`)
	})
	resp, err := c.Do(context.Background(), "GET", "/devices/42", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.Data) != `{"id":42}` {
		t.Errorf("data = %s", resp.Data)
	}
	if string(resp.Extra["limit"]) != "1" {
		t.Errorf("extra = %v", resp.Extra)
	}
}

func TestErrors(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/1/forbidden":
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"success":false,"error":"Not allowed"}`)
		case "/api/1/badkey":
			// What Hologram actually returns for an unknown key.
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"success":false,"error":"Invalid API Key"}`)
		case "/api/1/soft":
			fmt.Fprint(w, `{"success":false,"error":"Invalid device"}`)
		case "/api/1/html":
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, `<html>bad gateway</html>`)
		}
	})
	ctx := context.Background()

	_, err := c.Do(ctx, "GET", "/forbidden", nil, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 403 || apiErr.Message != "Not allowed" {
		t.Errorf("403: %v", err)
	}
	if !strings.Contains(err.Error(), "Admin or Manager") {
		t.Errorf("403 error has no role hint: %v", err)
	}

	_, err = c.Do(ctx, "GET", "/badkey", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "key was rejected") || strings.Contains(err.Error(), "role") {
		t.Errorf("bad key 403 got the wrong hint: %v", err)
	}

	_, err = c.Do(ctx, "GET", "/soft", nil, nil)
	if !errors.As(err, &apiErr) || apiErr.Message != "Invalid device" {
		t.Errorf("success:false with 200: %v", err)
	}

	_, err = c.Do(ctx, "GET", "/html", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "502") {
		t.Errorf("502: %v", err)
	}
}

func TestErrorsNeverContainKey(t *testing.T) {
	c := New("super-secret-key", "http://127.0.0.1:1/api/1")
	c.HTTP = &http.Client{Timeout: time.Second}
	_, err := c.Do(context.Background(), "GET", "/devices", nil, nil)
	if err == nil {
		t.Fatal("expected a connection error")
	}
	if strings.Contains(err.Error(), "super-secret-key") {
		t.Errorf("error leaks the key: %v", err)
	}
}

func TestRetriesRateLimit(t *testing.T) {
	var calls atomic.Int32
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"success":false,"error":"API rate limit exceeded"}`)
			return
		}
		fmt.Fprint(w, `{"success":true,"data":[]}`)
	})
	if _, err := c.Do(context.Background(), "GET", "/devices", nil, nil); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Errorf("calls = %d, want 3", calls.Load())
	}

	calls.Store(-100)
	c.MaxRetries = 1
	_, err := c.Do(context.Background(), "GET", "/devices", nil, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 429 {
		t.Errorf("exhausted retries: %v", err)
	}
}

func TestJSONBody(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("content-type = %s", r.Header.Get("Content-Type"))
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["state"] != "pause" {
			t.Errorf("body = %v", body)
		}
		fmt.Fprint(w, `{"success":true,"data":{}}`)
	})
	if _, err := c.Do(context.Background(), "POST", "/devices/1/state", nil, map[string]any{"state": "pause"}); err != nil {
		t.Fatal(err)
	}
}

func TestCSVPassthrough(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		fmt.Fprint(w, "a,b\n1,2\n")
	})
	resp, err := c.Do(context.Background(), "GET", "/organizations/1/statements/2/csv", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.Text) != "a,b\n1,2\n" {
		t.Errorf("text = %q", resp.Text)
	}
}

func TestRunFollowsPagination(t *testing.T) {
	var base string
	c, srv := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("startafter") {
		case "":
			fmt.Fprintf(w, `{"success":true,"data":[{"id":3},{"id":2}],"continues":true,"links":{"next":"%s/api/1/devices?limit=2&startafter=2"}}`, base)
		case "2":
			// A stale API used to return the same next link forever; Run must
			// stop on it rather than loop.
			fmt.Fprintf(w, `{"success":true,"data":[{"id":1}],"continues":true,"links":{"next":"%s/api/1/devices?limit=2&startafter=2"}}`, base)
		}
	})
	base = srv.URL

	req := &catalog.Request{Method: "GET", Path: "/devices", Query: map[string][]string{"limit": {"2"}}}
	resp, err := c.Run(context.Background(), req, true, 10)
	if err != nil {
		t.Fatal(err)
	}
	var items []map[string]int
	_ = json.Unmarshal(resp.Data, &items)
	if len(items) != 3 {
		t.Errorf("items = %v", items)
	}
	if resp.Next != "" {
		t.Errorf("merged response still has next: %s", resp.Next)
	}
}

func TestRefusesOffHostNext(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"success":true,"data":[{"id":1}],"continues":true,"links":{"next":"https://evil.example/api/1/devices"}}`)
	})
	req := &catalog.Request{Method: "GET", Path: "/devices"}
	_, err := c.Run(context.Background(), req, true, 10)
	if err == nil || !strings.Contains(err.Error(), "refusing to send credentials") {
		t.Errorf("err = %v", err)
	}
}
