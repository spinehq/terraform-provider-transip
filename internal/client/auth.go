// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/transip/gotransip/v6/jwt"
)

// LabelPrefix is the prefix of every token label this provider requests.
// TransIP shows token labels in the control panel, so keep it recognisable.
const LabelPrefix = "terraform-spinehq"

// authRequest mirrors the TransIP /auth request body.
// See https://api.transip.nl/rest/docs.html#header-authentication.
type authRequest struct {
	Login          string `json:"login"`
	Nonce          string `json:"nonce"`
	Label          string `json:"label"`
	ReadOnly       bool   `json:"read_only"`
	ExpirationTime string `json:"expiration_time"`
	GlobalKey      bool   `json:"global_key"`
}

type authResponse struct {
	Token string `json:"token"`
}

// tokenRequester requests short-lived tokens from the TransIP /auth endpoint.
//
// We do this ourselves instead of letting gotransip do it, because gotransip
// derives the token label from the clock only and offers no way to change it.
// Every label generated here contains 64 random bits, so two concurrent
// Terraform runs (or two provider instances in the same run) never ask for
// the same label. We also never share tokens through an on-disk cache, which
// is what made concurrent runs collide in the aequitas provider.
type tokenRequester struct {
	baseURL  string
	login    string
	key      *rsa.PrivateKey
	readOnly bool
	// whitelistOnly asks for tokens that only work from the IP addresses
	// on the account's API whitelist (global_key = false).
	whitelistOnly bool
	lifetime      time.Duration
	httpClient    *http.Client
}

// parsePrivateKey accepts a PEM encoded RSA key in PKCS#8 ("BEGIN PRIVATE
// KEY", what the TransIP control panel hands out) or PKCS#1 ("BEGIN RSA
// PRIVATE KEY") form.
func parsePrivateKey(pemBody string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(pemBody)))
	if block == nil {
		return nil, errors.New("private key is not PEM encoded")
	}

	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("private key must be an RSA key, got %T", k)
		}
		return rsaKey, nil
	}

	k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("could not parse private key as PKCS#8 or PKCS#1: %w", err)
	}
	return k, nil
}

// newLabel returns a token label that is unique per call, also across
// processes and machines: a millisecond timestamp for readability plus 64
// random bits for uniqueness.
func newLabel() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("could not generate token label: %w", err)
	}
	return fmt.Sprintf("%s-%d-%s", LabelPrefix, time.Now().UnixMilli(), hex.EncodeToString(b)), nil
}

func newNonce() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("could not generate nonce: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func sign(body []byte, key *rsa.PrivateKey) (string, error) {
	digest := sha512.Sum512(body)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA512, digest[:])
	if err != nil {
		return "", fmt.Errorf("could not sign token request: %w", err)
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

// request asks the API for a new token.
func (r *tokenRequester) request() (jwt.Token, error) {
	label, err := newLabel()
	if err != nil {
		return jwt.Token{}, err
	}
	nonce, err := newNonce()
	if err != nil {
		return jwt.Token{}, err
	}

	body, err := json.Marshal(authRequest{
		Login:          r.login,
		Nonce:          nonce,
		Label:          label,
		ReadOnly:       r.readOnly,
		ExpirationTime: fmt.Sprintf("%d seconds", int64(r.lifetime.Seconds())),
		// By default tokens work from any IP address, because CI runners
		// and NAT gateways often egress from more than one address. With
		// whitelistOnly the token is limited to the account's whitelist.
		GlobalKey: !r.whitelistOnly,
	})
	if err != nil {
		return jwt.Token{}, fmt.Errorf("could not encode token request: %w", err)
	}

	signature, err := sign(body, r.key)
	if err != nil {
		return jwt.Token{}, err
	}

	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(r.baseURL, "/")+"/auth", bytes.NewReader(body))
	if err != nil {
		return jwt.Token{}, fmt.Errorf("could not build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Signature", signature)
	req.Header.Set("User-Agent", userAgent)

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return jwt.Token{}, fmt.Errorf("could not request token: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return jwt.Token{}, fmt.Errorf("could not read token response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var apiErr struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(respBody, &apiErr)
		if apiErr.Error == "" {
			apiErr.Error = http.StatusText(resp.StatusCode)
		}
		return jwt.Token{}, fmt.Errorf("TransIP refused the token request (HTTP %d): %s", resp.StatusCode, apiErr.Error)
	}

	var parsed authResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return jwt.Token{}, fmt.Errorf("could not decode token response: %w", err)
	}

	return jwt.New(parsed.Token)
}
