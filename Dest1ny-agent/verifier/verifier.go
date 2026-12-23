// Package verifier independently checks a candidate result against the
// task's acceptance criteria.
//
// It distills yingdun's verifier.py down to its one durable idea — RE-CHECK
// REAL ARTIFACTS, never trust the executor's self-report — while dropping the
// entire SRC vulnerability-judgement layer (_REJECT_HINTS / _EXPLOIT_MARKERS
// / VERIFY_PROMPT). Acceptance here is objective and benchmark-owned: "does
// the produced file contain X", "did the endpoint return 200", not "is this
// a reportable bug".
//
// The mechanical checks below use the Go standard library directly (os /
// net/http): a verifier should be as dumb and dependable as possible, with no
// agent, no model and no tool abstraction between the criterion and reality.
package verifier

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Verdict is the verify phase's answer.
type Verdict struct {
	Accepted bool
	Reasons  []string // per-criterion pass/fail messages
}

// Validator checks one candidate result against a task.
type Validator interface {
	Validate(ctx context.Context, task AcceptanceTask) (Verdict, error)
}

// AcceptanceTask is the slice of a task the verifier needs (kept local so the
// package has no dependency on the core lifecycle types).
type AcceptanceTask struct {
	Acceptance []string
	Root       string // base dir for relative file paths
}

// Mechanical is the default validator. It interprets each acceptance entry as
// one of a small set of objective checks against the real filesystem/network:
//
//	file:<path>                     the file must exist
//	contains:<path>:<substring>     the file must contain the substring
//	http:<url>[|<status>]           GET returns the expected status (default 200)
//
// Anything else is reported unverified and fails closed.
type Mechanical struct{}

// Validate runs every acceptance criterion. Unknown/unverified criteria fail
// closed, because silently accepting an unchecked criterion is exactly the
// trust a verifier exists to prevent.
func (Mechanical) Validate(ctx context.Context, task AcceptanceTask) (Verdict, error) {
	v := Verdict{Accepted: len(task.Acceptance) > 0}
	for _, c := range task.Acceptance {
		if err := ctx.Err(); err != nil {
			return v, err
		}
		ok, reason := mechanicCheck(ctx, task.Root, c)
		v.Reasons = append(v.Reasons, reason)
		if !ok {
			v.Accepted = false
		}
	}
	return v, nil
}

func mechanicCheck(ctx context.Context, root, criterion string) (bool, string) {
	c := strings.TrimSpace(criterion)
	switch {
	case strings.HasPrefix(c, "file:"):
		p := strings.TrimPrefix(c, "file:")
		if info, err := os.Stat(resolve(root, p)); err != nil || !info.Mode().IsRegular() {
			return false, fmt.Sprintf("✗ file %q missing", p)
		}
		return true, fmt.Sprintf("✓ file %q exists", p)

	case strings.HasPrefix(c, "contains:"):
		rest := strings.TrimPrefix(c, "contains:")
		p, needle, ok := strings.Cut(rest, ":")
		if !ok {
			return false, fmt.Sprintf("✗ malformed contains criterion %q", c)
		}
		b, err := os.ReadFile(resolve(root, p))
		if err != nil {
			return false, fmt.Sprintf("✗ file %q unreadable: %v", p, err)
		}
		if !strings.Contains(string(b), needle) {
			return false, fmt.Sprintf("✗ file %q does not contain %q", p, needle)
		}
		return true, fmt.Sprintf("✓ file %q contains %q", p, needle)

	case strings.HasPrefix(c, "http:"):
		rest := strings.TrimPrefix(c, "http:")
		url, wantStatus := rest, "200"
		// Explicit suffix uses | to avoid confusing a URL port with a status.
		if i := strings.LastIndex(rest, "|"); i >= 0 {
			url, wantStatus = rest[:i], rest[i+1:]
		} else if i := strings.LastIndex(rest, ":"); i >= 0 && strings.Contains(rest[:i], "/") {
			if n, e := strconv.Atoi(rest[i+1:]); e == nil && n >= 100 && n <= 599 && strings.Contains(rest[:i], "://") && strings.Contains(strings.TrimPrefix(strings.TrimPrefix(rest[:i], "https://"), "http://"), "/") {
				url, wantStatus = rest[:i], rest[i+1:]
			}
		}
		n, err := strconv.Atoi(wantStatus)
		if err != nil || n < 100 || n > 599 {
			return false, "invalid HTTP status"
		}
		ok, err := httpStatus(ctx, url, wantStatus)
		if err != nil {
			return false, fmt.Sprintf("✗ http %q failed: %v", url, err)
		}
		if !ok {
			return false, fmt.Sprintf("✗ http %q did not return %s", url, wantStatus)
		}
		return true, fmt.Sprintf("✓ http %q returned %s", url, wantStatus)

	default:
		return false, fmt.Sprintf("✗ unverified criterion %q (no mechanical checker)", c)
	}
}

func resolve(root, p string) string {
	if root == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(root, p)
}

func httpStatus(parent context.Context, url, want string) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return fmt.Sprintf("%d", resp.StatusCode) == want, nil
}

// ValidateCriteria rejects unsupported checks before starting execution.
func ValidateCriteria(criteria []string) error {
	if len(criteria) == 0 {
		return fmt.Errorf("acceptance cannot be empty")
	}
	for _, c := range criteria {
		if !strings.HasPrefix(c, "file:") && !strings.HasPrefix(c, "contains:") && !strings.HasPrefix(c, "http:") {
			return fmt.Errorf("unsupported acceptance %q: use file:, contains:, or http:URL|STATUS", c)
		}
	}
	return nil
}
