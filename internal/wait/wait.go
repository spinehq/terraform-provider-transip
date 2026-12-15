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
// A retryable error (see retry.IsRetryable) does not stop polling.
type Check func() (state string, done bool, err error)

// DefaultInterval is how often Until polls.
const DefaultInterval = 10 * time.Second

// Until polls check every interval until it reports done, returns a
// non-retryable error, or ctx ends. what describes the wait for error
// messages, for example `VPS "web-1" to be running`.
func Until(ctx context.Context, interval time.Duration, what string, check Check) error {
	if interval <= 0 {
		interval = DefaultInterval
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
