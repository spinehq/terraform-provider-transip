// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/transip/gotransip/v6/repository"

	"github.com/spinehq/terraform-provider-transip/internal/client"
)

// testAccProtoV6ProviderFactories runs the real provider. Each acceptance
// test chooses its authentication in its provider block.
var testAccProtoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"transip": providerserver.NewProtocol6WithError(New("test")()),
}

// testProviderFactoriesWithURL runs the provider against a fake API.
func testProviderFactoriesWithURL(url string) map[string]func() (tfprotov6.ProviderServer, error) {
	p := &TransipProvider{
		version: "test",
		newClient: func(cfg client.Config) (repository.Client, error) {
			cfg.URL = url
			return client.New(cfg)
		},
	}
	return map[string]func() (tfprotov6.ProviderServer, error){
		"transip": providerserver.NewProtocol6WithError(p),
	}
}

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestResolveConfig(t *testing.T) {
	null := TransipProviderModel{
		AccountName:         types.StringNull(),
		PrivateKey:          types.StringNull(),
		AccessToken:         types.StringNull(),
		ReadOnly:            types.BoolNull(),
		WhitelistOnlyTokens: types.BoolNull(),
		TestMode:            types.BoolNull(),
		Demo:                types.BoolNull(),
	}
	with := func(f func(*TransipProviderModel)) TransipProviderModel {
		m := null
		f(&m)
		return m
	}

	cases := map[string]struct {
		model   TransipProviderModel
		env     map[string]string
		want    client.Config
		wantErr string
	}{
		"nothing set": {
			model: null, wantErr: "Missing TransIP credentials",
		},
		"demo from config": {
			model: with(func(m *TransipProviderModel) { m.Demo = types.BoolValue(true) }),
			want:  client.Config{Demo: true},
		},
		"demo from env": {
			model: null, env: map[string]string{EnvDemo: "1"},
			want: client.Config{Demo: true},
		},
		"key from env": {
			model: null,
			env:   map[string]string{EnvAccountName: "acme", EnvPrivateKey: "KEY", EnvTestMode: "true"},
			want:  client.Config{AccountName: "acme", PrivateKey: "KEY", TestMode: true},
		},
		"whitelist only from env": {
			model: null,
			env:   map[string]string{EnvAccountName: "acme", EnvPrivateKey: "KEY", EnvWhitelistOnlyTokens: "1"},
			want:  client.Config{AccountName: "acme", PrivateKey: "KEY", WhitelistOnly: true},
		},
		"whitelist only from config": {
			model: with(func(m *TransipProviderModel) {
				m.AccountName, m.PrivateKey = types.StringValue("acme"), types.StringValue("KEY")
				m.WhitelistOnlyTokens = types.BoolValue(true)
			}),
			env:  map[string]string{EnvWhitelistOnlyTokens: "0"},
			want: client.Config{AccountName: "acme", PrivateKey: "KEY", WhitelistOnly: true},
		},
		"config wins over env": {
			model: with(func(m *TransipProviderModel) {
				m.AccountName = types.StringValue("from-config")
				m.ReadOnly = types.BoolValue(false)
			}),
			env:  map[string]string{EnvAccountName: "from-env", EnvPrivateKey: "KEY", EnvReadOnly: "1"},
			want: client.Config{AccountName: "from-config", PrivateKey: "KEY", ReadOnly: false},
		},
		"token": {
			model: with(func(m *TransipProviderModel) { m.AccessToken = types.StringValue("TOKEN") }),
			want:  client.Config{AccessToken: "TOKEN"},
		},
		"key and token conflict": {
			model:   with(func(m *TransipProviderModel) { m.AccessToken = types.StringValue("TOKEN") }),
			env:     map[string]string{EnvPrivateKey: "KEY", EnvAccountName: "acme"},
			wantErr: "Conflicting TransIP credentials",
		},
		"demo and token conflict": {
			model:   with(func(m *TransipProviderModel) { m.Demo = types.BoolValue(true) }),
			env:     map[string]string{EnvAccessToken: "TOKEN"},
			wantErr: "Conflicting TransIP credentials",
		},
		"key without account": {
			model:   with(func(m *TransipProviderModel) { m.PrivateKey = types.StringValue("KEY") }),
			wantErr: "Missing TransIP account name",
		},
		"bad bool env": {
			model:   null,
			env:     map[string]string{EnvDemo: "yes please"},
			wantErr: "Invalid environment variable",
		},
		"unknown value": {
			model:   with(func(m *TransipProviderModel) { m.PrivateKey = types.StringUnknown() }),
			wantErr: "Unknown provider configuration value",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, diags := resolveConfig(tc.model, env(tc.env))
			if tc.wantErr != "" {
				if !diags.HasError() {
					t.Fatalf("expected error %q, got none", tc.wantErr)
				}
				var summaries []string
				for _, d := range diags.Errors() {
					summaries = append(summaries, d.Summary())
				}
				if !strings.Contains(strings.Join(summaries, "|"), tc.wantErr) {
					t.Fatalf("expected error %q, got %v", tc.wantErr, summaries)
				}
				return
			}
			if diags.HasError() {
				t.Fatalf("unexpected errors: %v", diags)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
