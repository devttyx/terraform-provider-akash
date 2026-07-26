// Package akash is the Akash Console API client: HTTP transport (auth, retry,
// redaction) plus the typed methods the provider calls.
package akash

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"time"
)

// maxAttempts bounds a single call: one try plus three retries.
const maxAttempts = 4

// Client talks to the Akash Console API. Construct it with New.
type Client struct {
	BaseURL    string
	APIKey     string
	UserAgent  string
	HTTPClient *http.Client

	// backoff is the first retry delay; it doubles per attempt. Unexported so
	// tests can shrink it — no caller has ever needed to tune it.
	backoff time.Duration
}

// New returns a Client with the default retry policy.
func New(baseURL, apiKey, userAgent string, timeout time.Duration) *Client {
	return &Client{
		BaseURL:    strings.TrimSuffix(baseURL, "/"),
		APIKey:     apiKey,
		UserAgent:  userAgent,
		HTTPClient: &http.Client{Timeout: timeout},
		backoff:    500 * time.Millisecond,
	}
}

// do issues one API call. body is JSON-encoded when non-nil; the response is
// decoded into out when non-nil. Every error leaves through redact, so the API
// key cannot reach a diagnostic, a log line, or a wrapped error.
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	return c.redact(c.send(ctx, method, path, body, out))
}

func (c *Client) send(ctx context.Context, method, path string, body, out any) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
	}

	var lastErr error
	for attempt := range maxAttempts {
		if attempt > 0 {
			if err := sleep(ctx, backoffDelay(c.backoff, attempt)); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("x-api-key", c.APIKey)
		req.Header.Set("User-Agent", c.UserAgent)
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}

		lastErr = c.attempt(req, out)
		if !retryable(lastErr) {
			return lastErr
		}
	}
	return lastErr
}

// attempt performs one request and decodes it. Retryability is decided from
// the error it returns, so the response body is always consumed here.
func (c *Client) attempt(req *http.Request, out any) error {
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return newAPIError(resp)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// retryable reports whether err is worth another attempt: rate limits, server-
// side faults and network timeouts are; client-side rejections (400/401/403/
// 404/422) and every other transport error are not.
//
// ponytail: a retried timeout on POST /v1/deployments can double-create a
// *billing* deployment, since a timeout hides whether the server accepted the
// first one. Upgrade path: reconcile by listing deployments after a retried
// create, or send an idempotency key once the API supports one.
func retryable(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusTooManyRequests || apiErr.StatusCode >= 500
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

const redacted = "[REDACTED]"

// redact scrubs the API key from an error's rendered text while keeping it
// unwrappable, so errors.As(*APIError) and errors.Is(context.Canceled) still
// work downstream.
func (c *Client) redact(err error) error {
	if err == nil || c.APIKey == "" {
		return err
	}
	// Scrub the field first: callers read Message directly for diagnostics.
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		apiErr.Message = strings.ReplaceAll(apiErr.Message, c.APIKey, redacted)
	}
	msg := strings.ReplaceAll(err.Error(), c.APIKey, redacted)
	if msg == err.Error() {
		return err
	}
	return redactedError{err: err, msg: msg}
}

type redactedError struct {
	err error
	msg string
}

func (e redactedError) Error() string { return e.msg }
func (e redactedError) Unwrap() error { return e.err }

// backoffDelay returns the wait before the given 1-based retry: the window
// doubles per attempt, and the delay lands in its upper half (equal-jitter),
// so retries spread out without any pair colliding on the same instant.
func backoffDelay(base time.Duration, attempt int) time.Duration {
	window := base << (attempt - 1)
	return window/2 + time.Duration(rand.Int64N(int64(window/2)))
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// APIError is a non-2xx Console API response. The API's error envelope is
// uniform ({error, message, code, type}); an unparseable body falls back to a
// snippet of the raw response.
type APIError struct {
	StatusCode int
	Kind       string `json:"error"` // e.g. "NotFoundError"
	Message    string `json:"message"`
	Code       string `json:"code"`
	Type       string `json:"type"`
}

func (e *APIError) Error() string {
	return fmt.Sprintf("akash api: %d %s: %s", e.StatusCode, http.StatusText(e.StatusCode), e.Message)
}

// maxSnippet caps how much of an unrecognised error body is echoed back.
const maxSnippet = 512

func newAPIError(resp *http.Response) *APIError {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxSnippet))
	apiErr := &APIError{StatusCode: resp.StatusCode}
	if json.Unmarshal(body, apiErr) != nil || apiErr.Message == "" {
		apiErr.Message = strings.TrimSpace(string(body))
	}
	return apiErr
}
