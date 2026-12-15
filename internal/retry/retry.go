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

// Policy controls backoff. Zero or negative fields fall back to Default's
// values, so a zero Policy behaves like Default instead of spinning.
type Policy struct {
	// Initial is the first wait between attempts.
	Initial time.Duration
	// Max caps the wait between attempts, jitter included.
	Max time.Duration
	// Multiplier grows the wait after each attempt.
	Multiplier float64
}

// Default is the backoff used for every API call: 2s, 4s, 8s, ... capped at 30s.
var Default = builtin

// builtin is the fallback when Default itself is unusable.
var builtin = Policy{Initial: 2 * time.Second, Max: 30 * time.Second, Multiplier: 2}

// MaxElapsed bounds retries when the caller's context has no deadline (for
// example during refresh), so a persistent outage fails instead of hanging.
var MaxElapsed = 10 * time.Minute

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
	"currently being saved",
}

// permanentStatuses never carry a transient lock, whatever their message says.
var permanentStatuses = map[int]bool{
	http.StatusBadRequest: true, http.StatusUnauthorized: true, http.StatusNotFound: true,
	http.StatusMethodNotAllowed: true, http.StatusUnprocessableEntity: true,
}

// normalized replaces unusable fields with Default's values, or with the
// built-in ones when Default is unusable too.
func (p Policy) normalized() Policy {
	d := Default
	if d.Initial <= 0 || d.Max < d.Initial || d.Multiplier < 1 {
		d = builtin
	}
	if p.Initial <= 0 {
		p.Initial = d.Initial
	}
	if p.Max < p.Initial {
		p.Max = max(p.Initial, d.Max)
	}
	if p.Multiplier < 1 {
		p.Multiplier = d.Multiplier
	}
	return p
}

// IsRetryable reports whether err is a transient TransIP API error that is
// safe to retry for any request, including ones that are not idempotent:
// the API rejected the request without acting on it.
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *rest.Error
	if errors.As(err, &apiErr) {
		if apiErr.StatusCode == http.StatusTooManyRequests {
			return true
		}
		if permanentStatuses[apiErr.StatusCode] {
			return false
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

// IsServerError reports whether err is a 5xx or 409 from TransIP. The request
// may or may not have been carried out, so only idempotent requests retry it.
func IsServerError(err error) bool {
	var apiErr *rest.Error
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.StatusCode {
	case http.StatusConflict, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// IsNotFound reports whether err is a TransIP 404.
func IsNotFound(err error) bool {
	var apiErr *rest.Error
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

// Do calls an idempotent op (reads, PUTs, DELETEs) until it succeeds,
// returns a permanent error, or ctx ends. It retries rate limits, locks and
// server errors. Callers bound the total time with a context deadline;
// without one, MaxElapsed applies.
func Do(ctx context.Context, op func() error) error {
	return run(ctx, Default, func(err error) bool { return IsRetryable(err) || IsServerError(err) }, op)
}

// DoOnce calls a non-idempotent op (orders, upgrades, additions) and retries
// only errors where TransIP certainly did not act: rate limits and locks.
// A server error is returned as is, because retrying could order twice.
func DoOnce(ctx context.Context, op func() error) error {
	return run(ctx, Default, IsRetryable, op)
}

// DoWith is Do with an explicit policy.
func DoWith(ctx context.Context, p Policy, op func() error) error {
	return run(ctx, p, func(err error) bool { return IsRetryable(err) || IsServerError(err) }, op)
}

func run(ctx context.Context, p Policy, retryable func(error) bool, op func() error) error {
	p = p.normalized()
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, MaxElapsed)
		defer cancel()
	}

	wait := p.Initial
	var last error
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			if last == nil {
				return err
			}
			return fmt.Errorf("gave up after %d attempts: %w (last error: %w)", attempt-1, err, last)
		}

		err := op()
		if err == nil || !retryable(err) {
			return err
		}
		last = err

		// Up to 20% jitter so parallel resources don't retry in lockstep.
		sleep := min(wait+time.Duration(rand.Int64N(int64(wait)/5+1)), p.Max)
		t := time.NewTimer(sleep)
		select {
		case <-ctx.Done():
			t.Stop()
		case <-t.C:
		}

		wait = min(time.Duration(float64(wait)*p.Multiplier), p.Max)
	}
}
