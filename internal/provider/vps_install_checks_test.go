// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func installConfig(operatingSystem, attrs string) string {
	return firewallProvider + `
resource "transip_vps" "test" {
  product_name     = "vps-bladevps-x1"
  operating_system = "` + operatingSystem + `"
` + attrs + `
}
`
}

func TestVps_installChecks(t *testing.T) {
	api := newFakeAPI(t)
	cases := []struct {
		name, config, wantErr string
	}{
		{"unknown os", installConfig("WindowsServer2099Standard", ""), `(?s)"WindowsServer2099Standard" is not an operating system.*Available: WindowsServer2025Standard, debian-13,\s+ubuntu-24.04`},
		{"flavour not offered", installConfig("WindowsServer2025Standard", `install_flavour = "cloudinit"`), `WindowsServer2025Standard can be installed with\s+"preinstallable", not\s+"cloudinit"`},
		{"ssh keys on windows", installConfig("WindowsServer2025Standard", `ssh_keys = ["ssh-ed25519 AAAA"]`), `WindowsServer2025Standard takes no install arguments`},
		{"username on windows", installConfig("WindowsServer2025Standard", `username = "admin"`), `WindowsServer2025Standard takes no install arguments`},
		{"install_text on windows", installConfig("WindowsServer2025Standard", `install_text = "x"`), `WindowsServer2025Standard takes no install arguments`},
		{"ssh keys with installer", installConfig("ubuntu-24.04", `
  install_flavour = "installer"
  ssh_keys        = ["ssh-ed25519 AAAA"]`), `(?s)ssh_keys is not used by installer installs.*set install_flavour =\s+"cloudinit"`},
		{"hostname on windows", installConfig("WindowsServer2025Standard", `hostname = "app-1"`), `WindowsServer2025Standard takes no install arguments`},
		{"hostname with installer", installConfig("debian-13", `
  install_flavour = "installer"
  hostname        = "web-1"`), `hostname is not used by installer installs`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
				Steps: []resource.TestStep{{
					Config: tc.config, PlanOnly: true, ExpectError: regexp.MustCompile(tc.wantErr),
				}},
			})
		})
	}

	ok := []struct{ name, config string }{
		{"preinstallable with hostname", installConfig("debian-13", `
  install_flavour = "preinstallable"
  hostname        = "panel-1"`)},
		{"installer with preseed", installConfig("debian-13", `
  install_flavour = "installer"
  install_text    = "d-i passwd/root-login boolean false"`)},
		// More than one flavour and none chosen: TransIP picks, so no check.
		{"flavour left to TransIP", installConfig("ubuntu-24.04", `ssh_keys = ["ssh-ed25519 AAAA"]`)},
	}
	for _, tc := range ok {
		t.Run(tc.name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
				Steps:                    []resource.TestStep{{Config: tc.config, PlanOnly: true, ExpectNonEmptyPlan: true}},
			})
		})
	}

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.ordered) != 0 {
		t.Fatalf("a plan-only test ordered a VPS: %v", api.ordered)
	}
}

// A replacement plans the new VPS like a create, so the checks also stop a
// replacement onto an operating system that can't use the install arguments.
func TestVps_installChecksOnReplace(t *testing.T) {
	fastVpsPolling(t)
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{Config: installConfig("ubuntu-24.04", `
  install_flavour = "cloudinit"
  ssh_keys        = ["ssh-ed25519 AAAA"]
  allow_replace   = true`)},
			{
				Config: installConfig("WindowsServer2025Standard", `
  install_flavour = "cloudinit"
  ssh_keys        = ["ssh-ed25519 AAAA"]
  allow_replace   = true`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`WindowsServer2025Standard can be installed with\s+"preinstallable", not\s+"cloudinit"`),
			},
		},
	})
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.ordered) != 1 {
		t.Fatalf("expected only the first order, got %d", len(api.ordered))
	}
}
