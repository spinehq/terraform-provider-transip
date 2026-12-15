// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

// Package wait polls asynchronous TransIP operations (VPS installs,
// upgrades, storage resizes) until they reach a target state.
package wait

import (
	"context"
	"fmt"
	"time"

	"github.com/spinehq/terraform-provider-transip/internal/retry"
)

// Check reports the current state and whether it is the target state.
// A retryable error (retry.IsRetryable) or a server error
// (retry.IsServerError) does not stop polling: reads are idempotent.
type Check func() (state string, done bool, err error)

// DefaultInterval is how often Until polls.
const DefaultInterval = 10 * time.Second

// Until polls check every interval until it reports done, returns an error
// that is neither retryable nor a server error, or ctx ends. Without a
// context deadline it gives up after retry.MaxElapsed, so a persistent
// outage fails instead of hanging. what describes the wait for error
// messages, for example `VPS "web-1" to be running`.
func Until(ctx context.Context, interval time.Duration, what string, check Check) error {
	if interval <= 0 {
		interval = DefaultInterval
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, retry.MaxElapsed)
		defer cancel()
	}
	var last string
	var lastErr error
	for {
		state, done, err := check()
		switch {
		case err != nil && !retry.IsRetryable(err) && !retry.IsServerError(err):
			return fmt.Errorf("waiting for %s: %w", what, err)
		case err != nil:
			lastErr = err
		case done:
			return nil
		default:
			last, lastErr = state, nil
		}

		t := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			t.Stop()
			if last == "" {
				last = "unknown"
			}
			if lastErr != nil {
				return fmt.Errorf("timed out waiting for %s (last state: %s, last error: %w): %w", what, last, lastErr, ctx.Err())
			}
			return fmt.Errorf("timed out waiting for %s (last state: %s): %w", what, last, ctx.Err())
		case <-t.C:
		}
	}
}
