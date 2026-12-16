// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// aequitasProvider is the registry namespace and type of the community
// provider this one replaces.
const aequitasProvider = "aequitas/transip"

// moveFromAequitas returns a state mover for a `moved` block from the
// aequitas provider's typeName to this resource. Both providers use the
// same attribute names and import IDs, so the mover keeps the attributes
// both have, then runs the resource's own ImportState on top to set the ID
// and this provider's defaults. The next refresh reads the rest from the
// API, as after an import.
func moveFromAequitas(typeName string, r resource.ResourceWithImportState) resource.StateMover {
	return resource.StateMover{
		StateMover: func(ctx context.Context, req resource.MoveStateRequest, resp *resource.MoveStateResponse) {
			if req.SourceTypeName != typeName || !isAequitas(req.SourceProviderAddress) {
				return // not ours: the framework tries the next mover
			}
			if req.SourceRawState == nil {
				resp.Diagnostics.AddError("Unable to move resource state", "The source state is empty.")
				return
			}
			var src struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(req.SourceRawState.JSON, &src); err != nil || src.ID == "" {
				resp.Diagnostics.AddError("Unable to move resource state",
					fmt.Sprintf("Could not read the ID of the %s state from %s: %v", typeName, aequitasProvider, err))
				return
			}
			// Carry over every attribute both providers share, as
			// `terraform state replace-provider` would, so a plan without
			// a refresh still sees the operating system and zone.
			typ := resp.TargetState.Schema.Type().TerraformType(ctx)
			v, err := req.SourceRawState.UnmarshalWithOpts(typ, tfprotov6.UnmarshalOpts{
				ValueFromJSONOpts: tftypes.ValueFromJSONOpts{IgnoreUndefinedAttributes: true},
			})
			if err != nil {
				resp.Diagnostics.AddError("Unable to move resource state",
					fmt.Sprintf("Could not decode the %s state from %s: %v. Use `terraform state rm` and an import "+
						"block instead, and open an issue with the attribute named here.", typeName, aequitasProvider, err))
				return
			}
			resp.TargetState.Raw = v
			importResp := resource.ImportStateResponse{State: resp.TargetState}
			r.ImportState(ctx, resource.ImportStateRequest{ID: src.ID}, &importResp)
			resp.Diagnostics.Append(importResp.Diagnostics...)
			resp.TargetState = importResp.State
		},
	}
}

// isAequitas reports whether a provider address (HOSTNAME/NAMESPACE/TYPE)
// is the aequitas provider, on any registry host.
func isAequitas(addr string) bool {
	return strings.HasSuffix(strings.ToLower(addr), "/"+aequitasProvider)
}

var (
	_ resource.ResourceWithMoveState = (*VpsResource)(nil)
	_ resource.ResourceWithMoveState = (*VpsFirewallResource)(nil)
	_ resource.ResourceWithMoveState = (*DNSRecordResource)(nil)
	_ resource.ResourceWithMoveState = (*SSHKeyResource)(nil)
	_ resource.ResourceWithMoveState = (*DomainResource)(nil)
)

// MoveState accepts a moved block from aequitas' transip_vps.
func (r *VpsResource) MoveState(context.Context) []resource.StateMover {
	return []resource.StateMover{moveFromAequitas("transip_vps", r)}
}

// MoveState accepts a moved block from aequitas' transip_vps_firewall.
func (r *VpsFirewallResource) MoveState(context.Context) []resource.StateMover {
	return []resource.StateMover{moveFromAequitas("transip_vps_firewall", r)}
}

// MoveState accepts a moved block from aequitas' transip_dns_record.
func (r *DNSRecordResource) MoveState(context.Context) []resource.StateMover {
	return []resource.StateMover{moveFromAequitas("transip_dns_record", r)}
}

// MoveState accepts a moved block from aequitas' transip_sshkey.
func (r *SSHKeyResource) MoveState(context.Context) []resource.StateMover {
	return []resource.StateMover{moveFromAequitas("transip_sshkey", r)}
}

// MoveState accepts a moved block from aequitas' transip_domain.
func (r *DomainResource) MoveState(context.Context) []resource.StateMover {
	return []resource.StateMover{moveFromAequitas("transip_domain", r)}
}
