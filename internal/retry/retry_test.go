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
		"nil":            {nil, false},
		"429":            {&rest.Error{StatusCode: 429, Message: "Too many requests"}, true},
		"409":            {&rest.Error{StatusCode: 409, Message: "conflict"}, true},
		"503":            {&rest.Error{StatusCode: 503}, true},
		"404":            {&rest.Error{StatusCode: 404, Message: "VPS not found"}, false},
		"400":            {&rest.Error{StatusCode: 400, Message: "invalid port"}, false},
		"action running": {&rest.Error{StatusCode: 406, Message: "VPS 'x' has an action running, no modification is allowed"}, true},
		"wrapped locked": {fmt.Errorf("update: %w", &rest.Error{StatusCode: 403, Message: "Vps is locked"}), true},
		"plain error":    {errors.New("boom"), false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := IsRetryable(tc.err); got != tc.want {
				t.Fatalf("IsRetryable(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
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
