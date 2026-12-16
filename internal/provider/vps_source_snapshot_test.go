// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/transip/gotransip/v6/vps"
)

// goldenVpsConfig orders a VPS restored from snapshot snapName of VPS "golden".
func goldenVpsConfig(operatingSystem, snapName, extra string) string {
	return firewallProvider + fmt.Sprintf(`
resource "transip_vps" "test" {
  product_name     = "vps-bladevps-x1"
  operating_system = %q
  source_snapshot = {
    vps_name      = "golden"
    snapshot_name = %q
  }
%s
}
`, operatingSystem, snapName, extra)
}

func newGoldenFakeAPI(t *testing.T) *fakeAPI {
	api := newFakeAPI(t)
	api.servers["golden"] = &vps.Vps{Name: "golden", ProductName: "vps-bladevps-x1", OperatingSystem: "WindowsServer2025Standard"}
	api.addSnapshot("golden", "snap-gold", "windows-golden", "2026-12-01 08:00:00")
	return api
}

func TestVps_sourceSnapshotRestores(t *testing.T) {
	fastVpsPolling(t)
	fastSnapshotPolling(t)
	api := newGoldenFakeAPI(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{
				Config: goldenVpsConfig("WindowsServer2025Standard", "snap-gold", ""),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(vpsAddr, tfjsonpath.New("status"), knownvalue.StringExact("running")),
					statecheck.ExpectKnownValue(vpsAddr, tfjsonpath.New("operating_system"), knownvalue.StringExact("WindowsServer2025Standard")),
					statecheck.ExpectKnownValue(vpsAddr, tfjsonpath.New("source_snapshot").AtMapKey("snapshot_name"), knownvalue.StringExact("snap-gold")),
				},
				Check: func(*terraform.State) error {
					api.mu.Lock()
					defer api.mu.Unlock()
					if want := []string{"golden/snap-gold->spinehq-vps1"}; !slices.Equal(api.restores, want) {
						return fmt.Errorf("restores = %v, want %v", api.restores, want)
					}
					if o := api.ordered[0]; o.OperatingSystem != "WindowsServer2025Standard" || o.InstallFlavour != "" || o.Base64InstallText != "" {
						return fmt.Errorf("unexpected order %+v", o)
					}
					return nil
				},
			},
			{
				// A second apply must not restore again.
				Config: goldenVpsConfig("WindowsServer2025Standard", "snap-gold", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(vpsAddr, plancheck.ResourceActionNoop),
				}},
				Check: func(*terraform.State) error {
					api.mu.Lock()
					defer api.mu.Unlock()
					if len(api.restores) != 1 {
						return fmt.Errorf("restores = %v, want exactly one", api.restores)
					}
					return nil
				},
			},
			{
				// Pointing at a newer snapshot needs a new VPS, like any install argument.
				PreConfig:   func() { api.addSnapshot("golden", "snap-gold-2", "windows-golden", "2026-12-10 08:00:00") },
				Config:      goldenVpsConfig("WindowsServer2025Standard", "snap-gold-2", ""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`allow_replace`),
			},
		},
	})
}

func TestVps_sourceSnapshotPlanErrors(t *testing.T) {
	api := newGoldenFakeAPI(t)
	api.mu.Lock()
	api.snapshots["golden"] = append(api.snapshots["golden"], &fakeSnapshot{
		Snapshot: vps.Snapshot{Name: "snap-busy", Description: "windows-golden", OperatingSystem: "WindowsServer2025Standard"},
		pending:  1 << 30,
	})
	api.mu.Unlock()

	cases := []struct {
		name, config, want string
	}{
		{"os mismatch", goldenVpsConfig("ubuntu-24.04", "snap-gold", ""), `contains\s+Windows\s+Server\s+2025\s+Standard,\s+but\s+the\s+VPS\s+would\s+be\s+ordered\s+with\s+ubuntu-24\.04\.\s+Set\s+operating_system\s+=\s+"WindowsServer2025Standard"`},
		{"missing", goldenVpsConfig("WindowsServer2025Standard", "nope", ""), `Source snapshot not found`},
		{"not active", goldenVpsConfig("WindowsServer2025Standard", "snap-busy", ""), `Source snapshot not active`},
		{"install args", goldenVpsConfig("WindowsServer2025Standard", "snap-gold", `  hostname = "web01"
  install_text = "x"`), `hostname, install_text would\s+have no effect`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
				Steps: []resource.TestStep{{
					Config:      tc.config,
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.ordered) != 0 || len(api.restores) != 0 {
		t.Fatalf("a failed plan ordered or restored: %v %v", api.ordered, api.restores)
	}
}

func TestVps_importAdoptsSourceSnapshot(t *testing.T) {
	fastVpsPolling(t)
	fastSnapshotPolling(t)
	api := newGoldenFakeAPI(t)
	api.servers["spinehq-web"] = &vps.Vps{Name: "spinehq-web", ProductName: "vps-bladevps-x1", OperatingSystem: "WindowsServer2025Standard", AvailabilityZone: "ams0"}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{{
			Config: goldenVpsConfig("WindowsServer2025Standard", "snap-gold", "") + `
import {
  to = transip_vps.test
  id = "spinehq-web"
}
`,
			// Update, not replace: the import fills in allow_replace, timeouts and
			// the install-only arguments, source_snapshot among them, in place.
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(vpsAddr, plancheck.ResourceActionUpdate),
			}},
			Check: func(*terraform.State) error {
				api.mu.Lock()
				defer api.mu.Unlock()
				if len(api.ordered) != 0 || len(api.restores) != 0 {
					return fmt.Errorf("import ordered or restored: %v %v", api.ordered, api.restores)
				}
				return nil
			},
		}},
	})
}

func TestVps_sourceSnapshotRestoreFailureTaints(t *testing.T) {
	fastVpsPolling(t)
	fastSnapshotPolling(t)
	api := newGoldenFakeAPI(t)
	api.restoreFails = true

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{
				Config:      goldenVpsConfig("WindowsServer2025Standard", "snap-gold", ""),
				ExpectError: regexp.MustCompile(`Unable to restore the source snapshot`),
			},
			{
				// The ordered VPS is in state and tainted, so the next plan
				// replaces it.
				Config:   goldenVpsConfig("WindowsServer2025Standard", "snap-gold", ""),
				PlanOnly: true, ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(vpsAddr, plancheck.ResourceActionReplace),
				}},
			},
		},
	})
	api.mu.Lock()
	defer api.mu.Unlock()
	if want := []string{"golden/snap-gold->spinehq-vps1"}; !slices.Equal(api.restores, want) {
		t.Fatalf("restores = %v, want one attempt %v", api.restores, want)
	}
}

func TestVps_addingSourceSnapshotLaterNeedsReplace(t *testing.T) {
	fastVpsPolling(t)
	api := newGoldenFakeAPI(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{Config: firewallProvider + `
resource "transip_vps" "test" {
  product_name     = "vps-bladevps-x1"
  operating_system = "WindowsServer2025Standard"
}
`},
			{
				Config:      goldenVpsConfig("WindowsServer2025Standard", "snap-gold", ""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)Changing source_snapshot of VPS.*allow_replace`),
			},
		},
	})
}
