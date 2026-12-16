// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/transip/gotransip/v6/vps"

	"github.com/spinehq/terraform-provider-transip/internal/retry"
	"github.com/spinehq/terraform-provider-transip/internal/wait"
)

var (
	_ resource.ResourceWithConfigure   = &VpsSnapshotResource{}
	_ resource.ResourceWithImportState = &VpsSnapshotResource{}
)

// snapshotPollInterval is how often snapshot creation and removal are
// polled. Tests shorten it.
var snapshotPollInterval = 15 * time.Second

// NewVpsSnapshotResource returns the transip_vps_snapshot resource.
func NewVpsSnapshotResource() resource.Resource {
	return &VpsSnapshotResource{}
}

// VpsSnapshotResource manages a snapshot of one VPS.
type VpsSnapshotResource struct {
	data *ProviderData
}

type vpsSnapshotModel struct {
	ID              types.String   `tfsdk:"id"`
	VpsName         types.String   `tfsdk:"vps_name"`
	Description     types.String   `tfsdk:"description"`
	StartVps        types.Bool     `tfsdk:"start_vps"`
	Name            types.String   `tfsdk:"name"`
	Status          types.String   `tfsdk:"status"`
	DateTimeCreate  types.String   `tfsdk:"date_time_create"`
	DiskSize        types.Int64    `tfsdk:"disk_size"`
	OperatingSystem types.String   `tfsdk:"operating_system"`
	Timeouts        timeouts.Value `tfsdk:"timeouts"`
}

func (r *VpsSnapshotResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vps_snapshot"
}

func (r *VpsSnapshotResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a snapshot of a VPS. A snapshot belongs to its VPS: it can be restored onto " +
			"other VPSes, but it is removed when the source VPS is cancelled, so keep that VPS for as long as you need " +
			"the snapshot.\n\n" +
			"**Expect the VPS to be stopped while the snapshot is made:** the API's `shouldStartVps` option, set " +
			"with `start_vps`, decides whether TransIP starts it again afterwards. Set `start_vps = false` to leave it " +
			"stopped, for example for a sysprepped Windows golden image. How many snapshots a VPS can keep depends " +
			"on its product.\n\n" +
			"If the snapshot is not active before the create timeout, the apply ends with a warning and the snapshot " +
			"stays in state with its current `status`, instead of being replaced on the next apply.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "`<vps_name>/<name>`.", Computed: true, PlanModifiers: keep,
			},
			"vps_name": schema.StringAttribute{
				MarkdownDescription: "The VPS to take the snapshot of. Changing it replaces the snapshot.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					// Snapshots live under /vps/{name}/snapshots and cannot move between VPSes.
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "A description for the snapshot, for example `windows-2025-golden`. Changing it " +
					"replaces the snapshot.",
				Required: true,
				PlanModifiers: []planmodifier.String{
					// The API has no call to change a snapshot's description.
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"start_vps": schema.BoolAttribute{
				MarkdownDescription: "Whether TransIP starts the VPS again after the snapshot is made. Defaults to " +
					"`true`. Only used when the snapshot is created; changing it later has no effect.",
				Optional: true, Computed: true, Default: booldefault.StaticBool(true),
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The snapshot name TransIP assigned.", Computed: true, PlanModifiers: keep,
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "The snapshot status, for example `active`.", Computed: true, PlanModifiers: keep,
			},
			"date_time_create": schema.StringAttribute{
				MarkdownDescription: "When the snapshot was made, as `YYYY-MM-DD hh:mm:ss`.", Computed: true, PlanModifiers: keep,
			},
			"disk_size": schema.Int64Attribute{
				MarkdownDescription: "The snapshot size in kB.", Computed: true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"operating_system": schema.StringAttribute{
				MarkdownDescription: "The operating system in the snapshot.", Computed: true, PlanModifiers: keep,
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{Create: true, Delete: true}),
		},
	}
}

func (r *VpsSnapshotResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = providerData(req.ProviderData, &resp.Diagnostics)
}

func (r *VpsSnapshotResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan vpsSnapshotModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, 60*time.Minute)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	vpsName, desc := plan.VpsName.ValueString(), plan.Description.ValueString()
	repo := vps.Repository{Client: r.data.Client}

	// The create call returns no name: note the existing snapshots, so the
	// new one is the one that was not there before.
	before, err := listSnapshots(ctx, repo, vpsName)
	if err != nil {
		resp.Diagnostics.AddError("Unable to list snapshots", fmt.Sprintf("Listing snapshots of VPS %q failed: %s", vpsName, err))
		return
	}
	known := map[string]bool{}
	for _, s := range before {
		known[s.Name] = true
	}

	// Not retried on server errors: a second request could make a second snapshot.
	if err := retry.DoOnce(ctx, func() error { return repo.CreateSnapshot(vpsName, desc, plan.StartVps.ValueBool()) }); err != nil {
		resp.Diagnostics.AddError("Unable to create snapshot", fmt.Sprintf("Creating a snapshot of VPS %q failed: %s", vpsName, err))
		return
	}

	var snap vps.Snapshot
	err = wait.Until(ctx, snapshotPollInterval, fmt.Sprintf("the new snapshot of VPS %q to be listed", vpsName), func() (string, bool, error) {
		all, err := repo.GetSnapshots(vpsName)
		if err != nil {
			return "", false, err
		}
		for _, s := range all {
			if !known[s.Name] && s.Description == desc {
				snap = s
				return string(s.Status), true, nil
			}
		}
		return "not listed yet", false, nil
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to find the new snapshot", fmt.Sprintf("TransIP accepted the snapshot of VPS %q, "+
			"but it did not appear: %s. Check the control panel, then import it with "+
			"`terraform import <address> %s/<snapshot name>`.", vpsName, err, vpsName))
		return
	}

	// The snapshot exists from here on: record it before waiting, so a
	// timeout below doesn't leave it outside state.
	setSnapshot(ctx, newOSNamer(r.data.Client), &plan, vpsName, snap)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err = wait.Until(ctx, snapshotPollInterval, fmt.Sprintf("snapshot %q of VPS %q to become active", snap.Name, vpsName), func() (string, bool, error) {
		var s vps.Snapshot
		err := retry.Do(ctx, func() error {
			var err error
			s, err = repo.GetSnapshotByName(vpsName, snap.Name)
			return err
		})
		if err != nil {
			return "", false, err
		}
		snap = s
		return string(s.Status), s.Status == vps.SnapshotStatusActive, nil
	})
	switch {
	case err == nil:
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
		// A warning, not an error: an error would taint the resource, and
		// the next apply would replace a snapshot that is still being made,
		// stopping the VPS again. status shows the progress on refresh.
		resp.Diagnostics.AddWarning("Snapshot not active yet", fmt.Sprintf("Snapshot %q of VPS %q exists but is not active "+
			"yet: %s. It stays in state; run terraform refresh later to see its status.", snap.Name, vpsName, err))
	case retry.IsNotFound(err):
		resp.State.RemoveResource(ctx)
		resp.Diagnostics.AddError("Snapshot disappeared", fmt.Sprintf("Snapshot %q of VPS %q was removed while it was "+
			"being made: %s. TransIP may have failed to make it; check the VPS in the control panel and apply again.",
			snap.Name, vpsName, err))
		return
	default:
		resp.Diagnostics.AddError("Unable to read the new snapshot", fmt.Sprintf("Snapshot %q of VPS %q was created, "+
			"but reading it failed: %s", snap.Name, vpsName, err))
	}
	setSnapshot(ctx, newOSNamer(r.data.Client), &plan, vpsName, snap)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *VpsSnapshotResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state vpsSnapshotModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	vpsName, name, diags := snapshotIDParts(state.ID.ValueString())
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	repo := vps.Repository{Client: r.data.Client}
	var s vps.Snapshot
	err := retry.Do(ctx, func() error {
		var err error
		s, err = repo.GetSnapshotByName(vpsName, name)
		return err
	})
	if retry.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to read snapshot", err.Error())
		return
	}
	if state.StartVps.IsNull() || state.StartVps.IsUnknown() {
		// After an import: start_vps only mattered at creation.
		state.StartVps = types.BoolValue(true)
	}
	setSnapshot(ctx, newOSNamer(r.data.Client), &state, vpsName, s)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update only records start_vps: every other argument replaces the snapshot.
func (r *VpsSnapshotResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan vpsSnapshotModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *VpsSnapshotResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state vpsSnapshotModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Delete(ctx, 30*time.Minute)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	vpsName, name, diags := snapshotIDParts(state.ID.ValueString())
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	repo := vps.Repository{Client: r.data.Client}
	err := retry.Do(ctx, func() error { return repo.RemoveSnapshot(vpsName, name) })
	if retry.IsNotFound(err) {
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to remove snapshot", fmt.Sprintf("Removing snapshot %q of VPS %q failed: %s", name, vpsName, err))
		return
	}
	// Removal is asynchronous. Wait until it is gone, so a replacement
	// doesn't count against the VPS's snapshot limit twice.
	err = wait.Until(ctx, snapshotPollInterval, fmt.Sprintf("snapshot %q of VPS %q to be removed", name, vpsName), func() (string, bool, error) {
		s, err := repo.GetSnapshotByName(vpsName, name)
		if retry.IsNotFound(err) {
			return "removed", true, nil
		}
		if err != nil {
			return "", false, err
		}
		return string(s.Status), false, nil
	})
	if err != nil {
		resp.Diagnostics.AddError("Snapshot not removed", err.Error())
	}
}

func (r *VpsSnapshotResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	vpsName, _, diags := snapshotIDParts(req.ID)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("vps_name"), vpsName)...)
}

func snapshotIDParts(id string) (vpsName, name string, diags diag.Diagnostics) {
	vpsName, name, ok := strings.Cut(id, "/")
	if !ok || vpsName == "" || name == "" || strings.Contains(name, "/") {
		diags.AddError("Invalid snapshot ID", fmt.Sprintf("Expected `<vps_name>/<snapshot name>`, got %q.", id))
	}
	return vpsName, name, diags
}

func listSnapshots(ctx context.Context, repo vps.Repository, vpsName string) ([]vps.Snapshot, error) {
	var all []vps.Snapshot
	err := retry.Do(ctx, func() error {
		var err error
		all, err = repo.GetSnapshots(vpsName)
		return err
	})
	return all, err
}

func setSnapshot(ctx context.Context, n *osNamer, m *vpsSnapshotModel, vpsName string, s vps.Snapshot) {
	m.ID = types.StringValue(vpsName + "/" + s.Name)
	m.VpsName = types.StringValue(vpsName)
	m.Name = types.StringValue(s.Name)
	m.Description = types.StringValue(s.Description)
	m.Status = types.StringValue(string(s.Status))
	m.DateTimeCreate = types.StringValue(s.DateTimeCreate)
	m.DiskSize = types.Int64Value(s.DiskSize)
	m.OperatingSystem = types.StringValue(n.resolve(ctx, s.OperatingSystem, m.OperatingSystem))
}
