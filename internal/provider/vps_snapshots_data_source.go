// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/transip/gotransip/v6/vps"
)

var _ datasource.DataSourceWithConfigure = &VpsSnapshotsDataSource{}

// NewVpsSnapshotsDataSource returns the transip_vps_snapshots data source.
func NewVpsSnapshotsDataSource() datasource.DataSource { return &VpsSnapshotsDataSource{} }

// VpsSnapshotsDataSource lists the snapshots of one VPS.
type VpsSnapshotsDataSource struct{ data *ProviderData }

type vpsSnapshotsModel struct {
	ID          types.String        `tfsdk:"id"`
	VpsName     types.String        `tfsdk:"vps_name"`
	Description types.String        `tfsdk:"description"`
	Names       []string            `tfsdk:"names"`
	Snapshots   []vpsSnapshotEntity `tfsdk:"snapshots"`
}

type vpsSnapshotEntity struct {
	Name            string `tfsdk:"name"`
	Description     string `tfsdk:"description"`
	Status          string `tfsdk:"status"`
	DateTimeCreate  string `tfsdk:"date_time_create"`
	DiskSize        int64  `tfsdk:"disk_size"`
	OperatingSystem string `tfsdk:"operating_system"`
}

func (d *VpsSnapshotsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vps_snapshots"
}

func (d *VpsSnapshotsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Computed: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists the snapshots of a VPS, oldest first, for example to find a golden image by its " +
			"description.",
		Attributes: map[string]schema.Attribute{
			"id":       str("`<vps_name>`, or `<vps_name>/<description>` with a description filter."),
			"vps_name": schema.StringAttribute{MarkdownDescription: "The VPS whose snapshots to list.", Required: true},
			"description": schema.StringAttribute{
				MarkdownDescription: "Only list snapshots with exactly this description.", Optional: true,
			},
			"names": schema.ListAttribute{
				MarkdownDescription: "Snapshot names, oldest first.", Computed: true, ElementType: types.StringType,
			},
			"snapshots": schema.ListNestedAttribute{
				MarkdownDescription: "The snapshots, oldest first.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"name":             str("The snapshot name."),
					"description":      str("The snapshot description."),
					"status":           str("The snapshot status. Only `active` snapshots can be restored."),
					"date_time_create": str("When the snapshot was made, as `YYYY-MM-DD hh:mm:ss`."),
					"disk_size":        schema.Int64Attribute{MarkdownDescription: "The snapshot size in kB.", Computed: true},
					"operating_system": str("The operating system in the snapshot."),
				}},
			},
		},
	}
}

func (d *VpsSnapshotsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = providerData(req.ProviderData, &resp.Diagnostics)
}

func (d *VpsSnapshotsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m vpsSnapshotsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	vpsName := m.VpsName.ValueString()
	all, err := listSnapshots(ctx, vps.Repository{Client: d.data.Client}, vpsName)
	if err != nil {
		resp.Diagnostics.AddError("Unable to list snapshots", fmt.Sprintf("Listing snapshots of VPS %q failed: %s", vpsName, err))
		return
	}
	// The date format sorts as text; the name breaks ties.
	slices.SortFunc(all, func(a, b vps.Snapshot) int {
		return cmp.Or(cmp.Compare(a.DateTimeCreate, b.DateTimeCreate), cmp.Compare(a.Name, b.Name))
	})

	m.ID = types.StringValue(vpsName)
	filter := !m.Description.IsNull()
	if filter {
		m.ID = types.StringValue(vpsName + "/" + m.Description.ValueString())
	}
	m.Names, m.Snapshots = []string{}, []vpsSnapshotEntity{}
	osNames := newOSNamer(d.data.Client)
	for _, s := range all {
		if filter && s.Description != m.Description.ValueString() {
			continue
		}
		m.Names = append(m.Names, s.Name)
		m.Snapshots = append(m.Snapshots, vpsSnapshotEntity{
			Name: s.Name, Description: s.Description, Status: string(s.Status),
			DateTimeCreate: s.DateTimeCreate, DiskSize: s.DiskSize, OperatingSystem: osNames.name(ctx, s.OperatingSystem),
		})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
