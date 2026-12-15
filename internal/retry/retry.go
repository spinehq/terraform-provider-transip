// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

// Package retry retries TransIP API calls that fail for transient reasons:
// rate limits, "action in progress" locks and server errors.
package retry

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"

	"github.com/transip/gotransip/v6/rest"
)

// Policy controls backoff. The zero value is not useful; use Default.
type Policy struct {
	// Initial is the first wait between attempts.
	Initial time.Duration
	// Max caps the wait between attempts.
	Max time.Duration
	// Multiplier grows the wait after each attempt.
	Multiplier float64
}

// Default is the backoff used for every API call: 2s, 4s, 8s, ... capped at 30s.
var Default = Policy{Initial: 2 * time.Second, Max: 30 * time.Second, Multiplier: 2}

// lockedMessages are substrings of TransIP error messages that mean "try again
// later" rather than "this request is wrong". TransIP returns these when the
// object has an action running (install, upgrade, snapshot) or is locked.
var lockedMessages = []string{
	"action running",
	"action is running",
	"is locked",
	"currently locked",
	"in progress",
	"try again later",
	"rate limit",
}

// IsRetryable reports whether err is a transient TransIP API error.
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *rest.Error
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusTooManyRequests, http.StatusConflict,
			http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	for _, m := range lockedMessages {
		if strings.Contains(msg, m) {
			return true
		}
	}
	return false
}

// IsNotFound reports whether err is a TransIP 404.
func IsNotFound(err error) bool {
	var apiErr *rest.Error
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

// Do calls op until it succeeds, returns a non-retryable error, or ctx ends.
// Callers bound the total time with a context deadline (resource timeouts).
func Do(ctx context.Context, op func() error) error {
	return DoWith(ctx, Default, op)
}

// DoWith is Do with an explicit policy.
func DoWith(ctx context.Context, p Policy, op func() error) error {
	wait := p.Initial
	for attempt := 1; ; attempt++ {
		err := op()
		if err == nil || !IsRetryable(err) {
			return err
		}

		// Up to 20% jitter so parallel resources don't retry in lockstep.
		sleep := wait + time.Duration(rand.Int64N(int64(wait)/5+1))
		t := time.NewTimer(sleep)
		select {
		case <-ctx.Done():
			t.Stop()
			return fmt.Errorf("gave up after %d attempts: %w (last error: %w)", attempt, ctx.Err(), err)
		case <-t.C:
		}

		wait = min(time.Duration(float64(wait)*p.Multiplier), p.Max)
	}
}
