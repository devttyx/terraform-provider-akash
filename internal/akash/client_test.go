package akash

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRequestHeaders(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "secret-key", "terraform-provider-akash/0.1.0", time.Second)
	if err := c.do(context.Background(), http.MethodGet, "/v1/deployments/123", nil, nil); err != nil {
		t.Fatalf("do: %v", err)
	}

	for _, tc := range []struct{ header, want string }{
		{"X-Api-Key", "secret-key"},
		{"User-Agent", "terraform-provider-akash/0.1.0"},
		{"Accept", "application/json"},
	} {
		if g := got.Get(tc.header); g != tc.want {
			t.Errorf("%s = %q, want %q", tc.header, g, tc.want)
		}
	}
	if g := got.Get("Content-Type"); g != "" {
		t.Errorf("Content-Type = %q on a bodyless GET, want unset", g)
	}
}

func TestRequestBodyIsJSON(t *testing.T) {
	var (
		gotType string
		gotBody []byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotType = r.Header.Get("Content-Type")
		gotBody, _ = io.ReadAll(r.Body)
		w.Write([]byte(`{"data":{"dseq":"42"}}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "k", "ua", time.Second)
	var out struct {
		Data struct {
			Dseq string `json:"dseq"`
		} `json:"data"`
	}
	body := map[string]any{"sdl": "version: \"2.0\""}
	if err := c.do(context.Background(), http.MethodPost, "/v1/deployments", body, &out); err != nil {
		t.Fatalf("do: %v", err)
	}

	if gotType != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", gotType)
	}
	if want := `{"sdl":"version: \"2.0\""}`; strings.TrimSpace(string(gotBody)) != want {
		t.Errorf("body = %s, want %s", gotBody, want)
	}
	if out.Data.Dseq != "42" {
		t.Errorf("decoded dseq = %q, want 42", out.Data.Dseq)
	}
}

func TestErrorResponseIsTyped(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		body     string
		wantMsg  string
		wantCode string
	}{
		{
			name:     "structured api error",
			status:   http.StatusNotFound,
			body:     `{"error":"NotFoundError","message":"Deployment not found","code":"not_found","type":"client_error"}`,
			wantMsg:  "Deployment not found",
			wantCode: "not_found",
		},
		{
			name:    "unparseable body falls back to a snippet",
			status:  http.StatusBadGateway,
			body:    "<html>upstream exploded</html>",
			wantMsg: "<html>upstream exploded</html>",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c := New(srv.URL, "k", "ua", time.Second)
			err := c.do(context.Background(), http.MethodGet, "/v1/deployments/1", nil, nil)

			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("err = %v, want *APIError", err)
			}
			if apiErr.StatusCode != tc.status {
				t.Errorf("StatusCode = %d, want %d", apiErr.StatusCode, tc.status)
			}
			if apiErr.Message != tc.wantMsg {
				t.Errorf("Message = %q, want %q", apiErr.Message, tc.wantMsg)
			}
			if apiErr.Code != tc.wantCode {
				t.Errorf("Code = %q, want %q", apiErr.Code, tc.wantCode)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("Error() = %q, want it to contain %q", err, tc.wantMsg)
			}
		})
	}
}

func TestRetryClassification(t *testing.T) {
	tests := []struct {
		name        string
		method      string
		status      int
		wantCalls   int
		wantSuccess bool
	}{
		{name: "429 is retried", status: http.StatusTooManyRequests, wantCalls: maxAttempts},
		{name: "500 is retried", status: http.StatusInternalServerError, wantCalls: maxAttempts},
		{name: "502 is retried", status: http.StatusBadGateway, wantCalls: maxAttempts},
		{name: "503 is retried", status: http.StatusServiceUnavailable, wantCalls: maxAttempts},
		{name: "400 is not retried", status: http.StatusBadRequest, wantCalls: 1},
		{name: "401 is not retried", status: http.StatusUnauthorized, wantCalls: 1},
		{name: "403 is not retried", status: http.StatusForbidden, wantCalls: 1},
		{name: "404 is not retried", status: http.StatusNotFound, wantCalls: 1},
		{name: "422 is not retried", status: http.StatusUnprocessableEntity, wantCalls: 1},
		{name: "200 is not retried", status: http.StatusOK, wantCalls: 1, wantSuccess: true},
		{name: "POST 429 is retried", method: http.MethodPost, status: http.StatusTooManyRequests, wantCalls: maxAttempts},
		{name: "POST 500 is not retried", method: http.MethodPost, status: http.StatusInternalServerError, wantCalls: 1},
		{name: "POST 503 is not retried", method: http.MethodPost, status: http.StatusServiceUnavailable, wantCalls: 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(tc.status)
				w.Write([]byte(`{"message":"nope"}`))
			}))
			defer srv.Close()

			method := tc.method
			if method == "" {
				method = http.MethodGet
			}
			c := New(srv.URL, "k", "ua", time.Second)
			c.backoff = time.Millisecond
			err := c.do(context.Background(), method, "/v1/deployments", nil, nil)

			if gotSuccess := err == nil; gotSuccess != tc.wantSuccess {
				t.Errorf("err = %v, want success=%v", err, tc.wantSuccess)
			}
			if calls != tc.wantCalls {
				t.Errorf("server calls = %d, want %d", calls, tc.wantCalls)
			}
		})
	}
}

func TestRetriesRecoverAfterTransientFailure(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(`{"data":{"dseq":"7"}}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "k", "ua", time.Second)
	c.backoff = time.Millisecond

	var out struct {
		Data struct {
			Dseq string `json:"dseq"`
		} `json:"data"`
	}
	if err := c.do(context.Background(), http.MethodPost, "/v1/deployments", map[string]any{"a": 1}, &out); err != nil {
		t.Fatalf("do: %v", err)
	}
	if calls != 3 {
		t.Errorf("server calls = %d, want 3", calls)
	}
	if out.Data.Dseq != "7" {
		t.Errorf("dseq = %q, want 7 (request body must survive a retry)", out.Data.Dseq)
	}
}

func TestBackoffDelayGrowsAndJitters(t *testing.T) {
	const base = 100 * time.Millisecond

	for attempt := 1; attempt <= 3; attempt++ {
		window := base << (attempt - 1)
		seen := map[time.Duration]bool{}
		for range 100 {
			d := backoffDelay(base, attempt)
			if d < window/2 || d >= window {
				t.Fatalf("attempt %d: delay %v outside [%v,%v)", attempt, d, window/2, window)
			}
			seen[d] = true
		}
		if len(seen) < 2 {
			t.Errorf("attempt %d: delay never varied, want jitter", attempt)
		}
	}
}

func TestNetworkTimeoutIsRetried(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(50 * time.Millisecond)
	}))
	defer srv.Close()

	c := New(srv.URL, "k", "ua", 5*time.Millisecond)
	c.backoff = time.Millisecond

	err := c.do(context.Background(), http.MethodGet, "/v1/deployments", nil, nil)
	if err == nil {
		t.Fatal("do returned nil, want a timeout error")
	}
	if got := calls.Load(); got != maxAttempts {
		t.Errorf("server calls = %d, want %d", got, maxAttempts)
	}
}

func TestPostTimeoutIsNotRetried(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(50 * time.Millisecond)
	}))
	defer srv.Close()

	c := New(srv.URL, "k", "ua", 5*time.Millisecond)
	c.backoff = time.Millisecond

	err := c.do(context.Background(), http.MethodPost, "/v1/deployments", map[string]any{"a": 1}, nil)
	if err == nil {
		t.Fatal("do returned nil, want a timeout error")
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("server calls = %d, want 1 (a timed-out POST may already have been processed)", got)
	}
}

type countingTransport struct {
	calls int
	inner http.RoundTripper
}

func (t *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	t.calls++
	return t.inner.RoundTrip(r)
}

func TestContextCancellation(t *testing.T) {
	t.Run("already cancelled issues no request", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(`{}`))
		}))
		defer srv.Close()

		rt := &countingTransport{inner: http.DefaultTransport}
		c := New(srv.URL, "k", "ua", time.Second)
		c.HTTPClient.Transport = rt

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		err := c.do(ctx, http.MethodGet, "/v1/deployments", nil, nil)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
		if rt.calls != 0 {
			t.Errorf("requests sent = %d, want 0", rt.calls)
		}
	})

	t.Run("cancelled during backoff stops retrying", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		c := New(srv.URL, "k", "ua", time.Second)
		c.backoff = 2 * time.Second

		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(20*time.Millisecond, cancel)

		start := time.Now()
		err := c.do(ctx, http.MethodGet, "/v1/deployments", nil, nil)
		elapsed := time.Since(start)

		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
		if calls != 1 {
			t.Errorf("server calls = %d, want 1", calls)
		}
		if elapsed >= time.Second {
			t.Errorf("do took %v, want it to abandon the backoff immediately", elapsed)
		}
	})
}

func TestAPIKeyIsRedactedFromErrors(t *testing.T) {
	const key = "sk-live-do-not-leak-1234567890"

	t.Run("echoed back in an error body", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":"UnauthorizedError","message":"Invalid API key: ` + key + `","code":"unauthorized"}`))
		}))
		defer srv.Close()

		c := New(srv.URL, key, "ua", time.Second)
		err := c.do(context.Background(), http.MethodGet, "/v1/deployments", nil, nil)
		if err == nil {
			t.Fatal("do returned nil, want an error")
		}
		if strings.Contains(err.Error(), key) {
			t.Errorf("Error() leaked the api key: %s", err)
		}

		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("err = %v, redaction must preserve *APIError", err)
		}
		if strings.Contains(apiErr.Message, key) {
			t.Errorf("APIError.Message leaked the api key: %s", apiErr.Message)
		}
		if apiErr.StatusCode != http.StatusUnauthorized {
			t.Errorf("StatusCode = %d, want 401", apiErr.StatusCode)
		}
	})

	t.Run("embedded in a misconfigured endpoint", func(t *testing.T) {
		c := New("http://127.0.0.1:1/?token="+key, key, "ua", time.Second)
		c.backoff = time.Millisecond

		err := c.do(context.Background(), http.MethodGet, "/v1/deployments", nil, nil)
		if err == nil {
			t.Fatal("do returned nil, want a connection error")
		}
		if strings.Contains(err.Error(), key) {
			t.Errorf("Error() leaked the api key: %s", err)
		}
	})
}
