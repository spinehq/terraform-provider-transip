// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

// Package client builds the TransIP API client the provider hands to its
// resources and data sources.
package client

import (
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/transip/gotransip/v6"
	"github.com/transip/gotransip/v6/repository"
	"github.com/transip/gotransip/v6/rest"
)

const (
	// DefaultURL is the TransIP REST API base URL.
	DefaultURL = "https://api.transip.nl/v6"

	userAgent = "terraform-provider-transip (+https://github.com/spinehq/terraform-provider-transip)"

	// defaultTokenLifetime is how long each requested token lives. Tokens are
	// refreshed before they expire, so this only bounds how long a leaked
	// token stays useful.
	defaultTokenLifetime = time.Hour

	// refreshMargin is how long before expiry we request a fresh token, so a
	// request never starts with a token that expires mid-flight.
	refreshMargin = 2 * time.Minute
)

// Config holds everything needed to build a client. Exactly one of Demo,
// AccessToken or PrivateKey must be set.
type Config struct {
	AccountName string
	PrivateKey  string
	AccessToken string
	ReadOnly    bool
	// WhitelistOnly requests tokens that only work from the IP addresses
	// on the account's API whitelist. Only used with PrivateKey.
	WhitelistOnly bool
	TestMode      bool
	Demo          bool

	// URL overrides the API base URL. Used by tests.
	URL string
	// HTTPClient overrides the HTTP client. Used by tests.
	HTTPClient *http.Client
	// TokenLifetime overrides the lifetime of requested tokens.
	TokenLifetime time.Duration
}

// New returns a repository.Client for the given configuration.
func New(cfg Config) (repository.Client, error) {
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 5 * time.Minute}
	}
	if cfg.URL == "" {
		cfg.URL = DefaultURL
	}

	mode := gotransip.APIModeReadWrite
	if cfg.ReadOnly {
		mode = gotransip.APIModeReadOnly
	}

	// The provider validates this with friendly diagnostics; this guard
	// makes sure no other caller can silently get a different account.
	if (cfg.Demo && (cfg.AccessToken != "" || cfg.PrivateKey != "")) || (cfg.AccessToken != "" && cfg.PrivateKey != "") {
		return nil, errors.New("configure exactly one TransIP authentication method: private_key, access_token or demo")
	}

	switch {
	case cfg.Demo:
		c := gotransip.DemoClientConfiguration
		c.URL = cfg.URL
		c.HTTPClient = cfg.HTTPClient
		c.TestMode = cfg.TestMode
		c.Mode = mode
		return gotransip.NewClient(c)

	case cfg.AccessToken != "":
		c, err := gotransip.NewClient(gotransip.ClientConfiguration{
			Token:      cfg.AccessToken,
			URL:        cfg.URL,
			HTTPClient: cfg.HTTPClient,
			TestMode:   cfg.TestMode,
			Mode:       mode,
		})
		if err != nil {
			// gotransip echoes the raw token in some errors; never surface it.
			return nil, errors.New("access_token is not a valid TransIP token (expected a JWT from the TransIP control panel)")
		}
		return c, nil

	case cfg.PrivateKey != "":
		if cfg.AccountName == "" {
			return nil, errors.New("account_name is required when authenticating with private_key")
		}
		key, err := parsePrivateKey(cfg.PrivateKey)
		if err != nil {
			return nil, err
		}
		lifetime := cfg.TokenLifetime
		if lifetime == 0 {
			lifetime = defaultTokenLifetime
		}
		return &refreshingClient{
			cfg: cfg,
			requester: &tokenRequester{
				baseURL:       cfg.URL,
				login:         cfg.AccountName,
				key:           key,
				readOnly:      cfg.ReadOnly,
				whitelistOnly: cfg.WhitelistOnly,
				lifetime:      lifetime,
				httpClient:    cfg.HTTPClient,
			},
			mode: mode,
		}, nil
	}

	return nil, errors.New("no TransIP credentials: set private_key (with account_name), access_token, or demo = true")
}

// refreshingClient requests its own tokens (see tokenRequester) and builds a
// gotransip client around each one. It requests a new token shortly before
// the current one expires, so long applies (VPS installs, upgrades) keep
// working.
type refreshingClient struct {
	cfg       Config
	requester *tokenRequester
	mode      gotransip.APIMode

	mu      sync.Mutex
	inner   repository.Client
	expires time.Time
}

var _ repository.Client = (*refreshingClient)(nil)

func (c *refreshingClient) current() (repository.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.inner != nil && time.Until(c.expires) > refreshMargin {
		return c.inner, nil
	}

	token, err := c.requester.request()
	if err != nil {
		return nil, err
	}

	inner, err := gotransip.NewClient(gotransip.ClientConfiguration{
		Token:      token.RawToken,
		URL:        c.cfg.URL,
		HTTPClient: c.cfg.HTTPClient,
		TestMode:   c.cfg.TestMode,
		Mode:       c.mode,
	})
	if err != nil {
		return nil, errors.New("TransIP returned a token that could not be parsed")
	}

	c.inner = inner
	c.expires = time.Unix(token.ExpiryDate, 0)
	return inner, nil
}

func (c *refreshingClient) Get(r rest.Request, dest any) error {
	in, err := c.current()
	if err != nil {
		return err
	}
	return in.Get(r, dest)
}

func (c *refreshingClient) Put(r rest.Request) error {
	in, err := c.current()
	if err != nil {
		return err
	}
	return in.Put(r)
}

func (c *refreshingClient) PutWithResponse(r rest.Request) (rest.Response, error) {
	in, err := c.current()
	if err != nil {
		return rest.Response{}, err
	}
	return in.PutWithResponse(r)
}

func (c *refreshingClient) Post(r rest.Request) error {
	in, err := c.current()
	if err != nil {
		return err
	}
	return in.Post(r)
}

func (c *refreshingClient) PostWithResponse(r rest.Request) (rest.Response, error) {
	in, err := c.current()
	if err != nil {
		return rest.Response{}, err
	}
	return in.PostWithResponse(r)
}

func (c *refreshingClient) Delete(r rest.Request) error {
	in, err := c.current()
	if err != nil {
		return err
	}
	return in.Delete(r)
}

func (c *refreshingClient) Patch(r rest.Request) error {
	in, err := c.current()
	if err != nil {
		return err
	}
	return in.Patch(r)
}

func (c *refreshingClient) PatchWithResponse(r rest.Request) (rest.Response, error) {
	in, err := c.current()
	if err != nil {
		return rest.Response{}, err
	}
	return in.PatchWithResponse(r)
}
