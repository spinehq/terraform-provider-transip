// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/transip/gotransip/v6"
	"github.com/transip/gotransip/v6/domain"

	"github.com/spinehq/terraform-provider-transip/internal/retry"
	"github.com/spinehq/terraform-provider-transip/internal/wait"
)

var (
	_ resource.ResourceWithConfigure   = &DomainResource{}
	_ resource.ResourceWithImportState = &DomainResource{}
	_ resource.ResourceWithModifyPlan  = &DomainResource{}
)

// domainPollInterval is how often Create polls for a newly registered
// domain. Tests lower it.
var domainPollInterval = 10 * time.Second

// NewDomainResource returns the transip_domain resource.
func NewDomainResource() resource.Resource {
	return &DomainResource{}
}

// DomainResource registers a domain, or adopts one through import, and
// manages its tags and transfer lock. Destroying it keeps the domain unless
// cancel_on_destroy is set.
type DomainResource struct {
	data *ProviderData
}

type domainModel struct {
	ID                 types.String   `tfsdk:"id"`
	Name               types.String   `tfsdk:"name"`
	Tags               types.Set      `tfsdk:"tags"`
	IsTransferLocked   types.Bool     `tfsdk:"is_transfer_locked"`
	CancelOnDestroy    types.Bool     `tfsdk:"cancel_on_destroy"`
	AuthCode           types.String   `tfsdk:"authcode"`
	IsDNSOnly          types.Bool     `tfsdk:"is_dns_only"`
	IsWhitelabel       types.Bool     `tfsdk:"is_whitelabel"`
	RegistrationDate   types.String   `tfsdk:"registration_date"`
	RenewalDate        types.String   `tfsdk:"renewal_date"`
	CancellationDate   types.String   `tfsdk:"cancellation_date"`
	CancellationStatus types.String   `tfsdk:"cancellation_status"`
	Status             types.String   `tfsdk:"status"`
	Timeouts           timeouts.Value `tfsdk:"timeouts"`
}

func (r *DomainResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_domain"
}

func (r *DomainResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keepStr := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	keepBool := []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Registers a domain at TransIP, or manages one already in your account through import.\n\n" +
			"~> **Registering a domain is billable.** Creating this resource orders the domain.\n\n" +
			"**Destroying this resource keeps the domain.** By default `terraform destroy` only removes the domain " +
			"from Terraform state; the domain stays registered and keeps renewing. Set `cancel_on_destroy = true` " +
			"to cancel it at the end of its current contract term instead. The provider never cancels a domain " +
			"immediately. (The aequitas provider cancelled domains immediately on destroy.)",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The domain name.",
				Computed:            true, PlanModifiers: keepStr,
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The domain name including its TLD, in lower case, for example `example.com`.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					// A domain name is the registration itself; TransIP cannot rename one.
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{domainNameValidator()},
			},
			"tags": schema.SetAttribute{
				MarkdownDescription: "Tags on the domain in the TransIP control panel. Changes in place. " +
					"When omitted, existing tags are left alone.",
				ElementType: types.StringType,
				Optional:    true, Computed: true,
				PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
			},
			"is_transfer_locked": schema.BoolAttribute{
				MarkdownDescription: "Whether the domain is locked against transfers at the registry. Changes in place. " +
					"Only some TLDs support a transfer lock. When omitted, the current setting is left alone.",
				Optional: true, Computed: true, PlanModifiers: keepBool,
			},
			"cancel_on_destroy": schema.BoolAttribute{
				MarkdownDescription: "Cancel the domain at the end of its contract term when this resource is destroyed. " +
					"Defaults to `false`: destroy only removes the domain from state.",
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
			},
			"authcode": schema.StringAttribute{
				MarkdownDescription: "The transfer (EPP) code from the registry.",
				Computed:            true, Sensitive: true, PlanModifiers: keepStr,
			},
			"is_dns_only": schema.BoolAttribute{
				MarkdownDescription: "Whether TransIP only hosts DNS for this domain.", Computed: true, PlanModifiers: keepBool,
			},
			"is_whitelabel": schema.BoolAttribute{
				MarkdownDescription: "Whether the domain is in your whitelabel account.", Computed: true, PlanModifiers: keepBool,
			},
			"registration_date": schema.StringAttribute{
				MarkdownDescription: "Registration date, as `YYYY-MM-DD`.", Computed: true, PlanModifiers: keepStr,
			},
			"renewal_date": schema.StringAttribute{
				MarkdownDescription: "Next renewal date, as `YYYY-MM-DD`.", Computed: true, PlanModifiers: keepStr,
			},
			"cancellation_date": schema.StringAttribute{
				MarkdownDescription: "When the domain was cancelled, as `YYYY-MM-DD hh:mm:ss`. Empty while the domain is active.",
				Computed:            true, PlanModifiers: keepStr,
			},
			"cancellation_status": schema.StringAttribute{
				MarkdownDescription: "Cancellation status, for example `cancelled`. Empty while the domain is active.",
				Computed:            true, PlanModifiers: keepStr,
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "Registration status reported by TransIP, for example `registered`.", Computed: true, PlanModifiers: keepStr,
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{Create: true, Update: true, Delete: true}),
		},
	}
}

func (r *DomainResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = providerData(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan checks availability before a registration is planned and says
// what destroy will do to the domain.
func (r *DomainResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.data == nil {
		return
	}
	if req.Plan.Raw.IsNull() {
		var state domainModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if state.CancelOnDestroy.ValueBool() {
			resp.Diagnostics.AddWarning("Domain will be cancelled",
				fmt.Sprintf("Destroying transip_domain for %q cancels the domain at the end of its contract term "+
					"(cancel_on_destroy = true). Until then it stays registered.", state.Name.ValueString()))
		} else {
			resp.Diagnostics.AddWarning("Domain stays registered",
				fmt.Sprintf("Destroying transip_domain for %q only removes it from Terraform state. The domain stays "+
					"in your TransIP account and keeps renewing. Set cancel_on_destroy = true to cancel it.", state.Name.ValueString()))
		}
		return
	}
	if !req.State.Raw.IsNull() {
		// Updates keep the registration. For a replacement, Terraform plans
		// the create again with null state, so the check below still runs
		// (TestDomain_renameToTakenFailsAtPlan).
		return
	}

	var plan domainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || plan.Name.IsUnknown() {
		return
	}
	name := plan.Name.ValueString()
	repo := domain.Repository{Client: r.data.Client}
	var a domain.Availability
	err := retry.Do(ctx, func() error {
		var err error
		a, err = repo.GetAvailability(name)
		return err
	})
	if err != nil {
		// Availability is a convenience check; registration reports the real error.
		resp.Diagnostics.AddWarning("Unable to check domain availability", err.Error())
		return
	}
	switch a.Status {
	case domain.AvailabilityStatusFree:
		resp.Diagnostics.AddWarning("Billable domain registration",
			fmt.Sprintf("Applying this plan registers %q at TransIP, which is billed to your account.", name))
	case domain.AvailabilityStatusInyouraccount:
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Domain already in your account",
			fmt.Sprintf("%q is already in your TransIP account. Import it instead of registering it again:\n\n"+
				"  terraform import <address> %s", name, name))
	default:
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Domain not available",
			fmt.Sprintf("TransIP reports %q as %q, so it cannot be registered here. Transfers are not supported yet.", name, a.Status))
	}
}

func (r *DomainResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan domainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, 30*time.Minute)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	name := plan.Name.ValueString()
	repo := domain.Repository{Client: r.data.Client}
	if err := retry.DoOnce(ctx, func() error { return repo.Register(domain.Register{DomainName: name}) }); err != nil {
		resp.Diagnostics.AddError("Unable to register domain", fmt.Sprintf("Registering %q failed: %s", name, err))
		return
	}

	// The registration is ordered: record the domain now, so a timeout below
	// does not leave a billed domain outside state.
	plan.ID = types.StringValue(name)
	saved := plan
	saved.Tags = nullIfUnknownSet(saved.Tags)
	saved.IsTransferLocked = nullIfUnknownBool(saved.IsTransferLocked)
	setDomainUnknownsNull(&saved)
	resp.Diagnostics.Append(resp.State.Set(ctx, &saved)...)

	err := wait.Until(ctx, domainPollInterval, fmt.Sprintf("domain %q to appear in the account", name), func() (string, bool, error) {
		_, err := repo.GetByDomainName(name)
		if retry.IsNotFound(err) {
			return "not listed yet", false, nil
		}
		return "listed", err == nil, err
	})
	if err != nil {
		resp.Diagnostics.AddError("Domain registration not finished", err.Error())
		return
	}

	resp.Diagnostics.Append(r.applySettings(ctx, name, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	diags, _ := r.refresh(ctx, name, &plan)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *DomainResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state domainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	diags, notFound := r.refresh(ctx, state.ID.ValueString(), &state)
	if notFound {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *DomainResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan domainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Update(ctx, 10*time.Minute)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	name := plan.ID.ValueString()
	resp.Diagnostics.Append(r.applySettings(ctx, name, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	diags, _ := r.refresh(ctx, name, &plan)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *DomainResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state domainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !state.CancelOnDestroy.ValueBool() {
		// Deliberately nothing to call: the domain stays registered.
		return
	}
	timeout, d := state.Timeouts.Delete(ctx, 10*time.Minute)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	name := state.ID.ValueString()
	repo := domain.Repository{Client: r.data.Client}
	// Not retried on server errors: the first request may have been accepted.
	err := retry.DoOnce(ctx, func() error { return repo.Cancel(name, gotransip.CancellationTimeEnd) })
	if err != nil && !retry.IsNotFound(err) {
		resp.Diagnostics.AddError("Unable to cancel domain", fmt.Sprintf("Cancelling %q failed: %s", name, err))
	}
}

func (r *DomainResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// applySettings PUTs tags and the transfer lock when the plan sets them and
// they differ from the API. PUT /domains/{name} takes the whole domain
// object, so it starts from a fresh GET.
func (r *DomainResource) applySettings(ctx context.Context, name string, m *domainModel) diag.Diagnostics {
	var diags diag.Diagnostics
	setTags := !m.Tags.IsNull() && !m.Tags.IsUnknown()
	setLock := !m.IsTransferLocked.IsNull() && !m.IsTransferLocked.IsUnknown()
	if !setTags && !setLock {
		return diags
	}
	var tags []string
	if setTags {
		diags.Append(m.Tags.ElementsAs(ctx, &tags, false)...)
		if diags.HasError() {
			return diags
		}
	}

	repo := domain.Repository{Client: r.data.Client}
	err := retry.Do(ctx, func() error {
		cur, err := repo.GetByDomainName(name)
		if err != nil {
			return err
		}
		want := cur
		if setTags {
			want.Tags = tags
		}
		if setLock {
			want.IsTransferLocked = m.IsTransferLocked.ValueBool()
		}
		if sameStrings(want.Tags, cur.Tags) && want.IsTransferLocked == cur.IsTransferLocked {
			return nil
		}
		if want.Tags == nil {
			want.Tags = []string{}
		}
		return repo.Update(want)
	})
	if err != nil {
		diags.AddError("Unable to update domain", fmt.Sprintf("Updating %q failed: %s", name, err))
	}
	return diags
}

// refresh reads the domain into m. notFound is true on a 404.
func (r *DomainResource) refresh(ctx context.Context, name string, m *domainModel) (diags diag.Diagnostics, notFound bool) {
	repo := domain.Repository{Client: r.data.Client}
	var dm domain.Domain
	err := retry.Do(ctx, func() error {
		var err error
		dm, err = repo.GetByDomainName(name)
		return err
	})
	if retry.IsNotFound(err) {
		return diags, true
	}
	if err != nil {
		diags.AddError("Unable to read domain", fmt.Sprintf("Reading %q failed: %s", name, err))
		return diags, false
	}
	setDomain(ctx, m, dm, &diags)
	return diags, false
}

func setDomain(ctx context.Context, m *domainModel, dm domain.Domain, diags *diag.Diagnostics) {
	tags := dm.Tags
	if tags == nil {
		tags = []string{}
	}
	var d diag.Diagnostics
	m.Tags, d = types.SetValueFrom(ctx, types.StringType, tags)
	diags.Append(d...)

	m.ID = types.StringValue(dm.Name)
	m.Name = types.StringValue(dm.Name)
	m.IsTransferLocked = types.BoolValue(dm.IsTransferLocked)
	m.AuthCode = types.StringValue(dm.AuthCode)
	m.IsDNSOnly = types.BoolValue(dm.IsDNSOnly)
	m.IsWhitelabel = types.BoolValue(dm.IsWhitelabel)
	m.RegistrationDate = types.StringValue(formatDate(dm.RegistrationDate.Time, "2006-01-02"))
	m.RenewalDate = types.StringValue(formatDate(dm.RenewalDate.Time, "2006-01-02"))
	m.CancellationDate = types.StringValue(formatDate(dm.CancellationDate.Time, "2006-01-02 15:04:05"))
	m.CancellationStatus = types.StringValue(dm.CancellationStatus)
	m.Status = types.StringValue(dm.Status)
	if m.CancelOnDestroy.IsNull() || m.CancelOnDestroy.IsUnknown() {
		m.CancelOnDestroy = types.BoolValue(false)
	}
}

// setDomainUnknownsNull clears computed values that are still unknown, so
// state can be saved before the first read.
func setDomainUnknownsNull(m *domainModel) {
	for _, s := range []*types.String{&m.AuthCode, &m.RegistrationDate, &m.RenewalDate, &m.CancellationDate, &m.CancellationStatus, &m.Status} {
		if s.IsUnknown() {
			*s = types.StringNull()
		}
	}
	for _, b := range []*types.Bool{&m.IsDNSOnly, &m.IsWhitelabel} {
		if b.IsUnknown() {
			*b = types.BoolNull()
		}
	}
}

func nullIfUnknownSet(s types.Set) types.Set {
	if s.IsUnknown() {
		return types.SetNull(types.StringType)
	}
	return s
}

func nullIfUnknownBool(b types.Bool) types.Bool {
	if b.IsUnknown() {
		return types.BoolNull()
	}
	return b
}

func formatDate(t time.Time, layout string) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(layout)
}
