// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/transip/gotransip/v6/domain"

	"github.com/spinehq/terraform-provider-transip/internal/retry"
)

var (
	_ resource.ResourceWithConfigure   = &DNSRecordResource{}
	_ resource.ResourceWithImportState = &DNSRecordResource{}
)

const defaultDNSTimeout = 10 * time.Minute

var dnsRecordTypes = []string{"A", "AAAA", "ALIAS", "CAA", "CNAME", "DS", "MX", "NAPTR", "NS", "SRV", "SSHFP", "TLSA", "TXT"}

// dnsDomainLocks serialises DNS writes per domain inside one provider
// process: every change is read-modify-write on the domain's entry list.
var dnsDomainLocks sync.Map

func lockDomain(name string) func() {
	m, _ := dnsDomainLocks.LoadOrStore(name, &sync.Mutex{})
	mu := m.(*sync.Mutex) //nolint:forcetypeassert // only *sync.Mutex is stored
	mu.Lock()
	return mu.Unlock
}

// NewDNSRecordResource returns the transip_dns_record resource.
func NewDNSRecordResource() resource.Resource {
	return &DNSRecordResource{}
}

// DNSRecordResource manages all entries of one name and type in a domain
// (a record set), for example every A entry of "www".
type DNSRecordResource struct {
	data *ProviderData
}

type dnsRecordModel struct {
	ID       types.String   `tfsdk:"id"`
	Domain   types.String   `tfsdk:"domain"`
	Name     types.String   `tfsdk:"name"`
	Type     types.String   `tfsdk:"type"`
	Expire   types.Int64    `tfsdk:"expire"`
	Content  types.Set      `tfsdk:"content"`
	Timeouts timeouts.Value `tfsdk:"timeouts"`
}

func (r *DNSRecordResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dns_record"
}

func (r *DNSRecordResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the DNS entries of one name and type in a TransIP domain, for example all `A` " +
			"entries of `www`.\n\n" +
			"Changes are applied in place. New content is added before old content is removed, so changing the " +
			"content never leaves the name without an answer. TransIP cannot change the TTL of an existing entry, " +
			"so a TTL change removes and re-adds each entry. Entries of other names and types in the domain are " +
			"left alone, but don't manage the same name and type in two resources.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "`<domain>/<type>/<name>`, for example `example.com/A/www`.",
				Computed:            true,
			},
			"domain": schema.StringAttribute{
				MarkdownDescription: "The domain, in lower case without a trailing dot, for example `example.com`. Changing it replaces the resource.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					// Entries belong to a domain's zone; the API cannot move them to another domain.
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{domainNameValidator()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The entry name relative to the domain, for example `www`, or `@` for the domain itself. " +
					"Changes in place.",
				Required:   true,
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"type": schema.StringAttribute{
				MarkdownDescription: "The record type: " + "`" + strings.Join(dnsRecordTypes, "`, `") + "`. Changes in place.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(dnsRecordTypes...)},
			},
			"expire": schema.Int64Attribute{
				MarkdownDescription: "TTL in seconds, at least `60`. Defaults to `86400`.",
				Optional:            true, Computed: true,
				Default:    int64default.StaticInt64(86400),
				Validators: []validator.Int64{int64validator.AtLeast(60)},
			},
			"content": schema.SetAttribute{
				MarkdownDescription: "The entry contents, one per entry, for example `[\"203.0.113.10\"]` or " +
					"`[\"10 mx1.example.com.\"]`.",
				Required: true, ElementType: types.StringType,
				Validators: []validator.Set{setvalidator.SizeAtLeast(1)},
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{Create: true, Update: true, Delete: true}),
		},
	}
}

func (r *DNSRecordResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = providerData(req.ProviderData, &resp.Diagnostics)
}

func (r *DNSRecordResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan dnsRecordModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, defaultDNSTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	r.apply(ctx, nil, &plan, true, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *DNSRecordResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state dnsRecordModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Update(ctx, defaultDNSTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	r.apply(ctx, &state, &plan, false, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *DNSRecordResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state dnsRecordModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Delete(ctx, defaultDNSTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	r.apply(ctx, &state, nil, false, &resp.Diagnostics)
}

// apply moves the domain from the entries in old (nil: none) to the
// entries in want (nil: none). It adds before it removes.
func (r *DNSRecordResource) apply(ctx context.Context, old, want *dnsRecordModel, create bool, diags *diag.Diagnostics) {
	ref := want
	if ref == nil {
		ref = old
	}
	domainName := ref.Domain.ValueString()
	unlock := lockDomain(domainName)
	defer unlock()

	repo := domain.Repository{Client: r.data.Client}
	var current []domain.DNSEntry
	err := retry.Do(ctx, func() error {
		var err error
		current, err = repo.GetDNSEntries(domainName)
		return err
	})
	if err != nil {
		if want == nil && retry.IsNotFound(err) {
			return // domain gone, nothing to delete
		}
		diags.AddError("Unable to read DNS entries", fmt.Sprintf("Reading DNS entries of %s failed: %s", domainName, err))
		return
	}

	var wanted []domain.DNSEntry
	if want != nil {
		wanted = r.entries(ctx, want, diags)
		if diags.HasError() {
			return
		}
		// A new record set, or one renamed or retyped onto another key, must
		// not take over entries that already exist there.
		moved := old != nil && (old.Name.ValueString() != want.Name.ValueString() || old.Type.ValueString() != want.Type.ValueString())
		if create || moved {
			for _, e := range current {
				if e.Name == want.Name.ValueString() && e.Type == want.Type.ValueString() {
					diags.AddError("DNS record already exists",
						fmt.Sprintf("%s already has %s entries for %q. Import them with id %q, or remove them, "+
							"instead of managing them from this resource.",
							domainName, e.Type, e.Name, dnsRecordID(domainName, e.Type, e.Name)))
					return
				}
			}
		}
	}

	var oldName, oldType string
	if old != nil {
		oldName, oldType = old.Name.ValueString(), old.Type.ValueString()
	}

	has := func(list []domain.DNSEntry, e domain.DNSEntry) bool { return slices.Contains(list, e) }

	removeStale := func() bool {
		for _, c := range current {
			owned := old != nil && c.Name == oldName && c.Type == oldType
			if want != nil && c.Name == want.Name.ValueString() && c.Type == want.Type.ValueString() {
				owned = true
			}
			if !owned || has(wanted, c) {
				continue
			}
			// Skip old-TTL copies: adding the new TTL removes them.
			if slices.ContainsFunc(wanted, func(w domain.DNSEntry) bool {
				return w.Name == c.Name && w.Type == c.Type && w.Content == c.Content
			}) {
				continue
			}
			if err := retry.Do(ctx, func() error { return repo.RemoveDNSEntry(domainName, c) }); err != nil && !retry.IsNotFound(err) {
				diags.AddError("Unable to remove DNS entry", fmt.Sprintf("Removing %s %s %q from %s failed: %s", c.Name, c.Type, c.Content, domainName, err))
				return false
			}
		}
		return true
	}

	// A CNAME cannot share its name with any other record, so a type change
	// to or from CNAME on the same name has to remove the old set first.
	// Everywhere else new entries go in before old ones come out.
	removeFirst := old != nil && want != nil && oldName == want.Name.ValueString() && oldType != want.Type.ValueString() &&
		(oldType == "CNAME" || want.Type.ValueString() == "CNAME")
	if removeFirst && !removeStale() {
		return
	}

	for _, e := range wanted {
		if has(current, e) {
			continue
		}
		// TransIP rejects an entry that differs from an existing one only in
		// TTL, so drop the old TTL version of the same content first.
		for _, c := range current {
			if c.Name == e.Name && c.Type == e.Type && c.Content == e.Content && c.Expire != e.Expire {
				if err := retry.Do(ctx, func() error { return repo.RemoveDNSEntry(domainName, c) }); err != nil && !retry.IsNotFound(err) {
					diags.AddError("Unable to update DNS entry TTL", fmt.Sprintf("%s: %s", domainName, err))
					return
				}
			}
		}
		if err := retry.DoOnce(ctx, func() error { return repo.AddDNSEntry(domainName, e) }); err != nil {
			diags.AddError("Unable to add DNS entry", fmt.Sprintf("Adding %s %s %q to %s failed: %s", e.Name, e.Type, e.Content, domainName, err))
			return
		}
	}

	if !removeFirst && !removeStale() {
		return
	}

	if want != nil {
		want.ID = types.StringValue(dnsRecordID(domainName, want.Type.ValueString(), want.Name.ValueString()))
	}
}

func (r *DNSRecordResource) entries(ctx context.Context, m *dnsRecordModel, diags *diag.Diagnostics) []domain.DNSEntry {
	var contents []string
	diags.Append(m.Content.ElementsAs(ctx, &contents, false)...)
	slices.Sort(contents)
	out := make([]domain.DNSEntry, 0, len(contents))
	for _, c := range contents {
		out = append(out, domain.DNSEntry{
			Name: m.Name.ValueString(), Type: m.Type.ValueString(), Expire: int(m.Expire.ValueInt64()), Content: c,
		})
	}
	return out
}

func (r *DNSRecordResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state dnsRecordModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	domainName, typ, name := state.Domain.ValueString(), state.Type.ValueString(), state.Name.ValueString()
	repo := domain.Repository{Client: r.data.Client}
	var current []domain.DNSEntry
	err := retry.Do(ctx, func() error {
		var err error
		current, err = repo.GetDNSEntries(domainName)
		return err
	})
	if retry.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to read DNS entries", fmt.Sprintf("Reading DNS entries of %s failed: %s", domainName, err))
		return
	}

	var contents []string
	var expire int64
	for _, e := range current {
		if e.Name == name && e.Type == typ {
			contents = append(contents, e.Content)
			expire = int64(e.Expire)
		}
	}
	if len(contents) == 0 {
		resp.State.RemoveResource(ctx)
		return
	}

	set, d := types.SetValueFrom(ctx, types.StringType, contents)
	resp.Diagnostics.Append(d...)
	state.Content = set
	state.Expire = types.Int64Value(expire)
	state.ID = types.StringValue(dnsRecordID(domainName, typ, name))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *DNSRecordResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.SplitN(req.ID, "/", 3)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("Expected <domain>/<type>/<name>, for example example.com/A/www, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("domain"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("type"), parts[1])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), parts[2])...)
}

func dnsRecordID(domainName, typ, name string) string {
	return domainName + "/" + typ + "/" + name
}

// domainNameValidator accepts lower-case domain names without a trailing
// dot, the form TransIP returns, so state never differs from config by case.
func domainNameValidator() validator.String {
	return stringvalidator.RegexMatches(
		regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`),
		"must be a lower-case domain name without a trailing dot")
}
