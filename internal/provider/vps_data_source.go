// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/transip/gotransip/v6/ipaddress"
	"github.com/transip/gotransip/v6/vps"
)

var _ datasource.DataSourceWithConfigure = &VpsDataSource{}

// NewVpsDataSource returns the transip_vps data source.
func NewVpsDataSource() datasource.DataSource {
	return &VpsDataSource{}
}

// VpsDataSource looks up a single VPS by name.
type VpsDataSource struct {
	data *ProviderData
}

// VpsDataSourceModel is the transip_vps data source model. Attribute names
// match the aequitas/transip provider so configurations port unchanged.
type VpsDataSourceModel struct {
	ID               types.String `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	UUID             types.String `tfsdk:"uuid"`
	Description      types.String `tfsdk:"description"`
	ProductName      types.String `tfsdk:"product_name"`
	OperatingSystem  types.String `tfsdk:"operating_system"`
	DiskSize         types.Int64  `tfsdk:"disk_size"`
	MemorySize       types.Int64  `tfsdk:"memory_size"`
	CPUs             types.Int64  `tfsdk:"cpus"`
	Status           types.String `tfsdk:"status"`
	IPAddress        types.String `tfsdk:"ip_address"`
	MacAddress       types.String `tfsdk:"mac_address"`
	IsLocked         types.Bool   `tfsdk:"is_locked"`
	IsBlocked        types.Bool   `tfsdk:"is_blocked"`
	IsCustomerLocked types.Bool   `tfsdk:"is_customer_locked"`
	AvailabilityZone types.String `tfsdk:"availability_zone"`
	Tags             types.List   `tfsdk:"tags"`
	IPv4Addresses    types.List   `tfsdk:"ipv4_addresses"`
	IPv6Addresses    types.List   `tfsdk:"ipv6_addresses"`
}

func (d *VpsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vps"
}

func (d *VpsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	computedString := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Computed: true}
	}
	computedInt := func(desc string) schema.Int64Attribute {
		return schema.Int64Attribute{MarkdownDescription: desc, Computed: true}
	}
	computedBool := func(desc string) schema.BoolAttribute {
		return schema.BoolAttribute{MarkdownDescription: desc, Computed: true}
	}
	computedList := func(desc string) schema.ListAttribute {
		return schema.ListAttribute{MarkdownDescription: desc, Computed: true, ElementType: types.StringType}
	}

	resp.Schema = schema.Schema{
		MarkdownDescription: "Looks up a TransIP VPS by its name.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				MarkdownDescription: "The unique VPS name, for example `example-vps`.",
				Required:            true,
			},
			"id":                 computedString("The VPS name. Present for compatibility with the aequitas/transip provider."),
			"uuid":               computedString("The unique identifier of the VPS."),
			"description":        computedString("The description set by the customer."),
			"product_name":       computedString("The product name, for example `vps-bladevps-x4`."),
			"operating_system":   computedString("The operating system installed on the VPS."),
			"disk_size":          computedInt("The disk size in kB."),
			"memory_size":        computedInt("The memory size in kB."),
			"cpus":               computedInt("The number of CPUs."),
			"status":             computedString("The VPS status: `created`, `installing`, `running`, `stopped` or `paused`."),
			"ip_address":         computedString("The main IP address of the VPS."),
			"mac_address":        computedString("The MAC address of the VPS."),
			"is_locked":          computedBool("Whether another process is currently changing the VPS."),
			"is_blocked":         computedBool("Whether the VPS is administratively blocked."),
			"is_customer_locked": computedBool("Whether the customer locked the VPS against changes."),
			"availability_zone":  computedString("The availability zone the VPS is in."),
			"tags":               computedList("The custom tags on the VPS."),
			"ipv4_addresses":     computedList("All IPv4 addresses assigned to the VPS."),
			"ipv6_addresses":     computedList("All IPv6 addresses assigned to the VPS."),
		},
	}
}

func (d *VpsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = providerData(req.ProviderData, &resp.Diagnostics)
}

func (d *VpsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data VpsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	repo := vps.Repository{Client: d.data.Client}
	name := data.Name.ValueString()

	v, err := repo.GetByName(name)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read VPS", fmt.Sprintf("Looking up VPS %q failed: %s", name, err))
		return
	}

	ips, err := repo.GetIPAddresses(name)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read VPS IP addresses", fmt.Sprintf("Looking up IP addresses of VPS %q failed: %s", name, err))
		return
	}
	v4, v6 := splitIPs(ips)

	tags := v.Tags
	if tags == nil {
		tags = []string{}
	}

	data.ID = types.StringValue(v.Name)
	data.Name = types.StringValue(v.Name)
	data.UUID = types.StringValue(v.UUID)
	data.Description = types.StringValue(v.Description)
	data.ProductName = types.StringValue(v.ProductName)
	data.OperatingSystem = types.StringValue(newOSNamer(d.data.Client).name(ctx, v.OperatingSystem))
	data.DiskSize = types.Int64Value(v.DiskSize)
	data.MemorySize = types.Int64Value(v.MemorySize)
	data.CPUs = types.Int64Value(int64(v.CPUs))
	data.Status = types.StringValue(string(v.Status))
	data.IPAddress = types.StringValue(v.IPAddress)
	data.MacAddress = types.StringValue(v.MacAddress)
	data.IsLocked = types.BoolValue(v.IsLocked)
	data.IsBlocked = types.BoolValue(v.IsBlocked)
	data.IsCustomerLocked = types.BoolValue(v.IsCustomerLocked)
	data.AvailabilityZone = types.StringValue(v.AvailabilityZone)

	var diags diag.Diagnostics
	data.Tags, diags = types.ListValueFrom(ctx, types.StringType, tags)
	resp.Diagnostics.Append(diags...)
	data.IPv4Addresses, diags = types.ListValueFrom(ctx, types.StringType, v4)
	resp.Diagnostics.Append(diags...)
	data.IPv6Addresses, diags = types.ListValueFrom(ctx, types.StringType, v6)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// splitIPs separates IPv4 from IPv6 addresses. net.IP parsed from JSON is
// always 16 bytes long, so the family must be checked with To4, not len.
func splitIPs(ips []ipaddress.IPAddress) (v4, v6 []string) {
	v4, v6 = []string{}, []string{}
	for _, ip := range ips {
		addr := ip.Address
		switch {
		case addr == nil:
			continue
		case addr.To4() != nil:
			v4 = append(v4, addr.String())
		default:
			v6 = append(v6, addr.String())
		}
	}
	return v4, v6
}
