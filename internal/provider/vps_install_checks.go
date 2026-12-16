// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/transip/gotransip/v6/rest"
	"github.com/transip/gotransip/v6/vps"

	"github.com/spinehq/terraform-provider-transip/internal/retry"
)

// orderableOSVps is the VPS name TransIP's own clients use to list the
// operating systems that can be ordered, before a VPS exists.
const orderableOSVps = "placeholder"

// orderableOS is an operating system as GET /vps/{name}/operating-systems
// returns it. gotransip has no field for installFields yet.
type orderableOS struct {
	Name            string               `json:"name"`
	InstallFlavours []vps.InstallFlavour `json:"installFlavours"`
	// InstallFields lists the install arguments the operating system takes.
	// nil when TransIP leaves it out. TransIP returns an empty list for plain
	// Windows Server, which takes none.
	InstallFields []string `json:"installFields"`
}

// flavourOnlyArgs lists, per install argument, the install flavours that use
// it. An argument set with any other flavour would be ignored or rejected by
// TransIP after the order is placed, so the plan fails instead.
var flavourOnlyArgs = []struct {
	name     string
	flavours []vps.InstallFlavour
	value    func(*vpsModel) attr.Value
}{
	{"hostname", []vps.InstallFlavour{vps.InstallFlavourPreinstallable, vps.InstallFlavourCloudInit},
		func(m *vpsModel) attr.Value { return m.Hostname }},
	{"install_text", []vps.InstallFlavour{vps.InstallFlavourInstaller, vps.InstallFlavourCloudInit},
		func(m *vpsModel) attr.Value { return m.InstallText }},
	{"username", []vps.InstallFlavour{vps.InstallFlavourCloudInit}, func(m *vpsModel) attr.Value { return m.Username }},
	{"ssh_keys", []vps.InstallFlavour{vps.InstallFlavourCloudInit}, func(m *vpsModel) attr.Value { return m.SSHKeys }},
}

// checkInstall fails the plan for a new VPS when operating_system cannot be
// ordered, when install_flavour is not one the operating system offers, or
// when an install argument is set that the install flavour does not use (for
// example ssh_keys on Windows). It is skipped with source_snapshot, which
// replaces the install.
//
// When install_flavour is not set and the operating system offers more than
// one flavour, TransIP picks the flavour, so only the installFields check
// applies.
func (r *VpsResource) checkInstall(ctx context.Context, plan *vpsModel, diags *diag.Diagnostics) {
	if !plan.SourceSnapshot.IsNull() || plan.OperatingSystem.IsUnknown() || plan.InstallFlavour.IsUnknown() {
		return
	}
	var resp struct {
		OperatingSystems []orderableOS `json:"operatingSystems"`
	}
	err := retry.Do(ctx, func() error {
		return r.data.Client.Get(rest.Request{Endpoint: "/vps/" + orderableOSVps + "/operating-systems"}, &resp)
	})
	all := resp.OperatingSystems
	if err != nil {
		diags.AddAttributeError(path.Root("operating_system"), "Unable to list TransIP operating systems", err.Error())
		return
	}

	osName := plan.OperatingSystem.ValueString()
	i := slices.IndexFunc(all, func(o orderableOS) bool { return o.Name == osName })
	if i < 0 {
		names := make([]string, 0, len(all))
		for _, o := range all {
			names = append(names, o.Name)
		}
		slices.Sort(names)
		diags.AddAttributeError(path.Root("operating_system"), "Unknown operating system",
			fmt.Sprintf("%q is not an operating system TransIP offers for new VPSes. Available: %s.",
				osName, strings.Join(names, ", ")))
		return
	}
	offered, fields := all[i].InstallFlavours, all[i].InstallFields

	var flavour vps.InstallFlavour
	switch {
	case !plan.InstallFlavour.IsNull():
		flavour = vps.InstallFlavour(plan.InstallFlavour.ValueString())
		if !slices.Contains(offered, flavour) {
			diags.AddAttributeError(path.Root("install_flavour"), "Install flavour not offered",
				fmt.Sprintf("%s can be installed with %s, not %q.", osName, flavourList(offered), flavour))
			return
		}
	case len(offered) == 1:
		flavour = offered[0]
	}

	for _, a := range flavourOnlyArgs {
		if v := a.value(plan); v.IsNull() || v.IsUnknown() {
			continue // unset, or not known until apply
		}
		switch {
		case fields != nil && len(fields) == 0:
			diags.AddAttributeError(path.Root(a.name), fmt.Sprintf("%s takes no install arguments", osName),
				fmt.Sprintf("TransIP installs %s from an image without install arguments, so %s would be ignored. "+
					"Remove it, and configure the server after it is installed, or build it from a prepared snapshot "+
					"with source_snapshot.", osName, a.name))
		case flavour == "" || slices.Contains(a.flavours, flavour):
		default:
			hint := "Remove it."
			if slices.Contains(offered, vps.InstallFlavourCloudInit) && slices.Contains(a.flavours, vps.InstallFlavourCloudInit) {
				hint = `Remove it, or set install_flavour = "cloudinit".`
			}
			diags.AddAttributeError(path.Root(a.name), fmt.Sprintf("%s is not used by %s installs", a.name, flavour),
				fmt.Sprintf("%s is installed with the %q flavour, which does not use %s (only %s does). %s",
					osName, flavour, a.name, flavourList(a.flavours), hint))
		}
	}
}

func flavourList(fs []vps.InstallFlavour) string {
	s := make([]string, len(fs))
	for i, f := range fs {
		s[i] = fmt.Sprintf("%q", f)
	}
	if len(s) > 1 {
		return strings.Join(s[:len(s)-1], ", ") + " or " + s[len(s)-1]
	}
	return strings.Join(s, "")
}
