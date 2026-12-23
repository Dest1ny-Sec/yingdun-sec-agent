package tsecbench

import (
	"context"
	"errors"
	"fmt"
	"time"
)

func (o *Orchestrator) poll(ctx context.Context) error {
	interval := o.Opts.PollInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
func (o *Orchestrator) startReady(ctx context.Context, code string) ([]string, error) {
	timeout := o.Opts.StartupTimeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		_, err := o.Client.Start(wait, code)
		if err != nil && !IsCode(err, CodeInvalidState) {
			if Transient(err) && wait.Err() == nil {
				if e := o.poll(wait); e != nil {
					return nil, e
				}
				continue
			}
			return nil, err
		}
		all, e := o.Client.List(wait)
		if e != nil {
			if Transient(e) && wait.Err() == nil {
				if e = o.poll(wait); e != nil {
					return nil, e
				}
				continue
			}
			return nil, e
		}
		found := false
		busy := 0
		for _, c := range all {
			if c.ContainerStatus == ContainerAvailable || c.ContainerStatus == ContainerPending || c.ContainerStatus == ContainerStopPending {
				busy++
			}
			if c.UniqueCode == code {
				found = true
				if c.Available() {
					return c.ContainerAddr, nil
				}
			}
		}
		if !found {
			return nil, errors.New("started challenge missing from list")
		}
		if err != nil && busy < MaxConcurrentChallenges {
			return nil, err
		}
		if e = o.poll(wait); e != nil {
			return nil, fmt.Errorf("waiting for challenge readiness: %w", e)
		}
	}
}
func (o *Orchestrator) release(ctx context.Context, code string) error {
	closeErr := o.Client.Close(ctx, code)
	for {
		all, err := o.Client.List(ctx)
		if err != nil {
			if Transient(err) && ctx.Err() == nil {
				if e := o.poll(ctx); e != nil {
					return errors.Join(closeErr, e)
				}
				continue
			}
			return errors.Join(closeErr, err)
		}
		found := false
		for _, c := range all {
			if c.UniqueCode == code {
				found = true
				if c.ContainerStatus == ContainerStopped {
					return nil
				}
			}
		}
		if !found {
			return errors.Join(closeErr, errors.New("challenge absent while reconciling release"))
		}
		if closeErr != nil && Transient(closeErr) && ctx.Err() == nil {
			closeErr = o.Client.Close(ctx, code)
		}
		if err = o.poll(ctx); err != nil {
			return errors.Join(closeErr, fmt.Errorf("release unconfirmed: %w", err))
		}
	}
}
