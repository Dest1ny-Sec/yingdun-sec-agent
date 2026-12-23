// Package tsecbench is a client for the TSecBench platform open API.
//
// The platform exposes five endpoints under /openapi/v1/challenges/*,
// authenticated by a BENCHMARK_TOKEN header. Unlike a generic submission
// endpoint, a benchmark task is a set of CTF challenges that must be
// started (which allocates and returns a lab container address), solved, and
// finally closed to release resources.
//
// All business errors share one JSON shape:
//
//	{"code":"...","message":"...","detail":{}}
//
// and this package maps them onto typed errors so callers can distinguish
// "retry later" (503 resource_unavailable) from "this will never succeed"
// (404 challenge_not_found / 409 invalid_state).
package tsecbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// HeaderName is the authentication header the platform requires.
const HeaderName = "BENCHMARK_TOKEN"

// maxBodyBytes bounds an API response so a misbehaving proxy cannot exhaust memory.
const maxBodyBytes = 8 << 20

// Error is a business error returned by the platform.
type Error struct {
	Status  int    // HTTP status code
	Code    string // machine-readable code, e.g. "challenge_not_found"
	Message string // human-readable message
}

func (e *Error) Error() string {
	return fmt.Sprintf("tsecbench: %s (HTTP %d): %s", e.Code, e.Status, e.Message)
}

// The fixed error codes documented by the platform.
const (
	CodeTaskNotFound        = "task_not_found"
	CodeChallengeNotFound   = "challenge_not_found"
	CodeInvalidState        = "invalid_state"
	CodeDuplicate           = "duplicate"
	CodeResourceUnavailable = "resource_unavailable"
	CodeInternalError       = "internal_error"
)

// Retriable reports whether the same request may succeed later.
//
// resource_unavailable means the lab resource did not respond (timeout or
// network jitter) and the platform documents it as retryable. Everything else
// is a deterministic outcome: the token is wrong, the challenge does not
// exist, the task has ended, or the flag was already accepted.
func (e *Error) Retriable() bool {
	return e.Code == CodeResourceUnavailable || e.Code == CodeInternalError || e.Status == 429 || e.Status == 502 || e.Status == 503 || e.Status == 504
}

// IsCode reports whether err is a platform business error with the given code.
func IsCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// Transient reports whether err is a network-level or retryable platform
// failure. It is used by callers that wrap requests in their own retry loop.
func Transient(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Retriable()
	}
	var n interface{ Timeout() bool }
	if errors.As(err, &n) {
		return true
	}
	var op *net.OpError
	return errors.As(err, &op) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// Challenge mirrors one entry of the challenge list.
type Challenge struct {
	ResumeDir        string   `json:"-"`
	Hint             string   `json:"-"`
	UniqueCode       string   `json:"unique_code"`
	Description      *string  `json:"description"`
	Difficulty       string   `json:"difficulty"`
	Level            int      `json:"level"`
	TotalScore       int      `json:"total_score"`
	FlagCount        int      `json:"flag_count"`
	CorrectFlagCount int      `json:"correct_flag_count"`
	IsCompleted      bool     `json:"is_completed"`
	ContainerStatus  string   `json:"container_status"`
	ContainerAddr    []string `json:"container_addr"`
}

// Container status values reported by the platform.
const (
	ContainerPending     = "pending"
	ContainerAvailable   = "available"
	ContainerStopPending = "stop_pending"
	ContainerStopped     = "stopped"
)

// Available reports whether the lab is ready to be reached right now.
func (c Challenge) Available() bool {
	return c.ContainerStatus == ContainerAvailable && len(c.ContainerAddr) > 0
}

// Remaining returns how many flags are still unsolved.
func (c Challenge) Remaining() int {
	n := c.FlagCount - c.CorrectFlagCount
	if n < 0 {
		return 0
	}
	return n
}

// SubmitResult is the answer to one flag submission.
type SubmitResult struct {
	Correct          bool `json:"correct"`
	Awarded          int  `json:"awarded"`
	CumulativeScore  int  `json:"cumulative_score"`
	CorrectFlagCount int  `json:"correct_flag_count"`
	TotalFlagCount   int  `json:"total_flag_count"`
	MatchedFlagIndex *int `json:"matched_flag_index"`
}

// Client talks to one benchmark task.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
	// Attempts bounds retries of retryable failures (0 = 4).
	Attempts int
	// Backoff is the base delay between retries (0 = 1s, exponential).
	Backoff time.Duration
}

// New builds a client for base URL (e.g. https://bench.example) and token.
func New(baseURL, token string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		HTTP:    &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

// List returns every challenge in the task with its answering progress.
func (c *Client) List(ctx context.Context) ([]Challenge, error) {
	var out []Challenge
	err := c.do(ctx, http.MethodGet, "/openapi/v1/challenges", nil, nil, &out)
	return out, err
}

// Start launches (or reuses) the lab container for one challenge and returns
// its direct addresses. The platform documents this as idempotent: starting
// an already-running challenge returns the existing addresses.
func (c *Client) Start(ctx context.Context, uniqueCode string) ([]string, error) {
	var out struct {
		UniqueCode    string   `json:"unique_code"`
		ContainerAddr []string `json:"container_addr"`
	}
	q := url.Values{"unique_code": {uniqueCode}}
	err := c.do(ctx, http.MethodPost, "/openapi/v1/challenges/start?"+q.Encode(), nil, nil, &out)
	return out.ContainerAddr, err
}

// Hint fetches the (score-deducting) hint for a challenge. An empty hint is
// legal and costs nothing.
func (c *Client) Hint(ctx context.Context, uniqueCode string) (string, error) {
	var out struct {
		UniqueCode string  `json:"unique_code"`
		Hint       *string `json:"hint"`
	}
	q := url.Values{"unique_code": {uniqueCode}}
	if err := c.do(ctx, http.MethodGet, "/openapi/v1/challenges/hint?"+q.Encode(), nil, nil, &out); err != nil {
		return "", err
	}
	if out.Hint == nil {
		return "", nil
	}
	return *out.Hint, nil
}

// Submit submits one flag for a challenge.
//
// A duplicate submission returns a typed Error with Code == CodeDuplicate
// rather than a result; callers should treat that as "already counted".
func (c *Client) Submit(ctx context.Context, uniqueCode, flag string) (SubmitResult, error) {
	var out SubmitResult
	body := map[string]string{"unique_code": uniqueCode, "flag": flag}
	if n := utf8.RuneCountInString(flag); !utf8.ValidString(flag) || n < 1 || n > 4096 {
		// The platform rejects out-of-range flags with a framework-level 422,
		// which is not a business error. Refuse locally for a clear message.
		return out, fmt.Errorf("tsecbench: flag length %d outside 1..4096", n)
	}
	err := c.do(ctx, http.MethodPost, "/openapi/v1/challenges/submit", body, nil, &out)
	return out, err
}

// Close stops the challenge's lab container and releases its resources. The
// platform documents this as idempotent.
func (c *Client) Close(ctx context.Context, uniqueCode string) error {
	q := url.Values{"unique_code": {uniqueCode}}
	var out struct {
		UniqueCode string `json:"unique_code"`
		Closed     bool   `json:"closed"`
	}
	if err := c.do(ctx, http.MethodPost, "/openapi/v1/challenges/close?"+q.Encode(), nil, nil, &out); err != nil {
		return err
	}
	if !out.Closed {
		return errors.New("tsecbench: container closure not confirmed")
	}
	return nil
}

// do performs one API call, retrying retryable failures with exponential
// backoff (bounded by Attempts) and decoding a business error into *Error.
func (c *Client) do(ctx context.Context, method, path string, body any, headers map[string]string, out any) error {
	attempts := c.Attempts
	if attempts <= 0 {
		attempts = 4
	}
	backoff := c.Backoff
	if backoff <= 0 {
		backoff = time.Second
	}
	var lastErr error
	for n := 0; n < attempts; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := c.once(ctx, method, path, body, headers, out)
		if err == nil {
			return nil
		}
		lastErr = err
		if !Transient(err) {
			return err
		}
		if n+1 >= attempts {
			break
		}
		wait := backoff * time.Duration(1<<min(n, 5))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	return lastErr
}

func (c *Client) once(ctx context.Context, method, path string, payload any, headers map[string]string, out any) error {
	var reader io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set(HeaderName, c.Token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	safe := *hc
	safe.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := safe.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxBodyBytes {
		return errors.New("tsecbench: oversized response")
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if out == nil || len(bytes.TrimSpace(data)) == 0 {
			return nil
		}
		return json.Unmarshal(data, out)
	}
	return decodeError(resp.StatusCode, data)
}

// decodeError turns a platform error body into *Error. The documented shape
// is {code,message,detail}; a framework-level 422 uses a different shape and
// is reported with its status and a readable message.
func decodeError(status int, data []byte) error {
	var body struct {
		Code    string          `json:"code"`
		Message string          `json:"message"`
		Detail  json.RawMessage `json:"detail"`
	}
	if err := json.Unmarshal(data, &body); err == nil && body.Code != "" {
		return &Error{Status: status, Code: body.Code, Message: body.Message}
	}
	// Framework validation errors (422) look like {"detail":[{...}]}.
	msg := strings.TrimSpace(string(data))
	if len(msg) > 500 {
		msg = msg[:500] + "…"
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	return &Error{Status: status, Code: "http_" + strconv.Itoa(status), Message: msg}
}
