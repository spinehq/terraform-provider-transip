// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/transip/gotransip/v6/vps"
)

const snapshotAddr = "transip_vps_snapshot.test"

func snapshotConfig(vpsName, description, extra string) string {
	return firewallProvider + fmt.Sprintf(`
resource "transip_vps_snapshot" "test" {
  vps_name    = %q
  description = %q
%s
}
`, vpsName, description, extra)
}

func fastSnapshotPolling(t *testing.T) {
	old := snapshotPollInterval
	snapshotPollInterval = time.Millisecond
	t.Cleanup(func() { snapshotPollInterval = old })
}

func (f *fakeAPI) snapshotStartVps(vpsName, name string) (bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.snapshots[vpsName] {
		if s.Name == name {
			return s.startVps, true
		}
	}
	return false, false
}

func TestVpsSnapshot_lifecycle(t *testing.T) {
	fastSnapshotPolling(t)
	api := newFakeAPI(t)
	api.servers["golden"] = &vps.Vps{Name: "golden", ProductName: "vps-bladevps-x1"}
	// An older snapshot with the same description must not be mistaken
	// for the new one.
	api.addSnapshot("golden", "old1", "windows-golden", "2026-01-01 08:00:00")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		CheckDestroy: func(*terraform.State) error {
			if names := api.snapshotNames("golden"); !slices.Equal(names, []string{"old1"}) {
				return fmt.Errorf("destroy should leave only the unmanaged snapshot, got %v", names)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: snapshotConfig("golden", "windows-golden", "  start_vps = false"),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(snapshotAddr, tfjsonpath.New("id"), knownvalue.StringExact("golden/snap1")),
					statecheck.ExpectKnownValue(snapshotAddr, tfjsonpath.New("name"), knownvalue.StringExact("snap1")),
					statecheck.ExpectKnownValue(snapshotAddr, tfjsonpath.New("status"), knownvalue.StringExact("active")),
					statecheck.ExpectKnownValue(snapshotAddr, tfjsonpath.New("operating_system"), knownvalue.StringExact("WindowsServer2025Standard")),
				},
				Check: func(*terraform.State) error {
					start, ok := api.snapshotStartVps("golden", "snap1")
					if !ok || start {
						return fmt.Errorf("snapshot should be created with shouldStartVps=false, found=%v start=%v", ok, start)
					}
					return nil
				},
			},
			{
				// start_vps only matters at creation: no replacement.
				Config: snapshotConfig("golden", "windows-golden", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(snapshotAddr, plancheck.ResourceActionUpdate),
				}},
			},
			{ResourceName: snapshotAddr, ImportState: true, ImportStateVerify: true},
			{
				Config: snapshotConfig("golden", "windows-golden-v2", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(snapshotAddr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: func(*terraform.State) error {
					if names := api.snapshotNames("golden"); !slices.Equal(names, []string{"old1", "snap2"}) {
						return fmt.Errorf("replace should remove snap1 and add snap2, got %v", names)
					}
					return nil
				},
			},
		},
	})
}

func TestVpsSnapshot_removedOutsideTerraform(t *testing.T) {
	fastSnapshotPolling(t)
	api := newFakeAPI(t)
	api.servers["golden"] = &vps.Vps{Name: "golden"}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{Config: snapshotConfig("golden", "base", "")},
			{
				PreConfig: func() { api.mu.Lock(); clear(api.snapshots); api.mu.Unlock() },
				Config:    snapshotConfig("golden", "base", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(snapshotAddr, plancheck.ResourceActionCreate),
				}},
			},
		},
	})
}

func TestVpsSnapshot_errors(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{Config: snapshotConfig("missing", "base", ""), ExpectError: regexp.MustCompile(`(?s)Unable to list snapshots.*not found`)},
			{
				Config:        snapshotConfig("missing", "base", ""),
				ResourceName:  snapshotAddr,
				ImportState:   true,
				ImportStateId: "no-slash",
				ExpectError:   regexp.MustCompile(`Invalid snapshot ID`),
			},
		},
	})
}

func TestVpsSnapshotsDataSource(t *testing.T) {
	api := newFakeAPI(t)
	api.servers["golden"] = &vps.Vps{Name: "golden"}
	api.addSnapshot("golden", "b", "windows-golden", "2026-03-01 08:00:00")
	api.addSnapshot("golden", "a", "other", "2026-02-01 08:00:00")
	api.addSnapshot("golden", "c", "windows-golden", "2026-01-01 08:00:00")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{{
			Config: firewallProvider + `
data "transip_vps_snapshots" "all" {
  vps_name = "golden"
}
data "transip_vps_snapshots" "golden" {
  vps_name    = "golden"
  description = "windows-golden"
}
`,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("data.transip_vps_snapshots.all", tfjsonpath.New("names"), strs("c", "a", "b")),
				statecheck.ExpectKnownValue("data.transip_vps_snapshots.golden", tfjsonpath.New("names"), strs("c", "b")),
				statecheck.ExpectKnownValue("data.transip_vps_snapshots.golden", tfjsonpath.New("id"), knownvalue.StringExact("golden/windows-golden")),
				statecheck.ExpectKnownValue("data.transip_vps_snapshots.golden",
					tfjsonpath.New("snapshots").AtSliceIndex(1).AtMapKey("status"), knownvalue.StringExact("active")),
			},
		}},
	})
}

// TestAccVpsSnapshot snapshots a real VPS and removes the snapshot again.
// The demo account has no VPS, and taking a snapshot stops the VPS for a
// while, so it only runs with TRANSIP_ACC_SNAPSHOT_VPS set to a VPS you can
// spare, and real credentials.
func TestAccVpsSnapshot(t *testing.T) {
	vpsName := os.Getenv("TRANSIP_ACC_SNAPSHOT_VPS")
	if os.Getenv(resource.EnvTfAcc) == "" || vpsName == "" {
		t.Skip("set TF_ACC=1, TRANSIP_ACC_SNAPSHOT_VPS and real TransIP credentials to run (it stops that VPS while the snapshot is made)")
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "transip_vps_snapshot" "test" {
  vps_name    = %q
  description = "terraform-provider-transip acceptance test"
}
`, vpsName),
				Check: resource.TestCheckResourceAttr(snapshotAddr, "status", "active"),
			},
			{ResourceName: snapshotAddr, ImportState: true, ImportStateVerify: true},
		},
	})
}

// TestVpsSnapshot_slowSnapshotIsNotTainted checks that a snapshot still
// being made when the create timeout ends stays in state, untainted, so the
// next apply doesn't replace it and stop the VPS again.
func TestVpsSnapshot_slowSnapshotIsNotTainted(t *testing.T) {
	fastSnapshotPolling(t)
	api := newFakeAPI(t)
	api.servers["golden"] = &vps.Vps{Name: "golden"}
	api.pollsToRun = 1 << 30
	cfg := snapshotConfig("golden", "base", `  timeouts = { create = "1s" }`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{
				Config: cfg,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(snapshotAddr, tfjsonpath.New("status"), knownvalue.StringExact("creating")),
				},
			},
			{Config: cfg, PlanOnly: true},
		},
	})
}
