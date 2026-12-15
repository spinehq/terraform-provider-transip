// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/transip/gotransip/v6/sshkey"

	"github.com/spinehq/terraform-provider-transip/internal/retry"
)

var (
	_ resource.ResourceWithConfigure   = &SSHKeyResource{}
	_ resource.ResourceWithImportState = &SSHKeyResource{}
)

// NewSSHKeyResource returns the transip_sshkey resource.
func NewSSHKeyResource() resource.Resource {
	return &SSHKeyResource{}
}

// SSHKeyResource manages an SSH key stored in the TransIP account, used for
// VPS installs.
type SSHKeyResource struct {
	data *ProviderData
}

type sshKeyModel struct {
	ID             types.String  `tfsdk:"id"`
	Description    types.String  `tfsdk:"description"`
	Key            trimmedString `tfsdk:"key"`
	MD5Fingerprint types.String  `tfsdk:"md5_fingerprint"`
	CreationDate   types.String  `tfsdk:"creation_date"`
}

func (r *SSHKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_sshkey"
}

func (r *SSHKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages an SSH key in the TransIP account. Changing `description` updates the key in " +
			"place; changing `key` replaces it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The numeric SSH key ID assigned by TransIP.",
				Computed:            true, PlanModifiers: keep,
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "A name for the key. Changes in place.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"key": schema.StringAttribute{
				MarkdownDescription: "The public key in OpenSSH format, for example the contents of `~/.ssh/id_ed25519.pub`. " +
					"Leading and trailing whitespace is ignored.",
				Required:   true,
				CustomType: trimmedStringType{},
				PlanModifiers: []planmodifier.String{
					ignoreSurroundingSpace{},
					// PUT /ssh-keys/{id} only accepts a description; the key itself cannot change.
					stringplanmodifier.RequiresReplace(),
				},
			},
			"md5_fingerprint": schema.StringAttribute{
				MarkdownDescription: "MD5 fingerprint of the key.", Computed: true, PlanModifiers: keep,
			},
			"creation_date": schema.StringAttribute{
				MarkdownDescription: "When the key was added, as `YYYY-MM-DD hh:mm:ss`.", Computed: true, PlanModifiers: keep,
			},
		},
	}
}

func (r *SSHKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = providerData(req.ProviderData, &resp.Diagnostics)
}

func (r *SSHKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan sshKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	repo := sshkey.Repository{Client: r.data.Client}
	key := strings.TrimSpace(plan.Key.ValueString())

	if err := retry.DoOnce(ctx, func() error { return repo.Add(key, plan.Description.ValueString()) }); err != nil {
		resp.Diagnostics.AddError("Unable to add SSH key", err.Error())
		return
	}

	// The add call returns no ID: find the key we just added.
	var all []sshkey.SSHKey
	err := retry.Do(ctx, func() error {
		var err error
		all, err = repo.GetAll()
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to find the added SSH key", err.Error())
		return
	}
	var found *sshkey.SSHKey
	for i := range all {
		if strings.TrimSpace(all[i].Key) == key && (found == nil || all[i].ID > found.ID) {
			found = &all[i]
		}
	}
	if found == nil {
		resp.Diagnostics.AddError("Unable to find the added SSH key", "TransIP accepted the key but does not list it.")
		return
	}
	setSSHKey(&plan, *found)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *SSHKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state sshKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, err := strconv.ParseInt(state.ID.ValueString(), 10, 64)
	if err != nil {
		resp.Diagnostics.AddError("Invalid SSH key ID", fmt.Sprintf("%q is not a numeric SSH key ID.", state.ID.ValueString()))
		return
	}
	repo := sshkey.Repository{Client: r.data.Client}
	var k sshkey.SSHKey
	err = retry.Do(ctx, func() error {
		var err error
		k, err = repo.GetByID(id)
		return err
	})
	if retry.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to read SSH key", err.Error())
		return
	}
	setSSHKey(&state, k)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *SSHKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan sshKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, err := strconv.ParseInt(plan.ID.ValueString(), 10, 64)
	if err != nil {
		resp.Diagnostics.AddError("Invalid SSH key ID", err.Error())
		return
	}
	repo := sshkey.Repository{Client: r.data.Client}
	err = retry.Do(ctx, func() error {
		return repo.Update(sshkey.SSHKey{ID: id, Description: plan.Description.ValueString()})
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to update SSH key", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *SSHKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state sshKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, err := strconv.ParseInt(state.ID.ValueString(), 10, 64)
	if err != nil {
		resp.Diagnostics.AddError("Invalid SSH key ID", err.Error())
		return
	}
	repo := sshkey.Repository{Client: r.data.Client}
	if err := retry.Do(ctx, func() error { return repo.Remove(id) }); err != nil && !retry.IsNotFound(err) {
		resp.Diagnostics.AddError("Unable to remove SSH key", err.Error())
	}
}

func (r *SSHKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if _, err := strconv.ParseInt(req.ID, 10, 64); err != nil {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected the numeric SSH key ID, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

// setSSHKey copies the API key into m. key uses trimmedStringType, so a key
// read with file() (trailing newline) matches the trimmed API value.
func setSSHKey(m *sshKeyModel, k sshkey.SSHKey) {
	m.ID = types.StringValue(strconv.FormatInt(k.ID, 10))
	m.Description = types.StringValue(k.Description)
	m.Key = newTrimmedString(k.Key)
	m.MD5Fingerprint = types.StringValue(k.MD5Fingerprint)
	m.CreationDate = types.StringValue("")
	if !k.CreationDate.IsZero() {
		m.CreationDate = types.StringValue(k.CreationDate.Format("2006-01-02 15:04:05"))
	}
}
