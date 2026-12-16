// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"os"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/transip/gotransip/v6/repository"

	"github.com/spinehq/terraform-provider-transip/internal/client"
)

// Environment variables read by the provider. Explicit configuration always
// wins over the environment.
const (
	EnvAccountName = "TRANSIP_ACCOUNT_NAME"
	EnvPrivateKey  = "TRANSIP_PRIVATE_KEY"
	EnvAccessToken = "TRANSIP_ACCESS_TOKEN"
	EnvReadOnly    = "TRANSIP_READ_ONLY"
	// EnvWhitelistOnlyTokens sets whitelist_only_tokens.
	EnvWhitelistOnlyTokens = "TRANSIP_WHITELIST_ONLY_TOKENS"
	EnvTestMode            = "TRANSIP_TEST_MODE"
	EnvDemo                = "TRANSIP_DEMO"
)

var _ provider.Provider = &TransipProvider{}

// TransipProvider is the TransIP provider.
type TransipProvider struct {
	// version is set to the provider version on release, "dev" when the
	// provider is built and run locally, and "test" in acceptance tests.
	version string

	// newClient builds the API client. Tests override it.
	newClient func(client.Config) (repository.Client, error)
}

// TransipProviderModel is the provider configuration.
type TransipProviderModel struct {
	AccountName         types.String `tfsdk:"account_name"`
	PrivateKey          types.String `tfsdk:"private_key"`
	AccessToken         types.String `tfsdk:"access_token"`
	ReadOnly            types.Bool   `tfsdk:"read_only"`
	WhitelistOnlyTokens types.Bool   `tfsdk:"whitelist_only_tokens"`
	TestMode            types.Bool   `tfsdk:"test_mode"`
	Demo                types.Bool   `tfsdk:"demo"`
}

// ProviderData is handed to every resource and data source.
type ProviderData struct {
	Client repository.Client
}

// New returns a provider factory.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &TransipProvider{version: version, newClient: client.New}
	}
}

func (p *TransipProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "transip"
	resp.Version = p.version
}

func (p *TransipProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The TransIP provider manages [TransIP](https://www.transip.nl) resources through the " +
			"[TransIP REST API v6](https://api.transip.nl/rest/docs.html).\n\n" +
			"Authenticate with exactly one of: `private_key` plus `account_name` (recommended), `access_token`, " +
			"or `demo = true` for the public TransIP demo account.",
		Attributes: map[string]schema.Attribute{
			"account_name": schema.StringAttribute{
				MarkdownDescription: "TransIP account (login) name. Required with `private_key`. " +
					"Can also be set with the `" + EnvAccountName + "` environment variable.",
				Optional: true,
			},
			"private_key": schema.StringAttribute{
				MarkdownDescription: "Contents of the PEM private key generated in the TransIP control panel. " +
					"The provider uses it to request a short-lived API token with a unique label for each run. " +
					"Conflicts with `access_token`. Can also be set with the `" + EnvPrivateKey + "` environment variable.",
				Optional:  true,
				Sensitive: true,
			},
			"access_token": schema.StringAttribute{
				MarkdownDescription: "A pre-generated TransIP API access token (JWT). The provider cannot refresh it, " +
					"so it must outlive the run. Conflicts with `private_key`. " +
					"Can also be set with the `" + EnvAccessToken + "` environment variable.",
				Optional:  true,
				Sensitive: true,
			},
			"read_only": schema.BoolAttribute{
				MarkdownDescription: "Request read-only tokens, so the API rejects every change. Has no effect with `access_token`, whose mode is fixed when it is created. Defaults to `false`. " +
					"Can also be set with `" + EnvReadOnly + "=1`.",
				Optional: true,
			},
			"whitelist_only_tokens": schema.BoolAttribute{
				MarkdownDescription: "Request tokens that only work from the IP addresses on the account's API whitelist. " +
					"By default the provider requests tokens that work from any IP address, because CI runners and NAT gateways " +
					"often use more than one. Turn this on when every run comes from a whitelisted address. " +
					"Has no effect with `access_token`, whose scope is fixed when it is created. Defaults to `false`. " +
					"Can also be set with `" + EnvWhitelistOnlyTokens + "=1`.",
				Optional: true,
			},
			"test_mode": schema.BoolAttribute{
				MarkdownDescription: "Use TransIP API test mode: requests are validated but never executed. Defaults to `false`. " +
					"Can also be set with `" + EnvTestMode + "=1`.",
				Optional: true,
			},
			"demo": schema.BoolAttribute{
				MarkdownDescription: "Use the public TransIP demo account instead of your own credentials. " +
					"Useful for trying the provider and for acceptance tests. Conflicts with all credentials. " +
					"Defaults to `false`. Can also be set with `" + EnvDemo + "=1`.",
				Optional: true,
			},
		},
	}
}

func (p *TransipProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var data TransipProviderModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	cfg, diags := resolveConfig(data, os.Getenv)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	c, err := p.newClient(cfg)
	if err != nil {
		resp.Diagnostics.AddError("Unable to create TransIP API client", err.Error())
		return
	}

	pd := &ProviderData{Client: c}
	resp.DataSourceData = pd
	resp.ResourceData = pd
}

// resolveConfig merges provider configuration with the environment and
// checks that exactly one authentication method is selected.
func resolveConfig(data TransipProviderModel, getenv func(string) string) (client.Config, diag.Diagnostics) {
	var diags diag.Diagnostics

	unknown := map[string]bool{
		"account_name":          data.AccountName.IsUnknown(),
		"private_key":           data.PrivateKey.IsUnknown(),
		"access_token":          data.AccessToken.IsUnknown(),
		"read_only":             data.ReadOnly.IsUnknown(),
		"whitelist_only_tokens": data.WhitelistOnlyTokens.IsUnknown(),
		"test_mode":             data.TestMode.IsUnknown(),
		"demo":                  data.Demo.IsUnknown(),
	}
	for attr, isUnknown := range unknown {
		if isUnknown {
			diags.AddAttributeError(path.Root(attr), "Unknown provider configuration value",
				fmt.Sprintf("The provider cannot be configured because %q is not known until apply. "+
					"Set it to a static value or use the environment variable instead.", attr))
		}
	}
	if diags.HasError() {
		return client.Config{}, diags
	}

	str := func(v types.String, env string) string {
		if !v.IsNull() {
			return v.ValueString()
		}
		return getenv(env)
	}
	boolean := func(v types.Bool, env, attr string) bool {
		if !v.IsNull() {
			return v.ValueBool()
		}
		raw := getenv(env)
		if raw == "" {
			return false
		}
		b, err := strconv.ParseBool(raw)
		if err != nil {
			diags.AddAttributeError(path.Root(attr), "Invalid environment variable",
				fmt.Sprintf("%s must be a boolean (1, 0, true or false), got %q.", env, raw))
		}
		return b
	}

	cfg := client.Config{
		AccountName:   str(data.AccountName, EnvAccountName),
		PrivateKey:    str(data.PrivateKey, EnvPrivateKey),
		AccessToken:   str(data.AccessToken, EnvAccessToken),
		ReadOnly:      boolean(data.ReadOnly, EnvReadOnly, "read_only"),
		WhitelistOnly: boolean(data.WhitelistOnlyTokens, EnvWhitelistOnlyTokens, "whitelist_only_tokens"),
		TestMode:      boolean(data.TestMode, EnvTestMode, "test_mode"),
		Demo:          boolean(data.Demo, EnvDemo, "demo"),
	}

	switch {
	case cfg.Demo && (cfg.PrivateKey != "" || cfg.AccessToken != ""):
		diags.AddAttributeError(path.Root("demo"), "Conflicting TransIP credentials",
			"demo = true uses the public TransIP demo account and cannot be combined with private_key or access_token "+
				"(set in the configuration or through "+EnvPrivateKey+" / "+EnvAccessToken+").")
	case cfg.PrivateKey != "" && cfg.AccessToken != "":
		diags.AddAttributeError(path.Root("access_token"), "Conflicting TransIP credentials",
			"Set either private_key or access_token, not both (set in the configuration or through "+
				EnvPrivateKey+" / "+EnvAccessToken+").")
	case cfg.PrivateKey != "" && cfg.AccountName == "":
		diags.AddAttributeError(path.Root("account_name"), "Missing TransIP account name",
			"account_name (or "+EnvAccountName+") is required when authenticating with private_key.")
	case !cfg.Demo && cfg.PrivateKey == "" && cfg.AccessToken == "":
		diags.AddError("Missing TransIP credentials",
			"Set private_key and account_name, or access_token, or demo = true. "+
				"Each can also come from the environment: "+EnvPrivateKey+", "+EnvAccountName+", "+EnvAccessToken+", "+EnvDemo+".")
	}

	return cfg, diags
}

func (p *TransipProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewVpsFirewallResource,
		NewVpsResource,
		NewDNSRecordResource,
		NewSSHKeyResource,
		NewDomainResource,
		NewVpsSnapshotResource,
	}
}

func (p *TransipProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewVpsDataSource,
		NewVPSListDataSource,
		NewProductsDataSource,
		NewAvailabilityZonesDataSource,
		NewDomainDataSource,
		NewDomainsDataSource,
		NewSSHKeyDataSource,
		NewVpsSnapshotsDataSource,
	}
}

// providerData extracts ProviderData in Configure methods. It returns nil
// (without diagnostics) when the provider is not configured yet.
func providerData(raw any, diags *diag.Diagnostics) *ProviderData {
	if raw == nil {
		return nil
	}
	pd, ok := raw.(*ProviderData)
	if !ok {
		diags.AddError("Unexpected provider data type",
			fmt.Sprintf("Expected *ProviderData, got %T. Please report this issue to the provider developers.", raw))
		return nil
	}
	return pd
}
