// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"cmp"
	"context"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/transip/gotransip/v6/availabilityzone"
	"github.com/transip/gotransip/v6/product"

	"github.com/spinehq/terraform-provider-transip/internal/retry"
)

var (
	_ datasource.DataSourceWithConfigure = &ProductsDataSource{}
	_ datasource.DataSourceWithConfigure = &AvailabilityZonesDataSource{}
)

// productCategories lists the data source's category names, in output order,
// with the API's product group for each. The validator and Read both use it.
var productCategories = []struct {
	name string
	list func(product.Products) []product.Product
}{
	{"vps", func(p product.Products) []product.Product { return p.Vps }},
	{"vps_addon", func(p product.Products) []product.Product { return p.VpsAddon }},
	{"haip", func(p product.Products) []product.Product { return p.Haip }},
	{"big_storage", func(p product.Products) []product.Product { return p.BigStorage }},
	{"block_storage", func(p product.Products) []product.Product { return p.BlockStorage }},
	{"private_networks", func(p product.Products) []product.Product { return p.PrivateNetworks }},
}

func productCategoryNames() []string {
	names := make([]string, len(productCategories))
	for i, c := range productCategories {
		names[i] = c.name
	}
	return names
}

// NewProductsDataSource returns the transip_products data source.
func NewProductsDataSource() datasource.DataSource { return &ProductsDataSource{} }

// ProductsDataSource lists the products TransIP sells, such as VPS sizes.
type ProductsDataSource struct{ data *ProviderData }

type productsModel struct {
	ID       types.String   `tfsdk:"id"`
	Category types.String   `tfsdk:"category"`
	Names    []string       `tfsdk:"names"`
	Products []productModel `tfsdk:"products"`
}

type productModel struct {
	Category       string `tfsdk:"category"`
	Name           string `tfsdk:"name"`
	Description    string `tfsdk:"description"`
	Price          int64  `tfsdk:"price"`
	RecurringPrice int64  `tfsdk:"recurring_price"`
}

func (d *ProductsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_products"
}

func (d *ProductsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists the products TransIP sells, for example the VPS sizes you can use as " +
			"`transip_vps.product_name`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{MarkdownDescription: "The category, or `all`.", Computed: true},
			"category": schema.StringAttribute{
				MarkdownDescription: "Only list products in this category: `vps`, `vps_addon`, `haip`, `big_storage`, " +
					"`block_storage` or `private_networks`. Lists every category when omitted.",
				Optional:   true,
				Validators: []validator.String{stringvalidator.OneOf(productCategoryNames()...)},
			},
			"names": schema.ListAttribute{
				MarkdownDescription: "Product names, sorted.", Computed: true, ElementType: types.StringType,
			},
			"products": schema.ListNestedAttribute{
				MarkdownDescription: "The products, grouped by category in the order listed under `category`, each group sorted by name.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"category":        schema.StringAttribute{MarkdownDescription: "The product category.", Computed: true},
					"name":            schema.StringAttribute{MarkdownDescription: "The product name, for example `vps-bladevps-x1`.", Computed: true},
					"description":     schema.StringAttribute{MarkdownDescription: "Description of the product.", Computed: true},
					"price":           schema.Int64Attribute{MarkdownDescription: "One-off price in euro cents, excluding VAT.", Computed: true},
					"recurring_price": schema.Int64Attribute{MarkdownDescription: "Monthly price in euro cents, excluding VAT.", Computed: true},
				}},
			},
		},
	}
}

func (d *ProductsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = providerData(req.ProviderData, &resp.Diagnostics)
}

func (d *ProductsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m productsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	repo := product.Repository{Client: d.data.Client}
	var all product.Products
	err := retry.Do(ctx, func() error {
		var err error
		all, err = repo.GetAll()
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to list products", err.Error())
		return
	}

	want := m.Category.ValueString()
	m.Products, m.Names = []productModel{}, []string{}
	for _, c := range productCategories {
		cat := c.name
		if want != "" && cat != want {
			continue
		}
		ps := slices.Clone(c.list(all))
		slices.SortFunc(ps, func(a, b product.Product) int { return cmp.Compare(a.Name, b.Name) })
		for _, p := range ps {
			m.Products = append(m.Products, productModel{
				Category: cat, Name: p.Name, Description: p.Description,
				Price: int64(p.Price), RecurringPrice: int64(p.RecurringPrice),
			})
			m.Names = append(m.Names, p.Name)
		}
	}
	slices.Sort(m.Names)
	m.ID = types.StringValue("all")
	if want != "" {
		m.ID = types.StringValue(want)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// NewAvailabilityZonesDataSource returns the transip_availability_zones data source.
func NewAvailabilityZonesDataSource() datasource.DataSource { return &AvailabilityZonesDataSource{} }

// AvailabilityZonesDataSource lists the TransIP availability zones.
type AvailabilityZonesDataSource struct{ data *ProviderData }

type availabilityZonesModel struct {
	ID      types.String            `tfsdk:"id"`
	Default types.String            `tfsdk:"default"`
	Names   []string                `tfsdk:"names"`
	Zones   []availabilityZoneModel `tfsdk:"availability_zones"`
}

type availabilityZoneModel struct {
	Name      string `tfsdk:"name"`
	Country   string `tfsdk:"country"`
	IsDefault bool   `tfsdk:"is_default"`
}

func (d *AvailabilityZonesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_availability_zones"
}

func (d *AvailabilityZonesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists the TransIP availability zones, for `transip_vps.availability_zone`.",
		Attributes: map[string]schema.Attribute{
			"id":      schema.StringAttribute{MarkdownDescription: "Always `availability_zones`.", Computed: true},
			"default": schema.StringAttribute{MarkdownDescription: "The name of the default zone. Null if TransIP marks none as default.", Computed: true},
			"names": schema.ListAttribute{
				MarkdownDescription: "Zone names, sorted.", Computed: true, ElementType: types.StringType,
			},
			"availability_zones": schema.ListNestedAttribute{
				MarkdownDescription: "The zones, sorted by name.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"name":       schema.StringAttribute{MarkdownDescription: "The zone name, for example `ams0`.", Computed: true},
					"country":    schema.StringAttribute{MarkdownDescription: "Two-letter country code.", Computed: true},
					"is_default": schema.BoolAttribute{MarkdownDescription: "Whether this is the default zone.", Computed: true},
				}},
			},
		},
	}
}

func (d *AvailabilityZonesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = providerData(req.ProviderData, &resp.Diagnostics)
}

func (d *AvailabilityZonesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	repo := availabilityzone.Repository{Client: d.data.Client}
	var zones []availabilityzone.AvailabilityZone
	err := retry.Do(ctx, func() error {
		var err error
		zones, err = repo.GetAll()
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to list availability zones", err.Error())
		return
	}
	slices.SortFunc(zones, func(a, b availabilityzone.AvailabilityZone) int { return cmp.Compare(a.Name, b.Name) })

	m := availabilityZonesModel{
		ID: types.StringValue("availability_zones"), Default: types.StringNull(),
		Names: []string{}, Zones: []availabilityZoneModel{},
	}
	for _, z := range zones {
		m.Zones = append(m.Zones, availabilityZoneModel{Name: z.Name, Country: z.Country, IsDefault: z.IsDefault})
		m.Names = append(m.Names, z.Name)
		if z.IsDefault {
			m.Default = types.StringValue(z.Name)
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
