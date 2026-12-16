// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/transip/gotransip/v6/rest"
)

type fakeAPI struct {
	t        *testing.T
	key      *rsa.PrivateKey
	tokenTTL time.Duration

	mu     sync.Mutex
	labels []string
	bodies []authRequest
}

func fakeJWT(exp time.Time) string {
	enc := base64.RawURLEncoding
	header := enc.EncodeToString([]byte(`{"typ":"JWT","alg":"RS256"}`))
	payload := enc.EncodeToString(fmt.Appendf(nil, `{"exp":%d}`, exp.Unix()))
	return header + "." + payload + ".sig"
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/auth":
		body, _ := io.ReadAll(r.Body)
		sig, err := base64.StdEncoding.DecodeString(r.Header.Get("Signature"))
		if err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		digest := sha512.Sum512(body)
		if err := rsa.VerifyPKCS1v15(&f.key.PublicKey, crypto.SHA512, digest[:], sig); err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"bad signature"}`))
			return
		}
		var req authRequest
		if err := json.Unmarshal(body, &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.labels = append(f.labels, req.Label)
		f.bodies = append(f.bodies, req)
		f.mu.Unlock()
		_, _ = fmt.Fprintf(w, `{"token":%q}`, fakeJWT(time.Now().Add(f.tokenTTL)))
	case "/ping":
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"ping":"pong"}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func newKey(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func ping(t *testing.T, c interface {
	Get(rest.Request, any) error
}) {
	t.Helper()
	var out struct {
		Ping string `json:"ping"`
	}
	if err := c.Get(rest.Request{Endpoint: "/ping"}, &out); err != nil {
		t.Fatalf("ping: %v", err)
	}
	if out.Ping != "pong" {
		t.Fatalf("unexpected ping response %q", out.Ping)
	}
}

func TestTokenLabelsAreUniqueAcrossConcurrentClients(t *testing.T) {
	key, pemKey := newKey(t)
	api := &fakeAPI{t: t, key: key, tokenTTL: time.Hour}
	srv := httptest.NewServer(api)
	defer srv.Close()

	const n = 50
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := New(Config{AccountName: "acme", PrivateKey: pemKey, URL: srv.URL})
			if err != nil {
				errs <- err
				return
			}
			if err := c.Get(rest.Request{Endpoint: "/ping"}, &struct{}{}); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	seen := map[string]bool{}
	for _, l := range api.labels {
		if !strings.HasPrefix(l, LabelPrefix+"-") {
			t.Errorf("label %q lacks prefix %q", l, LabelPrefix)
		}
		if seen[l] {
			t.Fatalf("duplicate token label %q", l)
		}
		seen[l] = true
	}
	if len(seen) != n {
		t.Fatalf("expected %d token requests, got %d", n, len(seen))
	}
}

func TestTokenIsReusedUntilNearExpiry(t *testing.T) {
	key, pemKey := newKey(t)
	api := &fakeAPI{t: t, key: key, tokenTTL: time.Hour}
	srv := httptest.NewServer(api)
	defer srv.Close()

	c, err := New(Config{AccountName: "acme", PrivateKey: pemKey, URL: srv.URL, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		ping(t, c)
	}
	if len(api.labels) != 1 {
		t.Fatalf("expected 1 token request, got %d", len(api.labels))
	}
	if !api.bodies[0].ReadOnly {
		t.Error("expected read_only token request")
	}
	if api.bodies[0].Login != "acme" {
		t.Errorf("unexpected login %q", api.bodies[0].Login)
	}
	if !api.bodies[0].GlobalKey {
		t.Error("expected a global token by default")
	}
}

func TestWhitelistOnlyTokens(t *testing.T) {
	key, pemKey := newKey(t)
	api := &fakeAPI{t: t, key: key, tokenTTL: time.Hour}
	srv := httptest.NewServer(api)
	defer srv.Close()

	c, err := New(Config{AccountName: "acme", PrivateKey: pemKey, URL: srv.URL, WhitelistOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	ping(t, c)
	if len(api.bodies) != 1 {
		t.Fatalf("expected 1 token request, got %d", len(api.bodies))
	}
	if api.bodies[0].GlobalKey {
		t.Error("expected global_key = false with WhitelistOnly")
	}
}

func TestTokenIsRefreshedBeforeExpiry(t *testing.T) {
	key, pemKey := newKey(t)
	// Tokens that expire inside the refresh margin must be replaced on
	// every call.
	api := &fakeAPI{t: t, key: key, tokenTTL: refreshMargin / 2}
	srv := httptest.NewServer(api)
	defer srv.Close()

	c, err := New(Config{AccountName: "acme", PrivateKey: pemKey, URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ping(t, c)
	ping(t, c)
	if len(api.labels) != 2 {
		t.Fatalf("expected 2 token requests, got %d", len(api.labels))
	}
}

func TestPKCS1KeyIsAccepted(t *testing.T) {
	key, _ := newKey(t)
	pkcs1 := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	api := &fakeAPI{t: t, key: key, tokenTTL: time.Hour}
	srv := httptest.NewServer(api)
	defer srv.Close()

	c, err := New(Config{AccountName: "acme", PrivateKey: pkcs1, URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ping(t, c)
}

func TestConfigErrors(t *testing.T) {
	_, pemKey := newKey(t)
	cases := map[string]struct {
		cfg  Config
		want string
	}{
		"no credentials": {Config{}, "no TransIP credentials"},
		"key without account": {
			Config{PrivateKey: pemKey}, "account_name is required",
		},
		"garbage key": {
			Config{AccountName: "acme", PrivateKey: "nope"}, "not PEM encoded",
		},
		"token and key": {
			Config{AccessToken: "secret-not-a-jwt", AccountName: "acme", PrivateKey: pemKey}, "exactly one",
		},
		"demo and token": {
			Config{Demo: true, AccessToken: "secret-not-a-jwt"}, "exactly one",
		},
		"bad token": {
			Config{AccessToken: "secret-not-a-jwt"}, "not a valid TransIP token",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := New(tc.cfg)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
			if strings.Contains(err.Error(), "secret-not-a-jwt") {
				t.Fatal("error leaks the access token")
			}
		})
	}
}

func TestDemoClient(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"ping":"pong"}`))
	}))
	defer srv.Close()

	c, err := New(Config{Demo: true, URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ping(t, c)
	if !strings.HasPrefix(gotAuth, "Bearer ey") {
		t.Fatalf("expected demo bearer token, got %q", gotAuth)
	}
}
