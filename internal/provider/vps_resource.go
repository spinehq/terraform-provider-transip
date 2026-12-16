// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/transip/gotransip/v6"
	"github.com/transip/gotransip/v6/product"
	"github.com/transip/gotransip/v6/vps"

	"github.com/spinehq/terraform-provider-transip/internal/retry"
	"github.com/spinehq/terraform-provider-transip/internal/wait"
)

var (
	_ resource.ResourceWithConfigure   = &VpsResource{}
	_ resource.ResourceWithImportState = &VpsResource{}
	_ resource.ResourceWithModifyPlan  = &VpsResource{}
)

const (
	defaultVpsCreateTimeout = 30 * time.Minute
	defaultVpsUpdateTimeout = 30 * time.Minute
	defaultVpsDeleteTimeout = 10 * time.Minute
)

// vpsPollInterval is how often async VPS operations are polled. Tests lower it.
var vpsPollInterval = wait.DefaultInterval

// vpsReplaceAttributes are the attributes that the TransIP API cannot change
// on an existing VPS. A change to any of them needs a new VPS, which is a new
// billable order and loses all data, so it is only planned when
// allow_replace = true. Otherwise the plan fails.
var vpsReplaceAttributes = []string{
	"operating_system", "availability_zone", "install_flavour", "install_text", "hostname", "username", "ssh_keys",
	"source_snapshot",
}

// privateInstalledKey marks, in private state, a VPS that this provider
// ordered and installed, as opposed to one that was imported.
const privateInstalledKey = "installed"

// vpsInstallOnlyAttributes are never read back from the API. After an
// import they are null in state, and setting them in configuration then is
// adopted silently instead of counting as a change, unless the VPS carries
// privateInstalledKey.
var vpsInstallOnlyAttributes = []string{"install_flavour", "install_text", "hostname", "username", "ssh_keys", "source_snapshot"}

// NewVpsResource returns the transip_vps resource.
func NewVpsResource() resource.Resource {
	return &VpsResource{}
}

// VpsResource manages a TransIP VPS.
type VpsResource struct {
	data *ProviderData
}

type vpsModel struct {
	ID               types.String `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	UUID             types.String `tfsdk:"uuid"`
	Description      types.String `tfsdk:"description"`
	ProductName      types.String `tfsdk:"product_name"`
	OperatingSystem  types.String `tfsdk:"operating_system"`
	AvailabilityZone types.String `tfsdk:"availability_zone"`
	Tags             types.Set    `tfsdk:"tags"`
	IsCustomerLocked types.Bool   `tfsdk:"is_customer_locked"`
	AllowReplace     types.Bool   `tfsdk:"allow_replace"`
	CancellationTime types.String `tfsdk:"cancellation_time"`

	InstallFlavour types.String `tfsdk:"install_flavour"`
	InstallText    types.String `tfsdk:"install_text"`
	Hostname       types.String `tfsdk:"hostname"`
	Username       types.String `tfsdk:"username"`
	SSHKeys        types.List   `tfsdk:"ssh_keys"`
	SourceSnapshot types.Object `tfsdk:"source_snapshot"`

	DiskSize      types.Int64  `tfsdk:"disk_size"`
	MemorySize    types.Int64  `tfsdk:"memory_size"`
	CPUs          types.Int64  `tfsdk:"cpus"`
	Status        types.String `tfsdk:"status"`
	IPAddress     types.String `tfsdk:"ip_address"`
	MacAddress    types.String `tfsdk:"mac_address"`
	IsLocked      types.Bool   `tfsdk:"is_locked"`
	IsBlocked     types.Bool   `tfsdk:"is_blocked"`
	IPv4Addresses types.List   `tfsdk:"ipv4_addresses"`
	IPv6Addresses types.List   `tfsdk:"ipv6_addresses"`

	Timeouts timeouts.Value `tfsdk:"timeouts"`
}

func (r *VpsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vps"
}

func (r *VpsResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keepString := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	keepInt := []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}
	keepBool := []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}
	keepList := []planmodifier.List{listplanmodifier.UseStateForUnknown()}
	installOnly := " Only used when the VPS is installed: changing it needs a new VPS, so it requires `allow_replace = true`."
	installArg := installOnly + " Removing it from the configuration only updates state."

	resp.Schema = schema.Schema{
		MarkdownDescription: "Orders and manages a TransIP VPS.\n\n" +
			"`description`, `tags` and `is_customer_locked` change in place. A larger `product_name` upgrades the " +
			"VPS in place; upgrades are billable and one-way, and a downgrade or any product that TransIP does not " +
			"offer as an upgrade fails at plan time. Changing the operating system, availability zone or install " +
			"settings needs a new VPS (new order, all data lost) and fails at plan time unless `allow_replace = true`.\n\n" +
			"After an import, TransIP does not report the install-only arguments (`install_flavour`, `install_text`, " +
			"`hostname`, `username`, `ssh_keys`, `source_snapshot`). Setting them on an imported VPS is recorded in " +
			"state only: it neither reconfigures the VPS nor replaces it. On a VPS this provider created, setting one " +
			"that was unset needs a new VPS like any other install change.\n\n" +
			"Creating this resource orders a VPS and destroying it cancels the VPS. Both are billable actions.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The VPS name assigned by TransIP, for example `example-vps`.",
				Computed:            true, PlanModifiers: keepString,
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The VPS name assigned by TransIP. Same as `id`.",
				Computed:            true, PlanModifiers: keepString,
			},
			"uuid": schema.StringAttribute{
				MarkdownDescription: "The unique identifier of the VPS.",
				Computed:            true, PlanModifiers: keepString,
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Free-form name shown in the control panel, at most 32 characters. Changes in place.",
				Optional:            true, Computed: true,
				Default:    stringdefault.StaticString(""),
				Validators: []validator.String{stringvalidator.LengthAtMost(32)},
			},
			"product_name": schema.StringAttribute{
				MarkdownDescription: "The VPS product, for example `vps-bladevps-x4`. See the `transip_products` data source. " +
					"Changing it to a product TransIP lists as an upgrade for this VPS upgrades it in place (billable, " +
					"one-way). Any other change fails at plan time.",
				Required: true,
			},
			"operating_system": schema.StringAttribute{
				MarkdownDescription: "The operating system to install, for example `ubuntu-24.04`. TransIP reports existing VPSes by a display " +
					"label such as `Ubuntu 24.04 LTS`; the provider maps it back to the install name, so state keeps the value you " +
					"configured." + installOnly,
				Required: true,
			},
			"availability_zone": schema.StringAttribute{
				MarkdownDescription: "The availability zone, for example `ams0` or `rtm0`. Defaults to `ams0`." + installOnly,
				Optional:            true, Computed: true,
				Default: stringdefault.StaticString("ams0"),
			},
			"tags": schema.SetAttribute{
				MarkdownDescription: "Custom tags. Changes in place.",
				Optional:            true, Computed: true,
				ElementType:   types.StringType,
				PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
			},
			"is_customer_locked": schema.BoolAttribute{
				MarkdownDescription: "Lock the VPS against changes from the control panel and API. Changes in place. " +
					"When an apply both upgrades and unlocks the VPS, it unlocks first. Defaults to `false`.",
				Optional: true, Computed: true,
				Default: booldefault.StaticBool(false),
			},
			"allow_replace": schema.BoolAttribute{
				MarkdownDescription: "Allow Terraform to replace this VPS (order a new one and cancel this one, losing " +
					"all data) when an attribute that cannot change in place changes. Defaults to `false`, which makes " +
					"such a change fail at plan time instead.",
				Optional: true, Computed: true,
				Default: booldefault.StaticBool(false),
			},
			"cancellation_time": schema.StringAttribute{
				MarkdownDescription: "When destroying cancels the VPS: `immediately` (default) or `end` of the contract.",
				Optional:            true, Computed: true,
				Default:    stringdefault.StaticString(string(gotransip.CancellationTimeImmediately)),
				Validators: []validator.String{stringvalidator.OneOf("immediately", "end")},
			},
			"install_flavour": schema.StringAttribute{
				MarkdownDescription: "How the operating system is installed: `installer`, `preinstallable` or `cloudinit`. " +
					"Defaults to the operating system's default. For a new VPS the plan fails when the operating system does " +
					"not offer the flavour, or when an install argument is set that the flavour does not use: `username` " +
					"and `ssh_keys` need `cloudinit`, `hostname` needs `preinstallable` or `cloudinit`, and `install_text` " +
					"needs `installer` or `cloudinit`. Operating systems that TransIP reports with an empty list of install " +
					"fields, such as plain Windows Server, take none of them. When this is not set and the operating system offers several " +
					"flavours, TransIP picks one and only that last check applies." + installArg,
				Optional:   true,
				Validators: []validator.String{stringvalidator.OneOf("installer", "preinstallable", "cloudinit")},
			},
			"install_text": schema.StringAttribute{
				MarkdownDescription: "Unattended install instructions (preseed, kickstart or cloud-init), as plain text. " +
					"The provider base64-encodes it." + installArg,
				Optional: true, Sensitive: true,
			},
			"hostname": schema.StringAttribute{
				MarkdownDescription: "Hostname for `preinstallable` and `cloudinit` installs." + installArg,
				Optional:            true,
			},
			"username": schema.StringAttribute{
				MarkdownDescription: "User created by `cloudinit` installs, at most 32 characters." + installArg,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtMost(32)},
			},
			"ssh_keys": schema.ListAttribute{
				MarkdownDescription: "Public SSH keys for the `cloudinit` user." + installArg,
				Optional:            true, ElementType: types.StringType,
			},
			"source_snapshot": schema.SingleNestedAttribute{
				MarkdownDescription: "Build the VPS from a snapshot of another VPS, for example a sysprepped Windows golden " +
					"image (see `transip_vps_snapshot`). The VPS is ordered with `operating_system`, which must match the " +
					"snapshot's operating system, then the snapshot is restored onto it before the VPS counts as created, " +
					"so a `transip_vps_firewall` on it is applied after the restore. The snapshot must be `active`. " +
					"TransIP restores a snapshot only onto a VPS with at least the disk size of the snapshot's VPS, so " +
					"order the same product or a larger one: the provider does not check this yet, and a failed restore " +
					"happens after the order. " +
					"`install_flavour`, `install_text`, `hostname`, `username` and `ssh_keys` cannot be combined with it, " +
					"because the snapshot replaces the install." + installArg,
				Optional: true,
				Attributes: map[string]schema.Attribute{
					"vps_name": schema.StringAttribute{
						MarkdownDescription: "The VPS the snapshot belongs to.", Required: true,
						Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
					},
					"snapshot_name": schema.StringAttribute{
						MarkdownDescription: "The snapshot name, for example `transip_vps_snapshot.golden.name`.", Required: true,
						Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
					},
				},
			},
			"disk_size":   schema.Int64Attribute{MarkdownDescription: "Disk size in kB.", Computed: true, PlanModifiers: keepInt},
			"memory_size": schema.Int64Attribute{MarkdownDescription: "Memory size in kB.", Computed: true, PlanModifiers: keepInt},
			"cpus":        schema.Int64Attribute{MarkdownDescription: "Number of CPUs.", Computed: true, PlanModifiers: keepInt},
			"status": schema.StringAttribute{
				MarkdownDescription: "Status: `created`, `installing`, `running`, `stopped` or `paused`.",
				Computed:            true,
			},
			"ip_address":  schema.StringAttribute{MarkdownDescription: "Main IP address.", Computed: true, PlanModifiers: keepString},
			"mac_address": schema.StringAttribute{MarkdownDescription: "MAC address.", Computed: true, PlanModifiers: keepString},
			"is_locked": schema.BoolAttribute{
				MarkdownDescription: "Whether TransIP is running an action on the VPS.", Computed: true,
			},
			"is_blocked": schema.BoolAttribute{
				MarkdownDescription: "Whether the VPS is administratively blocked.", Computed: true, PlanModifiers: keepBool,
			},
			"ipv4_addresses": schema.ListAttribute{
				MarkdownDescription: "All IPv4 addresses.", Computed: true, ElementType: types.StringType, PlanModifiers: keepList,
			},
			"ipv6_addresses": schema.ListAttribute{
				MarkdownDescription: "All IPv6 addresses.", Computed: true, ElementType: types.StringType, PlanModifiers: keepList,
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{Create: true, Update: true, Delete: true}),
		},
	}
}

func (r *VpsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = providerData(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan enforces the billing and data-safety rules at plan time:
// products must exist, product changes must be listed upgrades, and changes
// that need a new VPS require allow_replace.
func (r *VpsResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || r.data == nil {
		return // destroy, or provider not configured yet
	}

	var plan vpsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if req.State.Raw.IsNull() {
		r.checkProductExists(ctx, plan.ProductName, &resp.Diagnostics)
		r.checkSourceSnapshot(ctx, &plan, &resp.Diagnostics)
		r.checkInstall(ctx, &plan, &resp.Diagnostics)
		return
	}

	var state vpsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// A VPS this provider installed has its install-only arguments in state,
	// so setting one that was unset is a real change. Only an imported VPS
	// (or one created by v0.1.x, which kept no mark) adopts them.
	installedHere := false
	if req.Private != nil {
		mark, d := req.Private.GetKey(ctx, privateInstalledKey)
		resp.Diagnostics.Append(d...)
		installedHere = string(mark) == `true`
	}

	var changed []string
	for _, attrName := range vpsReplaceAttributes {
		var p, s attr.Value
		resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root(attrName), &p)...)
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root(attrName), &s)...)
		if p == nil || s == nil || p.IsUnknown() {
			continue
		}
		if slices.Contains(vpsInstallOnlyAttributes, attrName) {
			if s.IsNull() && !installedHere {
				continue // adopted after an import
			}
			if p.IsNull() {
				// Removing an install argument from the configuration
				// changes nothing on the server, so it updates state in
				// place. This also keeps a VPS moved from aequitas, whose
				// state carries install_flavour, from needing a new VPS.
				continue
			}
		}
		if !p.Equal(s) {
			changed = append(changed, attrName)
		}
	}

	if len(changed) > 0 {
		if !plan.AllowReplace.ValueBool() {
			resp.Diagnostics.AddError("VPS replacement not allowed",
				fmt.Sprintf("Changing %s of VPS %q cannot be done in place: it needs a new VPS, which is a new "+
					"billable order and loses all data on the current one. Revert the change, or set "+
					"allow_replace = true to let Terraform order a new VPS and cancel this one.",
					strings.Join(changed, ", "), state.ID.ValueString()))
			return
		}
		for _, a := range changed {
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root(a))
		}
		r.checkProductExists(ctx, plan.ProductName, &resp.Diagnostics)
		return
	}

	if plan.ProductName.IsUnknown() || plan.ProductName.Equal(state.ProductName) {
		return
	}

	from, to := state.ProductName.ValueString(), plan.ProductName.ValueString()
	repo := vps.Repository{Client: r.data.Client}
	var upgrades []product.Product
	err := retry.Do(ctx, func() error {
		var err error
		upgrades, err = repo.GetUpgrades(state.ID.ValueString())
		return err
	})
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("product_name"), "Unable to check VPS upgrades",
			fmt.Sprintf("Listing upgrades for VPS %q failed: %s", state.ID.ValueString(), err))
		return
	}

	var names []string
	for _, u := range upgrades {
		if u.Name == to {
			// The new product changes the hardware, so these are only known after apply.
			for _, a := range []string{"cpus", "memory_size", "disk_size"} {
				resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(a), types.Int64Unknown())...)
			}
			resp.Diagnostics.AddAttributeWarning(path.Root("product_name"), "Billable, one-way VPS upgrade",
				fmt.Sprintf("VPS %q will be upgraded in place from %s to %s. TransIP bills the upgrade and cannot "+
					"downgrade it afterwards.", state.ID.ValueString(), from, to))
			return
		}
		names = append(names, u.Name)
	}
	slices.Sort(names)
	available := "none"
	if len(names) > 0 {
		available = strings.Join(names, ", ")
	}
	resp.Diagnostics.AddAttributeError(path.Root("product_name"), "VPS product change not possible",
		fmt.Sprintf("VPS %q cannot change from %s to %s: TransIP only allows upgrades in place, and %s is not one "+
			"of them. Downgrades are not possible. Upgrades available for this VPS: %s.",
			state.ID.ValueString(), from, to, to, available))
}

func (r *VpsResource) checkProductExists(ctx context.Context, name types.String, diags *diag.Diagnostics) {
	if name.IsUnknown() || name.IsNull() {
		return
	}
	var all product.Products
	err := retry.Do(ctx, func() error {
		var err error
		all, err = (&product.Repository{Client: r.data.Client}).GetAll()
		return err
	})
	if err != nil {
		diags.AddAttributeError(path.Root("product_name"), "Unable to list TransIP products", err.Error())
		return
	}
	var names []string
	for _, p := range all.Vps {
		if p.Name == name.ValueString() {
			return
		}
		names = append(names, p.Name)
	}
	slices.Sort(names)
	diags.AddAttributeError(path.Root("product_name"), "Unknown VPS product",
		fmt.Sprintf("%q is not a TransIP VPS product. Available: %s.", name.ValueString(), strings.Join(names, ", ")))
}

func (r *VpsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan vpsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, defaultVpsCreateTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	repo := vps.Repository{Client: r.data.Client}

	// The order call returns no VPS name, so tag the order with a unique
	// temporary description (TransIP allows 32 characters) and find the VPS
	// by it afterwards. The real description is set once the VPS exists.
	marker, err := orderMarker()
	if err != nil {
		resp.Diagnostics.AddError("Unable to order VPS", err.Error())
		return
	}

	order := vps.Order{
		ProductName:      plan.ProductName.ValueString(),
		OperatingSystem:  plan.OperatingSystem.ValueString(),
		AvailabilityZone: plan.AvailabilityZone.ValueString(),
		Description:      marker,
		InstallFlavour:   vps.InstallFlavour(plan.InstallFlavour.ValueString()),
		Hostname:         plan.Hostname.ValueString(),
		Username:         plan.Username.ValueString(),
	}
	if !plan.InstallText.IsNull() && plan.InstallText.ValueString() != "" {
		order.Base64InstallText = base64.StdEncoding.EncodeToString([]byte(plan.InstallText.ValueString()))
	}
	if !plan.SSHKeys.IsNull() && !plan.SSHKeys.IsUnknown() {
		resp.Diagnostics.Append(plan.SSHKeys.ElementsAs(ctx, &order.SSHKeys, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	if err := retry.DoOnce(ctx, func() error { return repo.Order(order) }); err != nil {
		resp.Diagnostics.AddError("Unable to order VPS", fmt.Sprintf("%s\n\nIf TransIP placed the order anyway, "+
			"the new VPS has the description %q. Find its name in the control panel and import it with "+
			"`terraform import <address> <vps name>`.", err, marker))
		return
	}

	var name string
	err = wait.Until(ctx, vpsPollInterval, "the ordered VPS to appear", func() (string, bool, error) {
		all, err := repo.GetAll()
		if err != nil {
			return "", false, err
		}
		for _, v := range all {
			if v.Description == marker {
				name = v.Name
				return string(v.Status), true, nil
			}
		}
		return "not yet listed", false, nil
	})
	if err != nil {
		resp.Diagnostics.AddError("VPS order did not complete",
			fmt.Sprintf("%s. The order was placed. When the VPS appears it has the description %q: find its name "+
				"in the control panel and import it with `terraform import <address> <vps name>`.", err, marker))
		return
	}

	// Save the ID right away so a failure from here on leaves a tainted
	// resource in state instead of an orphaned, billed VPS.
	plan.ID = types.StringValue(name)
	plan.Name = types.StringValue(name)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), name)...)
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, privateInstalledKey, []byte(`true`))...)

	if err := waitVpsRunning(ctx, repo, name, ""); err != nil {
		resp.Diagnostics.AddError("VPS did not become ready", err.Error())
		return
	}

	if resp.Diagnostics.HasError() {
		return // the ID or the private mark could not be saved
	}
	if src, ok := sourceSnapshot(ctx, plan.SourceSnapshot, &resp.Diagnostics); ok {
		if err := restoreSnapshot(ctx, repo, src, name); err != nil {
			resp.Diagnostics.AddError("Unable to restore the source snapshot", fmt.Sprintf("VPS %q was ordered, but "+
				"restoring snapshot %q of VPS %q onto it failed: %s. The VPS is in state and marked tainted, so the "+
				"next apply would replace it with a new order. To keep it instead, restore the snapshot from the "+
				"control panel and run terraform untaint.", name, src.SnapshotName, src.VpsName, err))
			return
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.applyInPlace(ctx, name, &plan); err != nil {
		resp.Diagnostics.AddError("Unable to configure the new VPS", err.Error())
		return
	}

	d, _ = r.refresh(ctx, name, &plan)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *VpsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state vpsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := state.ID.ValueString()
	d, notFound := r.refresh(ctx, name, &state)
	if notFound {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *VpsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state vpsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Update(ctx, defaultVpsUpdateTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	name := state.ID.ValueString()
	repo := vps.Repository{Client: r.data.Client}

	if !plan.ProductName.Equal(state.ProductName) {
		// A customer lock blocks the upgrade, so drop it first when the
		// plan unlocks anyway.
		if state.IsCustomerLocked.ValueBool() && !plan.IsCustomerLocked.ValueBool() {
			unlock := plan
			unlock.Description = state.Description
			unlock.Tags = state.Tags
			if err := r.applyInPlace(ctx, name, &unlock); err != nil {
				resp.Diagnostics.AddError("Unable to unlock VPS before upgrading", err.Error())
				return
			}
		}

		target := plan.ProductName.ValueString()
		if err := retry.DoOnce(ctx, func() error { return repo.Upgrade(name, target) }); err != nil {
			resp.Diagnostics.AddError("Unable to upgrade VPS", fmt.Sprintf("Upgrading VPS %q to %s failed: %s", name, target, err))
			return
		}
		if err := waitVpsRunning(ctx, repo, name, target); err != nil {
			resp.Diagnostics.AddError("VPS upgrade did not finish", err.Error())
			return
		}
	}

	if err := r.applyInPlace(ctx, name, &plan); err != nil {
		resp.Diagnostics.AddError("Unable to update VPS", err.Error())
		return
	}

	d, _ = r.refresh(ctx, name, &plan)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *VpsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state vpsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Delete(ctx, defaultVpsDeleteTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	name := state.ID.ValueString()
	repo := vps.Repository{Client: r.data.Client}
	when := gotransip.CancellationTime(state.CancellationTime.ValueString())
	if when == "" {
		when = gotransip.CancellationTimeImmediately
	}
	// DoOnce: after a server error the cancellation may already be accepted.
	err := retry.DoOnce(ctx, func() error { return repo.Cancel(name, when) })
	if err != nil && !retry.IsNotFound(err) {
		resp.Diagnostics.AddError("Unable to cancel VPS", fmt.Sprintf("Cancelling VPS %q failed: %s", name, err))
	}
}

func (r *VpsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("allow_replace"), false)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("cancellation_time"), string(gotransip.CancellationTimeImmediately))...)
}

// applyInPlace sets the attributes TransIP can change in place.
func (r *VpsResource) applyInPlace(ctx context.Context, name string, m *vpsModel) error {
	repo := vps.Repository{Client: r.data.Client}

	var tags []string
	if !m.Tags.IsNull() && !m.Tags.IsUnknown() {
		if d := m.Tags.ElementsAs(ctx, &tags, false); d.HasError() {
			return fmt.Errorf("reading tags: %v", d)
		}
	}

	return retry.Do(ctx, func() error {
		// PUT /vps/{name} takes the whole object, so start from the current one.
		v, err := repo.GetByName(name)
		if err != nil {
			return err
		}
		want := v
		want.Description = m.Description.ValueString()
		want.IsCustomerLocked = m.IsCustomerLocked.ValueBool()
		if !m.Tags.IsUnknown() && !m.Tags.IsNull() {
			want.Tags = tags
		}
		if want.Description == v.Description && want.IsCustomerLocked == v.IsCustomerLocked && sameStrings(want.Tags, v.Tags) {
			return nil
		}
		return repo.Update(want)
	})
}

// refresh reads the VPS into m. notFound reports that the VPS is gone.
func (r *VpsResource) refresh(ctx context.Context, name string, m *vpsModel) (diags diag.Diagnostics, notFound bool) {
	repo := vps.Repository{Client: r.data.Client}

	var v vps.Vps
	err := retry.Do(ctx, func() error {
		var err error
		v, err = repo.GetByName(name)
		return err
	})
	if err != nil {
		diags.AddError("Unable to read VPS", fmt.Sprintf("Reading VPS %q failed: %s", name, err))
		return diags, retry.IsNotFound(err)
	}

	var v4, v6 []string
	err = retry.Do(ctx, func() error {
		ips, err := repo.GetIPAddresses(name)
		v4, v6 = splitIPs(ips)
		return err
	})
	if err != nil {
		diags.AddError("Unable to read VPS IP addresses", fmt.Sprintf("Reading IP addresses of VPS %q failed: %s", name, err))
		return diags, false
	}

	tags := v.Tags
	if tags == nil {
		tags = []string{}
	}

	m.ID = types.StringValue(v.Name)
	m.Name = types.StringValue(v.Name)
	m.UUID = types.StringValue(v.UUID)
	m.Description = types.StringValue(v.Description)
	m.ProductName = types.StringValue(v.ProductName)
	m.OperatingSystem = types.StringValue(newOSNamer(r.data.Client).resolve(ctx, v.OperatingSystem, m.OperatingSystem))
	m.AvailabilityZone = types.StringValue(v.AvailabilityZone)
	m.IsCustomerLocked = types.BoolValue(v.IsCustomerLocked)
	m.DiskSize = types.Int64Value(v.DiskSize)
	m.MemorySize = types.Int64Value(v.MemorySize)
	m.CPUs = types.Int64Value(int64(v.CPUs))
	m.Status = types.StringValue(string(v.Status))
	m.IPAddress = types.StringValue(v.IPAddress)
	m.MacAddress = types.StringValue(v.MacAddress)
	m.IsLocked = types.BoolValue(v.IsLocked)
	m.IsBlocked = types.BoolValue(v.IsBlocked)

	var d diag.Diagnostics
	m.Tags, d = types.SetValueFrom(ctx, types.StringType, tags)
	diags.Append(d...)
	m.IPv4Addresses, d = types.ListValueFrom(ctx, types.StringType, v4)
	diags.Append(d...)
	m.IPv6Addresses, d = types.ListValueFrom(ctx, types.StringType, v6)
	diags.Append(d...)

	if m.AllowReplace.IsNull() || m.AllowReplace.IsUnknown() {
		m.AllowReplace = types.BoolValue(false)
	}
	if m.CancellationTime.IsNull() || m.CancellationTime.IsUnknown() {
		m.CancellationTime = types.StringValue(string(gotransip.CancellationTimeImmediately))
	}
	return diags, false
}

// waitVpsRunning polls until the VPS is running, unlocked and, when
// product is set, reports that product.
func waitVpsRunning(ctx context.Context, repo vps.Repository, name, product string) error {
	what := fmt.Sprintf("VPS %q to be running", name)
	if product != "" {
		what = fmt.Sprintf("VPS %q to be running as %s", name, product)
	}
	return wait.Until(ctx, vpsPollInterval, what, func() (string, bool, error) {
		v, err := repo.GetByName(name)
		if err != nil {
			return "", false, err
		}
		state := string(v.Status)
		if v.IsLocked {
			state += " (action running)"
		}
		done := v.Status == vps.VpsStatusRunning && !v.IsLocked && (product == "" || v.ProductName == product)
		return state, done, nil
	})
}

func orderMarker() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("could not generate order marker: %w", err)
	}
	return "tf-" + hex.EncodeToString(b), nil // 27 characters
}

func sameStrings(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}
