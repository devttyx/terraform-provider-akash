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

const maxAttempts = 4

type Client struct {
	BaseURL    string
	APIKey     string
	UserAgent  string
	HTTPClient *http.Client

	backoff time.Duration
}

func New(baseURL, apiKey, userAgent string, timeout time.Duration) *Client {
	return &Client{
		BaseURL:    strings.TrimSuffix(baseURL, "/"),
		APIKey:     apiKey,
		UserAgent:  userAgent,
		HTTPClient: &http.Client{Timeout: timeout},
		backoff:    500 * time.Millisecond,
	}
}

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
		if !retryable(method, lastErr) {
			return lastErr
		}
	}
	return lastErr
}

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
	return json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(out)
}

// maxBody caps how much of a 2xx response is read; the providers list is the
// largest legitimate response and fits with a wide margin.
const maxBody = 8 << 20

// POSTs here (create deployment/lease) are not idempotent and spend escrow: a
// 5xx or timeout may arrive after the server already processed the request, so
// a retry could create a second billed resource. For POST only 429 — an
// explicit rejection before processing — is safe to retry.
func retryable(method string, err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		if apiErr.StatusCode == http.StatusTooManyRequests {
			return true
		}
		return method != http.MethodPost && apiErr.StatusCode >= 500
	}
	var netErr net.Error
	return method != http.MethodPost && errors.As(err, &netErr) && netErr.Timeout()
}

const redacted = "[REDACTED]"

func (c *Client) redact(err error) error {
	if err == nil || c.APIKey == "" {
		return err
	}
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

type APIError struct {
	StatusCode int
	Kind       string `json:"error"`
	Message    string `json:"message"`
	Code       string `json:"code"`
	Type       string `json:"type"`
}

func (e *APIError) Error() string {
	return fmt.Sprintf("akash api: %d %s: %s", e.StatusCode, http.StatusText(e.StatusCode), e.Message)
}

const maxSnippet = 512

func newAPIError(resp *http.Response) *APIError {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxSnippet))
	apiErr := &APIError{StatusCode: resp.StatusCode}
	if json.Unmarshal(body, apiErr) != nil || apiErr.Message == "" {
		apiErr.Message = strings.TrimSpace(string(body))
	}
	return apiErr
}
