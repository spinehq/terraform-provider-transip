// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/transip/gotransip/v6/domain"
	"github.com/transip/gotransip/v6/sshkey"
	"github.com/transip/gotransip/v6/vps"

	"github.com/spinehq/terraform-provider-transip/internal/retry"
)

var (
	_ datasource.DataSourceWithConfigure        = &VPSListDataSource{}
	_ datasource.DataSourceWithConfigure        = &DomainDataSource{}
	_ datasource.DataSourceWithConfigure        = &DomainsDataSource{}
	_ datasource.DataSourceWithConfigure        = &SSHKeyDataSource{}
	_ datasource.DataSourceWithConfigValidators = &SSHKeyDataSource{}
)

func tagsAttribute(what string) schema.ListAttribute {
	return schema.ListAttribute{
		MarkdownDescription: "Only list " + what + " that have all of these tags.",
		Optional:            true, ElementType: types.StringType,
	}
}

func tagsID(tags []string) types.String {
	if len(tags) == 0 {
		return types.StringValue("all")
	}
	t := slices.Clone(tags)
	slices.Sort(t)
	return types.StringValue("tags:" + strings.Join(t, ","))
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ---- transip_vps_list ----

// NewVPSListDataSource returns the transip_vps_list data source.
func NewVPSListDataSource() datasource.DataSource { return &VPSListDataSource{} }

// VPSListDataSource lists the VPSs in the account.
type VPSListDataSource struct{ data *ProviderData }

type vpsListModel struct {
	ID    types.String `tfsdk:"id"`
	Tags  []string     `tfsdk:"tags"`
	Names []string     `tfsdk:"names"`
	Items []vpsSummary `tfsdk:"items"`
}

type vpsSummary struct {
	Name             string   `tfsdk:"name"`
	UUID             string   `tfsdk:"uuid"`
	Description      string   `tfsdk:"description"`
	ProductName      string   `tfsdk:"product_name"`
	OperatingSystem  string   `tfsdk:"operating_system"`
	Status           string   `tfsdk:"status"`
	IPAddress        string   `tfsdk:"ip_address"`
	AvailabilityZone string   `tfsdk:"availability_zone"`
	IsCustomerLocked bool     `tfsdk:"is_customer_locked"`
	Tags             []string `tfsdk:"tags"`
}

func (d *VPSListDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vps_list"
}

func (d *VPSListDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Computed: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists the VPSs in the account, optionally filtered by tags. Use `transip_vps` for " +
			"the full details of one VPS.",
		Attributes: map[string]schema.Attribute{
			"id":    str("`all`, or `tags:` followed by the sorted, comma-separated tags, for example `tags:a,b`."),
			"tags":  tagsAttribute("VPSs"),
			"names": schema.ListAttribute{MarkdownDescription: "VPS names, sorted.", Computed: true, ElementType: types.StringType},
			"items": schema.ListNestedAttribute{
				MarkdownDescription: "The VPSs, sorted by name.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"name":               str("The unique VPS name."),
					"uuid":               str("The unique identifier of the VPS."),
					"description":        str("The VPS description."),
					"product_name":       str("The product, for example `vps-bladevps-x1`."),
					"operating_system":   str("The installed operating system."),
					"status":             str("The VPS status, for example `running`."),
					"ip_address":         str("The main IPv4 address."),
					"availability_zone":  str("The availability zone."),
					"is_customer_locked": schema.BoolAttribute{MarkdownDescription: "Whether the VPS is locked by the customer.", Computed: true},
					"tags":               schema.ListAttribute{MarkdownDescription: "Tags on the VPS.", Computed: true, ElementType: types.StringType},
				}},
			},
		},
	}
}

func (d *VPSListDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = providerData(req.ProviderData, &resp.Diagnostics)
}

func (d *VPSListDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m vpsListModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	repo := vps.Repository{Client: d.data.Client}
	var all []vps.Vps
	err := retry.Do(ctx, func() error {
		var err error
		if len(m.Tags) > 0 {
			all, err = repo.GetAllByTags(m.Tags)
		} else {
			all, err = repo.GetAll()
		}
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to list VPSs", err.Error())
		return
	}
	slices.SortFunc(all, func(a, b vps.Vps) int { return cmp.Compare(a.Name, b.Name) })

	m.ID = tagsID(m.Tags)
	m.Names, m.Items = []string{}, []vpsSummary{}
	osNames := newOSNamer(d.data.Client)
	for _, v := range all {
		m.Names = append(m.Names, v.Name)
		m.Items = append(m.Items, vpsSummary{
			Name: v.Name, UUID: v.UUID, Description: v.Description, ProductName: v.ProductName,
			OperatingSystem: osNames.name(ctx, v.OperatingSystem), Status: string(v.Status), IPAddress: v.IPAddress,
			AvailabilityZone: v.AvailabilityZone, IsCustomerLocked: v.IsCustomerLocked, Tags: nonNil(v.Tags),
		})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// ---- transip_domains ----

// NewDomainsDataSource returns the transip_domains data source.
func NewDomainsDataSource() datasource.DataSource { return &DomainsDataSource{} }

// DomainsDataSource lists the domains in the account.
type DomainsDataSource struct{ data *ProviderData }

type domainsModel struct {
	ID      types.String `tfsdk:"id"`
	Tags    []string     `tfsdk:"tags"`
	Domains []string     `tfsdk:"domains"`
}

func (d *DomainsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_domains"
}

func (d *DomainsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists the domain names in the account, optionally filtered by tags.",
		Attributes: map[string]schema.Attribute{
			"id":   schema.StringAttribute{MarkdownDescription: "`all`, or `tags:` followed by the sorted, comma-separated tags, for example `tags:a,b`.", Computed: true},
			"tags": tagsAttribute("domains"),
			"domains": schema.ListAttribute{
				MarkdownDescription: "Domain names, sorted.", Computed: true, ElementType: types.StringType,
			},
		},
	}
}

func (d *DomainsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = providerData(req.ProviderData, &resp.Diagnostics)
}

func (d *DomainsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m domainsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	repo := domain.Repository{Client: d.data.Client}
	var all []domain.Domain
	err := retry.Do(ctx, func() error {
		var err error
		if len(m.Tags) > 0 {
			all, err = repo.GetAllByTags(m.Tags)
		} else {
			all, err = repo.GetAll()
		}
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to list domains", err.Error())
		return
	}
	m.ID = tagsID(m.Tags)
	m.Domains = []string{}
	for _, dm := range all {
		m.Domains = append(m.Domains, dm.Name)
	}
	slices.Sort(m.Domains)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// ---- transip_domain ----

// NewDomainDataSource returns the transip_domain data source.
func NewDomainDataSource() datasource.DataSource { return &DomainDataSource{} }

// DomainDataSource looks up one domain and its nameservers.
type DomainDataSource struct{ data *ProviderData }

type domainDataModel struct {
	ID                 types.String      `tfsdk:"id"`
	Name               types.String      `tfsdk:"name"`
	Nameservers        []nameserverModel `tfsdk:"nameservers"`
	Tags               []string          `tfsdk:"tags"`
	AuthCode           types.String      `tfsdk:"authcode"`
	CancellationDate   types.String      `tfsdk:"cancellation_date"`
	CancellationStatus types.String      `tfsdk:"cancellation_status"`
	IsDNSOnly          types.Bool        `tfsdk:"is_dns_only"`
	IsTransferLocked   types.Bool        `tfsdk:"is_transfer_locked"`
	IsWhitelabel       types.Bool        `tfsdk:"is_whitelabel"`
	RegistrationDate   types.String      `tfsdk:"registration_date"`
	RenewalDate        types.String      `tfsdk:"renewal_date"`
	Status             types.String      `tfsdk:"status"`
}

type nameserverModel struct {
	Hostname string `tfsdk:"hostname"`
	IPv4     string `tfsdk:"ipv4"`
	IPv6     string `tfsdk:"ipv6"`
}

func (d *DomainDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_domain"
}

func (d *DomainDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Computed: true}
	}
	boolean := func(desc string) schema.BoolAttribute {
		return schema.BoolAttribute{MarkdownDescription: desc, Computed: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Looks up a domain in the account.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				MarkdownDescription: "The domain name including its TLD, in lower case, for example `example.com`.",
				Required:            true, Validators: []validator.String{domainNameValidator()},
			},
			"id": str("The domain name."),
			"nameservers": schema.ListNestedAttribute{
				MarkdownDescription: "The domain's nameservers.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"hostname": str("The nameserver hostname."),
					"ipv4":     str("IPv4 glue record, or empty."),
					"ipv6":     str("IPv6 glue record, or empty."),
				}},
			},
			"tags":                schema.ListAttribute{MarkdownDescription: "Tags on the domain.", Computed: true, ElementType: types.StringType},
			"authcode":            schema.StringAttribute{MarkdownDescription: "The transfer (EPP) code from the registry.", Computed: true, Sensitive: true},
			"cancellation_date":   str("When the domain was cancelled, as `YYYY-MM-DD hh:mm:ss`. Empty while the domain is active."),
			"cancellation_status": str("Cancellation status, for example `cancelled`. Empty while the domain is active."),
			"is_dns_only":         boolean("Whether TransIP only hosts DNS for this domain."),
			"is_transfer_locked":  boolean("Whether the domain is locked against transfers at the registry."),
			"is_whitelabel":       boolean("Whether the domain is in your whitelabel account."),
			"registration_date":   str("Registration date, as `YYYY-MM-DD`."),
			"renewal_date":        str("Next renewal date, as `YYYY-MM-DD`."),
			"status":              str("Registration status reported by TransIP."),
		},
	}
}

func (d *DomainDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = providerData(req.ProviderData, &resp.Diagnostics)
}

func (d *DomainDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m domainDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := m.Name.ValueString()
	repo := domain.Repository{Client: d.data.Client}
	var dm domain.Domain
	var ns []domain.Nameserver
	err := retry.Do(ctx, func() error {
		var err error
		if dm, err = repo.GetByDomainName(name); err != nil {
			return err
		}
		ns, err = repo.GetNameservers(name)
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to read domain", fmt.Sprintf("Looking up %q failed: %s", name, err))
		return
	}

	m.ID = types.StringValue(dm.Name)
	m.Name = types.StringValue(dm.Name)
	m.Tags = nonNil(dm.Tags)
	m.AuthCode = types.StringValue(dm.AuthCode)
	m.CancellationDate = types.StringValue(formatDate(dm.CancellationDate.Time, "2006-01-02 15:04:05"))
	m.CancellationStatus = types.StringValue(dm.CancellationStatus)
	m.IsDNSOnly = types.BoolValue(dm.IsDNSOnly)
	m.IsTransferLocked = types.BoolValue(dm.IsTransferLocked)
	m.IsWhitelabel = types.BoolValue(dm.IsWhitelabel)
	m.RegistrationDate = types.StringValue(formatDate(dm.RegistrationDate.Time, "2006-01-02"))
	m.RenewalDate = types.StringValue(formatDate(dm.RenewalDate.Time, "2006-01-02"))
	m.Status = types.StringValue(dm.Status)
	m.Nameservers = []nameserverModel{}
	for _, n := range ns {
		e := nameserverModel{Hostname: n.Hostname}
		if n.IPv4 != nil {
			e.IPv4 = n.IPv4.String()
		}
		if n.IPv6 != nil {
			e.IPv6 = n.IPv6.String()
		}
		m.Nameservers = append(m.Nameservers, e)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// ---- transip_sshkey ----

// NewSSHKeyDataSource returns the transip_sshkey data source.
func NewSSHKeyDataSource() datasource.DataSource { return &SSHKeyDataSource{} }

// SSHKeyDataSource finds one SSH key by ID, description, key or fingerprint.
type SSHKeyDataSource struct{ data *ProviderData }

type sshKeyDataModel struct {
	ID             types.String `tfsdk:"id"`
	Description    types.String `tfsdk:"description"`
	Key            types.String `tfsdk:"key"`
	MD5Fingerprint types.String `tfsdk:"md5_fingerprint"`
	CreationDate   types.String `tfsdk:"creation_date"`
}

func (d *SSHKeyDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_sshkey"
}

func (d *SSHKeyDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	filter := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Optional: true, Computed: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Finds one SSH key in the account. Set at least one of `id`, `description`, `key` or " +
			"`md5_fingerprint`; every one you set must match, and exactly one key may match.",
		Attributes: map[string]schema.Attribute{
			"id":              filter("The numeric SSH key ID."),
			"description":     filter("The key's name."),
			"key":             filter("The public key in OpenSSH format. Leading and trailing whitespace is ignored."),
			"md5_fingerprint": filter("MD5 fingerprint of the key."),
			"creation_date": schema.StringAttribute{
				MarkdownDescription: "When the key was added, as `YYYY-MM-DD hh:mm:ss`.", Computed: true,
			},
		},
	}
}

func (d *SSHKeyDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{datasourcevalidator.AtLeastOneOf(
		path.MatchRoot("id"), path.MatchRoot("description"), path.MatchRoot("key"), path.MatchRoot("md5_fingerprint"),
	)}
}

func (d *SSHKeyDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = providerData(req.ProviderData, &resp.Diagnostics)
}

func (d *SSHKeyDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m sshKeyDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	repo := sshkey.Repository{Client: d.data.Client}
	var all []sshkey.SSHKey
	err := retry.Do(ctx, func() error {
		var err error
		all, err = repo.GetAll()
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to list SSH keys", err.Error())
		return
	}

	var matches []sshkey.SSHKey
	for _, k := range all {
		if !m.ID.IsNull() && m.ID.ValueString() != strconv.FormatInt(k.ID, 10) ||
			!m.Description.IsNull() && m.Description.ValueString() != k.Description ||
			!m.Key.IsNull() && strings.TrimSpace(m.Key.ValueString()) != strings.TrimSpace(k.Key) ||
			!m.MD5Fingerprint.IsNull() && !strings.EqualFold(m.MD5Fingerprint.ValueString(), k.MD5Fingerprint) {
			continue
		}
		matches = append(matches, k)
	}
	switch len(matches) {
	case 0:
		resp.Diagnostics.AddError("No matching SSH key", "No SSH key in the account matches every attribute you set.")
		return
	case 1:
	default:
		ids := make([]string, len(matches))
		for i, k := range matches {
			ids[i] = strconv.FormatInt(k.ID, 10)
		}
		resp.Diagnostics.AddError("More than one matching SSH key",
			fmt.Sprintf("SSH keys %s all match. Set id or key to pick one.", strings.Join(ids, ", ")))
		return
	}
	k := matches[0]
	m.ID = types.StringValue(strconv.FormatInt(k.ID, 10))
	m.Description = types.StringValue(k.Description)
	if m.Key.IsNull() {
		// Keep a configured key as written, so whitespace differences don't
		// trip Terraform's check that configured values are kept.
		m.Key = types.StringValue(k.Key)
	}
	if m.MD5Fingerprint.IsNull() {
		m.MD5Fingerprint = types.StringValue(k.MD5Fingerprint)
	}
	m.CreationDate = types.StringValue(formatDate(k.CreationDate.Time, "2006-01-02 15:04:05"))
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
