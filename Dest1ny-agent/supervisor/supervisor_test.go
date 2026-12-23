package supervisor

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestRetryClassification(t *testing.T) {
	calls := 0
	err := Retry(context.Background(), Policy{Attempts: 3, Backoff: time.Nanosecond}, func(context.Context) error {
		calls++
		if calls < 3 {
			return fmt.Errorf("HTTP status 503")
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatal(calls, err)
	}
	calls = 0
	err = Retry(context.Background(), Policy{Attempts: 3}, func(context.Context) error { calls++; return fmt.Errorf("HTTP status 401") })
	if err == nil || calls != 1 {
		t.Fatal(calls, err)
	}
}
func TestWatchCancelsStalledOperation(t *testing.T) {
	ended := make(chan struct{})
	err := Watch(context.Background(), Policy{Idle: 25 * time.Millisecond, Grace: time.Second}, func(ctx context.Context, _ func()) error { <-ctx.Done(); close(ended); return ctx.Err() })
	if !errors.Is(err, ErrStalled) {
		t.Fatal(err)
	}
	select {
	case <-ended:
	default:
		t.Fatal("operation still running")
	}
}
func TestWatchDoesNotOverlapUnresponsiveExecution(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	err := Watch(context.Background(), Policy{Idle: 20 * time.Millisecond, Grace: 20 * time.Millisecond}, func(context.Context, func()) error { <-release; return nil })
	if !errors.Is(err, ErrUnresponsive) || Transient(err) {
		t.Fatal(err)
	}
}
func TestHeartbeatKeepsOperationAliveUntilCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pulses := make(chan struct{}, 8)
	done := make(chan error, 1)
	go func() {
		done <- Watch(ctx, Policy{Idle: time.Second, Grace: time.Second}, func(run context.Context, pulse func()) error {
			for i := 0; i < 5; i++ {
				pulse()
				pulses <- struct{}{}
			}
			<-run.Done()
			return run.Err()
		})
	}()
	for i := 0; i < 5; i++ {
		select {
		case <-pulses:
		case <-time.After(3 * time.Second):
			t.Fatal("no heartbeat")
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
