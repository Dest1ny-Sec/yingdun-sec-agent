package submit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/destiny/destiny-agent/core"
)

var ErrPending = errors.New("remote submission not yet confirmed")

// HTTP relies on the configured server's idempotency contract, not on HTTP 200 alone.
type HTTP struct {
	Config   core.HTTPDelivery
	Identity string
	Client   *http.Client
}
type httpReceipt struct {
	Key    string `json:"key"`
	Digest string `json:"sha256"`
}

func (h HTTP) Validate() error {
	c := h.Config
	if !c.Idempotent || !strings.Contains(c.LookupURL, "{key}") || c.SuccessPath == "" || c.KeyPath == "" || c.DigestPath == "" {
		return errors.New("HTTP delivery requires idempotent server, lookup_url with {key}, success_path, key_path and digest_path")
	}
	if h.payloadField() == "sha256" || h.payloadField() == "idempotency_key" {
		return errors.New("payload_field collides with reserved field")
	}
	if len(c.SuccessValue) > 0 && !json.Valid(c.SuccessValue) {
		return errors.New("invalid success_value JSON")
	}
	a, err := url.Parse(c.URL)
	if err != nil || a.Host == "" || (a.Scheme != "http" && a.Scheme != "https") || a.User != nil {
		return errors.New("invalid submission URL")
	}
	b, err := url.Parse(strings.ReplaceAll(c.LookupURL, "{key}", "key"))
	if err != nil || b.Scheme != a.Scheme || b.Host != a.Host || b.User != nil {
		return errors.New("lookup URL must use the submission origin")
	}
	if c.TokenEnv != "" && os.Getenv(c.TokenEnv) == "" {
		return fmt.Errorf("missing credential environment variable %s", c.TokenEnv)
	}
	for _, key := range []string{"idempotency_key", "sha256", h.payloadField()} {
		if _, ok := c.Fields[key]; ok {
			return fmt.Errorf("fields cannot override reserved key %s", key)
		}
	}
	return nil
}
func (h HTTP) payloadField() string {
	if h.Config.PayloadField != "" {
		return h.Config.PayloadField
	}
	return "content"
}
func (h HTTP) Receipt(payload []byte) string {
	hash := sha256.Sum256(payload)
	key := sha256.Sum256(append([]byte(h.Identity+":"), hash[:]...))
	b, _ := json.Marshal(httpReceipt{Key: hex.EncodeToString(key[:]), Digest: hex.EncodeToString(hash[:])})
	return "http:" + string(b)
}
func (h HTTP) parse(receipt string) (httpReceipt, error) {
	var r httpReceipt
	if !strings.HasPrefix(receipt, "http:") {
		return r, errors.New("invalid HTTP receipt")
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(receipt, "http:")), &r); err != nil {
		return r, err
	}
	if len(r.Key) != 64 || len(r.Digest) != 64 {
		return r, errors.New("invalid receipt key/digest")
	}
	digest, err := hex.DecodeString(r.Digest)
	if err != nil {
		return r, errors.New("invalid receipt digest")
	}
	key := sha256.Sum256(append([]byte(h.Identity+":"), digest...))
	if hex.EncodeToString(key[:]) != r.Key {
		return r, errors.New("receipt belongs to a different task")
	}
	return r, nil
}
func (h HTTP) client() *http.Client {
	if h.Client != nil {
		return h.Client
	}
	return &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func (h HTTP) request(ctx context.Context, method, address, key string, body []byte) (int, map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	if h.Config.TokenEnv != "" {
		header := h.Config.TokenHeader
		if header == "" {
			header = "Authorization"
		}
		prefix := h.Config.TokenPrefix
		if prefix == "" && strings.EqualFold(header, "Authorization") {
			prefix = "Bearer "
		}
		req.Header.Set(header, prefix+os.Getenv(h.Config.TokenEnv))
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := h.client().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if len(data) > 1<<20 {
		return resp.StatusCode, nil, errors.New("oversized submission response")
	}
	var result map[string]any
	if len(data) > 0 {
		_ = json.Unmarshal(data, &result)
	}
	return resp.StatusCode, result, nil
}
func (h HTTP) Submit(ctx context.Context, payload []byte) (string, error) {
	if err := h.Validate(); err != nil {
		return "", err
	}
	if !utf8.Valid(payload) {
		return "", errors.New("HTTP content payload must be UTF-8")
	}
	receipt := h.Receipt(payload)
	r, _ := h.parse(receipt)
	body := map[string]any{}
	for k, v := range h.Config.Fields {
		body[k] = v
	}
	body[h.payloadField()] = string(payload)
	body["idempotency_key"] = r.Key
	body["sha256"] = r.Digest
	data, _ := json.Marshal(body)
	status, _, err := h.request(ctx, http.MethodPost, h.Config.URL, r.Key, data)
	if err != nil {
		return "", err
	}
	if status != http.StatusConflict && (status < 200 || status >= 300) {
		return "", fmt.Errorf("submission HTTP status %d", status)
	}
	return receipt, nil
}
func (h HTTP) Verify(ctx context.Context, receipt string) (bool, error) {
	if err := h.Validate(); err != nil {
		return false, err
	}
	r, err := h.parse(receipt)
	if err != nil {
		return false, err
	}
	status, result, err := h.request(ctx, http.MethodGet, strings.ReplaceAll(h.Config.LookupURL, "{key}", url.QueryEscape(r.Key)), r.Key, nil)
	if err != nil {
		return false, err
	}
	if status == http.StatusNotFound {
		return false, nil
	}
	if status < 200 || status >= 300 {
		return false, fmt.Errorf("lookup HTTP status %d", status)
	}
	expected := h.Config.SuccessValue
	if len(expected) == 0 {
		expected = json.RawMessage("true")
	}
	actual, _ := json.Marshal(atPath(result, h.Config.SuccessPath))
	var expectedValue any
	_ = json.Unmarshal(expected, &expectedValue)
	normalized, _ := json.Marshal(expectedValue)
	if !bytes.Equal(actual, normalized) {
		return false, ErrPending
	}
	if atPath(result, h.Config.KeyPath) != r.Key || atPath(result, h.Config.DigestPath) != r.Digest {
		return false, errors.New("remote receipt key/digest mismatch")
	}
	return true, nil
}
func atPath(v any, path string) any {
	for _, part := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[part]
	}
	return v
}

// RetrySafe relies on the declared server-side idempotency contract and receipt lookup.
func (h HTTP) RetrySafe() bool {
	return h.Config.Idempotent && strings.Contains(h.Config.LookupURL, "{key}")
}
