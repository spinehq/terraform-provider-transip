// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package retry

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/transip/gotransip/v6/rest"
)

var fast = Policy{Initial: time.Millisecond, Max: 5 * time.Millisecond, Multiplier: 2}

func TestIsRetryable(t *testing.T) {
	cases := map[string]struct {
		err  error
		want bool
	}{
		"nil":                     {nil, false},
		"429":                     {&rest.Error{StatusCode: 429, Message: "Too many requests"}, true},
		"409":                     {&rest.Error{StatusCode: 409, Message: "conflict"}, false},
		"503":                     {&rest.Error{StatusCode: 503}, false},
		"400 echoing a lock word": {&rest.Error{StatusCode: 400, Message: "field 'locked' is invalid: is locked must be bool"}, false},
		"404":                     {&rest.Error{StatusCode: 404, Message: "VPS not found"}, false},
		"400":                     {&rest.Error{StatusCode: 400, Message: "invalid port"}, false},
		"action running":          {&rest.Error{StatusCode: 406, Message: "VPS 'x' has an action running, no modification is allowed"}, true},
		"wrapped locked":          {fmt.Errorf("update: %w", &rest.Error{StatusCode: 403, Message: "Vps is locked"}), true},
		"plain error":             {errors.New("boom"), false},
		"action is running":       {&rest.Error{StatusCode: 406, Message: "An action is running on this VPS"}, true},
		"currently locked":        {&rest.Error{StatusCode: 409, Message: "The domain is currently locked"}, true},
		"in progress":             {&rest.Error{StatusCode: 406, Message: "Upgrade in progress"}, true},
		"try again later":         {&rest.Error{StatusCode: 403, Message: "Please try again later"}, true},
		"rate limit":              {&rest.Error{StatusCode: 403, Message: "Rate limit exceeded"}, true},
		"currently being saved":   {&rest.Error{StatusCode: 409, Message: "DNS is currently being saved"}, true},
		"case insensitive":        {&rest.Error{StatusCode: 406, Message: "ACTION RUNNING"}, true},
		"502 is not a lock":       {&rest.Error{StatusCode: 502}, false},
		"504 is not a lock":       {&rest.Error{StatusCode: 504}, false},
		"422 echoing a lock word": {&rest.Error{StatusCode: 422, Message: "try again later is not a valid description"}, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := IsRetryable(tc.err); got != tc.want {
				t.Fatalf("IsRetryable(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestIsServerError(t *testing.T) {
	for _, code := range []int{409, 500, 502, 503, 504} {
		if !IsServerError(&rest.Error{StatusCode: code}) {
			t.Errorf("%d should be a server error", code)
		}
	}
	for _, code := range []int{400, 404, 429} {
		if IsServerError(&rest.Error{StatusCode: code}) {
			t.Errorf("%d should not be a server error", code)
		}
	}
}

func TestDoOnceDoesNotRetryServerErrors(t *testing.T) {
	old := Default
	Default = fast
	defer func() { Default = old }()
	calls := 0
	err := DoOnce(context.Background(), func() error {
		calls++
		if calls == 1 {
			return &rest.Error{StatusCode: 429}
		}
		return &rest.Error{StatusCode: 500, Message: "internal"}
	})
	if calls != 2 || err == nil {
		t.Fatalf("expected a retry on 429 then a stop on 500, got calls=%d err=%v", calls, err)
	}
}

func TestDoRetriesServerErrors(t *testing.T) {
	calls := 0
	err := DoWith(context.Background(), fast, func() error {
		calls++
		if calls < 3 {
			return &rest.Error{StatusCode: 500}
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestDoDoesNotStartAfterDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	if err := DoWith(ctx, fast, func() error { called = true; return nil }); err == nil || called {
		t.Fatalf("op ran after cancellation: err=%v called=%v", err, called)
	}
}

func TestDoBoundedWithoutDeadline(t *testing.T) {
	old := MaxElapsed
	MaxElapsed = 20 * time.Millisecond
	defer func() { MaxElapsed = old }()
	err := DoWith(context.Background(), fast, func() error { return &rest.Error{StatusCode: 503} })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected the default bound to stop retries, got %v", err)
	}
}

func TestDoRetriesThenSucceeds(t *testing.T) {
	calls := 0
	err := DoWith(context.Background(), fast, func() error {
		calls++
		if calls < 3 {
			return &rest.Error{StatusCode: 429}
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestDoStopsOnPermanentError(t *testing.T) {
	calls := 0
	want := &rest.Error{StatusCode: 400, Message: "bad"}
	err := DoWith(context.Background(), fast, func() error {
		calls++
		return want
	})
	if !errors.Is(err, want) || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestDoHonoursDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := DoWith(ctx, fast, func() error { return &rest.Error{StatusCode: 503, Message: "down"} })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline error, got %v", err)
	}
	var apiErr *rest.Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected last API error to be wrapped, got %v", err)
	}
}

func TestIsNotFound(t *testing.T) {
	if !IsNotFound(fmt.Errorf("x: %w", &rest.Error{StatusCode: 404})) {
		t.Fatal("expected 404 to be not found")
	}
	if IsNotFound(&rest.Error{StatusCode: 400}) {
		t.Fatal("400 is not not-found")
	}
}

func TestZeroPolicyFollowsDefault(t *testing.T) {
	old := Default
	t.Cleanup(func() { Default = old })
	Default = fast
	if got := (Policy{}).normalized(); got != fast {
		t.Fatalf("zero policy = %+v, want Default %+v", got, fast)
	}
	Default = Policy{}
	if got := (Policy{}).normalized(); got != builtin {
		t.Fatalf("zero policy with zero Default = %+v, want built-in %+v", got, builtin)
	}
}

func TestZeroPolicyDoesNotSpin(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	calls := 0
	_ = DoWith(ctx, Policy{}, func() error {
		calls++
		return &rest.Error{StatusCode: 429}
	})
	// A zero policy falls back to a 2s initial wait, so only one attempt
	// fits in 50ms. Spinning would make thousands.
	if calls != 1 {
		t.Fatalf("zero policy made %d calls in 50ms", calls)
	}
}
