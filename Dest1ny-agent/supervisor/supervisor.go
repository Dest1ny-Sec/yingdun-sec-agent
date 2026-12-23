// Package supervisor controls operational liveness without deciding task strategy.
package supervisor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

var ErrStalled = errors.New("no activity before idle deadline")
var ErrUnresponsive = errors.New("execution ignored cancellation; unsafe to restart")

// Policy does not impose a task budget. These limits apply to one operation.
type Policy struct {
	Attempts             int
	Backoff, Idle, Grace time.Duration
	OnEvent              func(string)
}

func (p Policy) defaults() Policy {
	if p.Attempts == 0 {
		p.Attempts = 3
	}
	if p.Backoff == 0 {
		p.Backoff = time.Second
	}
	if p.Idle == 0 {
		p.Idle = 3 * time.Minute
	}
	if p.Grace == 0 {
		p.Grace = 5 * time.Second
	}
	return p
}
func Transient(err error) bool {
	var nr interface{ NoReplay() bool }
	if errors.As(err, &nr) && nr.NoReplay() {
		return false
	}
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, ErrUnresponsive) {
		return false
	}
	if errors.Is(err, ErrStalled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var n net.Error
	if errors.As(err, &n) {
		return true
	}
	s := strings.ToLower(err.Error())
	if strings.Contains(s, "401") || strings.Contains(s, "403") || strings.Contains(s, "402") || strings.Contains(s, "receipt key/digest mismatch") {
		return false
	}
	return regexp.MustCompile(`\b(429|500|502|503|504)\b`).MatchString(s) || strings.Contains(s, "connection reset") || strings.Contains(s, "unexpected eof") || strings.Contains(s, "not yet confirmed")
}

// Retry is suitable only for read-only/idempotent operations. Callers own side-effect safety.
func Retry(ctx context.Context, p Policy, fn func(context.Context) error) error {
	p = p.defaults()
	for n := 0; ; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := fn(ctx)
		if err == nil {
			return nil
		}
		if !Transient(err) || n+1 >= p.Attempts {
			return err
		}
		if p.OnEvent != nil {
			p.OnEvent("retry")
		}
		delay := p.Backoff * time.Duration(1<<min(n, 5))
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// Watch cancels a stalled operation and refuses to overlap it with a replacement.
func Watch(ctx context.Context, p Policy, fn func(context.Context, func()) error) error {
	p = p.defaults()
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	pulse := func() { last.Store(time.Now().UnixNano()) }
	done := make(chan error, 1)
	go func() { done <- fn(child, pulse) }()
	tick := time.NewTicker(max(time.Millisecond, min(time.Second, p.Idle/4)))
	defer tick.Stop()
	var cause error
	for cause == nil {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			cause = ctx.Err()
		case <-tick.C:
			if time.Since(time.Unix(0, last.Load())) >= p.Idle {
				cause = ErrStalled
			}
		}
	}
	cancel()
	timer := time.NewTimer(p.Grace)
	defer timer.Stop()
	select {
	case <-done:
		return cause
	case <-timer.C:
		return fmt.Errorf("%w: %v", ErrUnresponsive, cause)
	}
}
