// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/transip/gotransip/v6/ipaddress"
	"github.com/transip/gotransip/v6/vps"

	"github.com/spinehq/terraform-provider-transip/internal/retry"
)

var (
	_ resource.ResourceWithConfigure   = &VpsFirewallResource{}
	_ resource.ResourceWithImportState = &VpsFirewallResource{}
)

const defaultFirewallTimeout = 10 * time.Minute

// NewVpsFirewallResource returns the transip_vps_firewall resource.
func NewVpsFirewallResource() resource.Resource {
	return &VpsFirewallResource{}
}

// VpsFirewallResource manages the firewall of one VPS.
//
// TransIP models the firewall as a singleton per VPS that is replaced as a
// whole by PUT /vps/{name}/firewall. So Create and Update are the same single
// call, and the firewall is never destroyed and recreated: there is no window
// in which the VPS has no firewall.
type VpsFirewallResource struct {
	data *ProviderData
}

type vpsFirewallModel struct {
	ID          types.String   `tfsdk:"id"`
	VpsName     types.String   `tfsdk:"vps_name"`
	IsEnabled   types.Bool     `tfsdk:"is_enabled"`
	InboundRule types.Set      `tfsdk:"inbound_rule"`
	Timeouts    timeouts.Value `tfsdk:"timeouts"`
}

type vpsFirewallRuleModel struct {
	Description types.String `tfsdk:"description"`
	Protocol    types.String `tfsdk:"protocol"`
	Port        types.String `tfsdk:"port"`
	Whitelist   types.List   `tfsdk:"whitelist"`
}

var firewallRuleAttrTypes = map[string]attr.Type{
	"description": types.StringType,
	"protocol":    types.StringType,
	"port":        types.StringType,
	"whitelist":   types.ListType{ElemType: types.StringType},
}

func (r *VpsFirewallResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vps_firewall"
}

func (r *VpsFirewallResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the firewall of a TransIP VPS.\n\n" +
			"Adding, removing or editing rules and enabling or disabling the firewall are applied in place with " +
			"a single API call that replaces the whole rule set. The firewall is never destroyed and recreated " +
			"for these changes, so `create_before_destroy` is unnecessary and there is no moment in which the " +
			"VPS is unprotected. Only changing `vps_name` replaces the resource: the old VPS's firewall is " +
			"disabled and cleared, then the new VPS's firewall is set.\n\n" +
			"Destroying this resource disables the firewall and removes all rules. Manage each VPS firewall with " +
			"exactly one `transip_vps_firewall` resource.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The VPS name.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"vps_name": schema.StringAttribute{
				MarkdownDescription: "Name of the VPS this firewall belongs to. Changing it moves the managed " +
					"firewall to another VPS: the old VPS's firewall is disabled and cleared, and the new one is set.",
				Required: true,
				PlanModifiers: []planmodifier.String{
					// The firewall is a per-VPS singleton addressed by VPS name; a
					// different name is a different API object, not an update.
					stringplanmodifier.RequiresReplace(),
				},
			},
			"is_enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the firewall is enabled. Defaults to `true`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{Create: true, Update: true, Delete: true}),
		},
		Blocks: map[string]schema.Block{
			"inbound_rule": schema.SetNestedBlock{
				MarkdownDescription: "An inbound rule. Traffic not matched by any rule is blocked while the firewall is enabled.",
				NestedObject: schema.NestedBlockObject{
					Attributes: map[string]schema.Attribute{
						"description": schema.StringAttribute{
							MarkdownDescription: "The rule name.",
							Required:            true,
						},
						"protocol": schema.StringAttribute{
							MarkdownDescription: "The protocol: `tcp`, `udp` or `tcp_udp`. Defaults to `tcp`.",
							Optional:            true,
							Computed:            true,
							Default:             stringdefault.StaticString("tcp"),
							Validators:          []validator.String{stringvalidator.OneOf("tcp", "udp", "tcp_udp")},
						},
						"port": schema.StringAttribute{
							MarkdownDescription: "A port (`\"22\"`) or an inclusive range (`\"8000-8100\"`), from 1 to 65535.",
							Required:            true,
							Validators:          []validator.String{portValidator{}},
						},
						"whitelist": schema.ListAttribute{
							MarkdownDescription: "CIDR ranges allowed to connect, for example `203.0.113.10/32` or " +
								"`2001:db8::/48`. Write them in canonical form, with no host bits set. " +
								"Omit it to allow everyone.",
							Optional:    true,
							ElementType: types.StringType,
							Validators: []validator.List{
								// An empty list and an omitted list mean the same to the API
								// ("allow everyone"); allowing both would make the read-back
								// ambiguous, so only omission is accepted.
								listvalidator.SizeAtLeast(1),
								cidrListValidator{},
							},
						},
					},
				},
			},
		},
	}
}

func (r *VpsFirewallResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = providerData(req.ProviderData, &resp.Diagnostics)
}

func (r *VpsFirewallResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan vpsFirewallModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, diags := plan.Timeouts.Create(ctx, defaultFirewallTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	r.put(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *VpsFirewallResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan vpsFirewallModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, diags := plan.Timeouts.Update(ctx, defaultFirewallTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	r.put(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// put replaces the whole firewall with the planned one. The validators only
// accept values in the form TransIP stores, so the plan is what the API holds.
func (r *VpsFirewallResource) put(ctx context.Context, plan *vpsFirewallModel, diags *diag.Diagnostics) {
	name := plan.VpsName.ValueString()

	fw, d := firewallFromModel(ctx, plan)
	diags.Append(d...)
	if diags.HasError() {
		return
	}

	repo := vps.FirewallRepository{Client: r.data.Client}
	err := retry.Do(ctx, func() error { return repo.UpdateFirewall(name, fw) })
	if err != nil {
		diags.AddError("Unable to update VPS firewall", fmt.Sprintf("Updating the firewall of VPS %q failed: %s", name, err))
		return
	}

	plan.ID = types.StringValue(name)
}

func (r *VpsFirewallResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state vpsFirewallModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := state.ID.ValueString()
	if name == "" {
		name = state.VpsName.ValueString()
	}

	repo := vps.FirewallRepository{Client: r.data.Client}
	var fw vps.Firewall
	err := retry.Do(ctx, func() error {
		var err error
		fw, err = repo.GetFirewall(name)
		return err
	})
	if retry.IsNotFound(err) {
		// The VPS is gone, and its firewall with it.
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to read VPS firewall", fmt.Sprintf("Reading the firewall of VPS %q failed: %s", name, err))
		return
	}

	resp.Diagnostics.Append(firewallToModel(name, fw, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *VpsFirewallResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state vpsFirewallModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, diags := state.Timeouts.Delete(ctx, defaultFirewallTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	name := state.VpsName.ValueString()
	repo := vps.FirewallRepository{Client: r.data.Client}
	err := retry.Do(ctx, func() error {
		return repo.UpdateFirewall(name, vps.Firewall{IsEnabled: false, RuleSet: []vps.FirewallRule{}})
	})
	if err != nil && !retry.IsNotFound(err) {
		resp.Diagnostics.AddError("Unable to disable VPS firewall", fmt.Sprintf("Disabling the firewall of VPS %q failed: %s", name, err))
	}
}

func (r *VpsFirewallResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("vps_name"), req.ID)...)
}

// firewallFromModel converts the Terraform model to the API object.
func firewallFromModel(ctx context.Context, m *vpsFirewallModel) (vps.Firewall, diag.Diagnostics) {
	var diags diag.Diagnostics
	fw := vps.Firewall{IsEnabled: m.IsEnabled.ValueBool(), RuleSet: []vps.FirewallRule{}}

	if m.InboundRule.IsNull() || m.InboundRule.IsUnknown() {
		return fw, diags
	}

	var rules []vpsFirewallRuleModel
	diags.Append(m.InboundRule.ElementsAs(ctx, &rules, false)...)
	if diags.HasError() {
		return fw, diags
	}

	for _, rule := range rules {
		start, end, err := parsePort(rule.Port.ValueString())
		if err != nil {
			diags.AddError("Invalid firewall port", err.Error())
			continue
		}

		var cidrs []string
		if !rule.Whitelist.IsNull() && !rule.Whitelist.IsUnknown() {
			diags.Append(rule.Whitelist.ElementsAs(ctx, &cidrs, false)...)
		}
		whitelist := make([]ipaddress.IPRange, 0, len(cidrs))
		for _, c := range cidrs {
			_, n, err := net.ParseCIDR(c)
			if err != nil {
				diags.AddError("Invalid whitelist entry", fmt.Sprintf("%q is not a CIDR range: %s", c, err))
				continue
			}
			whitelist = append(whitelist, ipaddress.IPRange{IPNet: *n})
		}

		fw.RuleSet = append(fw.RuleSet, vps.FirewallRule{
			Description: rule.Description.ValueString(),
			Protocol:    rule.Protocol.ValueString(),
			StartPort:   start,
			EndPort:     end,
			Whitelist:   whitelist,
		})
	}
	return fw, diags
}

// firewallToModel writes the API object into the model, keeping timeouts.
func firewallToModel(name string, fw vps.Firewall, m *vpsFirewallModel) diag.Diagnostics {
	var diags diag.Diagnostics

	rules := make([]attr.Value, 0, len(fw.RuleSet))
	for _, r := range fw.RuleSet {
		// No whitelist means "allow everyone", which the schema models as null.
		wl := types.ListNull(types.StringType)
		if len(r.Whitelist) > 0 {
			cidrs := make([]attr.Value, 0, len(r.Whitelist))
			for _, w := range r.Whitelist {
				cidrs = append(cidrs, types.StringValue(w.String()))
			}
			var d diag.Diagnostics
			wl, d = types.ListValue(types.StringType, cidrs)
			diags.Append(d...)
		}

		obj, d := types.ObjectValue(firewallRuleAttrTypes, map[string]attr.Value{
			"description": types.StringValue(r.Description),
			"protocol":    types.StringValue(r.Protocol),
			"port":        types.StringValue(formatPort(r.StartPort, r.EndPort)),
			"whitelist":   wl,
		})
		diags.Append(d...)
		rules = append(rules, obj)
	}

	set, d := types.SetValue(types.ObjectType{AttrTypes: firewallRuleAttrTypes}, rules)
	diags.Append(d...)

	m.ID = types.StringValue(name)
	m.VpsName = types.StringValue(name)
	m.IsEnabled = types.BoolValue(fw.IsEnabled)
	m.InboundRule = set
	return diags
}

var portPattern = regexp.MustCompile(`^(\d+)(?:-(\d+))?$`)

func parsePort(s string) (start, end int, err error) {
	m := portPattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, 0, fmt.Errorf("port %q must be a number like \"22\" or a range like \"8000-8100\"", s)
	}
	start, _ = strconv.Atoi(m[1])
	end = start
	if m[2] != "" {
		end, _ = strconv.Atoi(m[2])
	}
	if start < 1 || end > 65535 || start > end {
		return 0, 0, fmt.Errorf("port %q must be between 1 and 65535, with the range start not above its end", s)
	}
	return start, end, nil
}

func formatPort(start, end int) string {
	if start == end {
		return strconv.Itoa(start)
	}
	return fmt.Sprintf("%d-%d", start, end)
}

// portValidator checks the port syntax at plan time and requires the
// canonical form the API reads back ("22", not "22-22" or "022"), so a
// valid config never shows a perpetual diff.
type portValidator struct{}

func (portValidator) Description(context.Context) string {
	return "must be a port or port range between 1 and 65535"
}

func (v portValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (portValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	raw := req.ConfigValue.ValueString()
	start, end, err := parsePort(raw)
	if err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid firewall port", err.Error())
		return
	}
	if canonical := formatPort(start, end); canonical != raw {
		resp.Diagnostics.AddAttributeError(req.Path, "Non-canonical firewall port",
			fmt.Sprintf("Write port %q as %q. TransIP stores it in that form, so anything else would show a change on every plan.", raw, canonical))
	}
}

// cidrListValidator requires canonical CIDR ranges ("10.0.0.0/24", not
// "10.0.0.5/24"), because TransIP stores the network address and would
// otherwise produce a perpetual diff.
type cidrListValidator struct{}

func (cidrListValidator) Description(context.Context) string {
	return "each entry must be a CIDR range in canonical form"
}

func (v cidrListValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (cidrListValidator) ValidateList(_ context.Context, req validator.ListRequest, resp *validator.ListResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	for i, el := range req.ConfigValue.Elements() {
		s, ok := el.(types.String)
		if !ok || s.IsNull() || s.IsUnknown() {
			continue
		}
		p := req.Path.AtListIndex(i)
		_, n, err := net.ParseCIDR(s.ValueString())
		if err != nil {
			resp.Diagnostics.AddAttributeError(p, "Invalid whitelist entry",
				fmt.Sprintf("%q is not a CIDR range. Use 203.0.113.10/32 for a single IPv4 address.", s.ValueString()))
			continue
		}
		if n.String() != s.ValueString() {
			resp.Diagnostics.AddAttributeError(p, "Non-canonical whitelist entry",
				fmt.Sprintf("Write %q as %q. TransIP stores the network address, so anything else would show a change on every plan.", s.ValueString(), n.String()))
		}
	}
}
