// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/transip/gotransip/v6/vps"

	"github.com/spinehq/terraform-provider-transip/internal/retry"
)

// fakeAPI is a small in-memory TransIP API used by unit tests that drive the
// provider through the Terraform CLI. Resources add handlers as they need
// them; unknown paths return 404 like the real API.
type fakeAPI struct {
	t   *testing.T
	srv *httptest.Server

	mu        sync.Mutex
	vpss      map[string]bool
	firewalls map[string]vps.Firewall
	calls     []string
	// failNext makes the next N write calls fail with this error message
	// and HTTP status, to exercise retries.
	failNext       int
	failStatus     int
	failMessage    string
	failedAttempts int
}

func newFakeAPI(t *testing.T, vpsNames ...string) *fakeAPI {
	t.Helper()
	f := &fakeAPI{t: t, vpss: map[string]bool{}, firewalls: map[string]vps.Firewall{}}
	for _, n := range vpsNames {
		f.vpss[n] = true
		f.firewalls[n] = vps.Firewall{IsEnabled: false, RuleSet: []vps.FirewallRule{}}
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)

	// Keep retries fast in tests.
	old := retry.Default
	retry.Default = retry.Policy{Initial: 10 * time.Millisecond, Max: 50 * time.Millisecond, Multiplier: 2}
	t.Cleanup(func() { retry.Default = old })
	return f
}

func (f *fakeAPI) URL() string { return f.srv.URL }

//nolint:unparam // more VPS names arrive with the transip_vps tests.
func (f *fakeAPI) firewall(name string) vps.Firewall {
	f.mu.Lock()
	defer f.mu.Unlock()
	fw, ok := f.firewalls[name]
	if !ok {
		f.t.Errorf("fake API has no firewall for VPS %q", name)
	}
	return fw
}

func (f *fakeAPI) countCalls(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func notFound(w http.ResponseWriter, what string) {
	writeJSON(w, http.StatusNotFound, map[string]string{"error": what + " not found"})
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)

	if r.Method != http.MethodGet && f.failNext > 0 {
		f.failNext--
		f.failedAttempts++
		writeJSON(w, f.failStatus, map[string]string{"error": f.failMessage})
		return
	}

	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case len(parts) == 3 && parts[0] == "vps" && parts[2] == "firewall":
		name := parts[1]
		if !f.vpss[name] {
			notFound(w, "VPS '"+name+"'")
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"vpsFirewall": f.firewalls[name]})
		case http.MethodPut:
			var body struct {
				Firewall vps.Firewall `json:"vpsFirewall"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			if body.Firewall.RuleSet == nil {
				body.Firewall.RuleSet = []vps.FirewallRule{}
			}
			f.firewalls[name] = body.Firewall
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	default:
		notFound(w, r.URL.Path)
	}
}
