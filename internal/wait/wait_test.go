// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package wait

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/transip/gotransip/v6/rest"
)

func TestUntilReachesTarget(t *testing.T) {
	states := []string{"installing", "installing", "running"}
	i := 0
	err := Until(context.Background(), time.Millisecond, "vps", func() (string, bool, error) {
		s := states[i]
		i++
		return s, s == "running", nil
	})
	if err != nil || i != 3 {
		t.Fatalf("err=%v polls=%d", err, i)
	}
}

func TestUntilToleratesRetryableErrors(t *testing.T) {
	i := 0
	err := Until(context.Background(), time.Millisecond, "vps", func() (string, bool, error) {
		i++
		if i == 1 {
			return "", false, &rest.Error{StatusCode: 503}
		}
		return "running", true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestUntilStopsOnPermanentError(t *testing.T) {
	err := Until(context.Background(), time.Millisecond, "vps", func() (string, bool, error) {
		return "", false, &rest.Error{StatusCode: 404, Message: "gone"}
	})
	if err == nil || !strings.Contains(err.Error(), "gone") {
		t.Fatalf("expected permanent error, got %v", err)
	}
}

func TestUntilTimesOutWithLastState(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	err := Until(ctx, time.Millisecond, `VPS "x" to be running`, func() (string, bool, error) {
		return "installing", false, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "installing") {
		t.Fatalf("unexpected error %v", err)
	}
}
