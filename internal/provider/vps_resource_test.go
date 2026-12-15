// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func fastVpsPolling(t *testing.T) {
	old := vpsPollInterval
	vpsPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { vpsPollInterval = old })
}

func vpsConfig(attrs string) string {
	return firewallProvider + `
resource "transip_vps" "test" {
  operating_system = "ubuntu-24.04"
` + attrs + `
}
`
}

const vpsAddr = "transip_vps.test"

func TestVps_lifecycle(t *testing.T) {
	fastVpsPolling(t)
	api := newFakeAPI(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		CheckDestroy: func(*terraform.State) error {
			api.mu.Lock()
			defer api.mu.Unlock()
			if api.cancelled["spinehq-vps1"] != "end" {
				return fmt.Errorf("expected cancellation at end of contract, got %v", api.cancelled)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: vpsConfig(`
  product_name      = "vps-bladevps-x1"
  description       = "web"
  tags              = ["web", "prod"]
  install_text      = "#cloud-config"
  install_flavour   = "cloudinit"
  cancellation_time = "end"
`),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(vpsAddr, tfjsonpath.New("id"), knownvalue.StringExact("spinehq-vps1")),
					statecheck.ExpectKnownValue(vpsAddr, tfjsonpath.New("status"), knownvalue.StringExact("running")),
					statecheck.ExpectKnownValue(vpsAddr, tfjsonpath.New("description"), knownvalue.StringExact("web")),
					statecheck.ExpectKnownValue(vpsAddr, tfjsonpath.New("availability_zone"), knownvalue.StringExact("ams0")),
					statecheck.ExpectKnownValue(vpsAddr, tfjsonpath.New("ipv4_addresses"), knownvalue.ListSizeExact(1)),
				},
				Check: func(*terraform.State) error {
					api.mu.Lock()
					o := api.ordered[0]
					api.mu.Unlock()
					if !strings.HasPrefix(o.Description, "tf-") || o.Base64InstallText != "I2Nsb3VkLWNvbmZpZw==" || o.InstallFlavour != "cloudinit" {
						return fmt.Errorf("unexpected order %+v", o)
					}
					return nil
				},
			},
			{
				// Description, tags and lock change in place.
				Config: vpsConfig(`
  product_name       = "vps-bladevps-x1"
  description        = "web-renamed"
  tags               = ["web"]
  is_customer_locked = true
  install_text       = "#cloud-config"
  install_flavour    = "cloudinit"
  cancellation_time  = "end"
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(vpsAddr, plancheck.ResourceActionUpdate),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(vpsAddr, tfjsonpath.New("tags"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("web")})),
					statecheck.ExpectKnownValue(vpsAddr, tfjsonpath.New("is_customer_locked"), knownvalue.Bool(true)),
				},
			},
			{
				// Upgrade in place, unlocking first.
				Config: vpsConfig(`
  product_name       = "vps-bladevps-x4"
  description        = "web-renamed"
  tags               = ["web"]
  is_customer_locked = false
  install_text       = "#cloud-config"
  install_flavour    = "cloudinit"
  cancellation_time  = "end"
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(vpsAddr, plancheck.ResourceActionUpdate),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(vpsAddr, tfjsonpath.New("product_name"), knownvalue.StringExact("vps-bladevps-x4")),
					statecheck.ExpectKnownValue(vpsAddr, tfjsonpath.New("cpus"), knownvalue.Int64Exact(2)),
					statecheck.ExpectKnownValue(vpsAddr, tfjsonpath.New("status"), knownvalue.StringExact("running")),
				},
			},
			{
				// Downgrade: plan-time error, nothing applied.
				Config: vpsConfig(`
  product_name      = "vps-bladevps-x1"
  description       = "web-renamed"
  tags              = ["web"]
  install_text      = "#cloud-config"
  install_flavour   = "cloudinit"
  cancellation_time = "end"
`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)VPS product change not possible.*Downgrades are not\s+possible`),
			},
			{
				// OS change without opt-in: plan-time error.
				Config: firewallProvider + `
resource "transip_vps" "test" {
  operating_system  = "debian-13"
  product_name      = "vps-bladevps-x4"
  description       = "web-renamed"
  tags              = ["web"]
  install_text      = "#cloud-config"
  install_flavour   = "cloudinit"
  cancellation_time = "end"
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)VPS replacement not allowed.*operating_system`),
			},
			{
				ResourceName:      vpsAddr,
				ImportState:       true,
				ImportStateId:     "spinehq-vps1",
				ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{
					"timeouts", "install_text", "install_flavour", "cancellation_time", "status", "is_locked",
				},
			},
		},
	})

	if n := api.countCalls("POST /vps/spinehq-vps1/upgrades"); n != 1 {
		t.Fatalf("expected exactly one upgrade call, got %d", n)
	}
}

func TestVps_osChangeWithOptInReplaces(t *testing.T) {
	fastVpsPolling(t)
	api := newFakeAPI(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{Config: vpsConfig(`
  product_name  = "vps-bladevps-x1"
  allow_replace = true
`)},
			{
				Config: firewallProvider + `
resource "transip_vps" "test" {
  operating_system = "debian-13"
  product_name     = "vps-bladevps-x1"
  allow_replace    = true
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(vpsAddr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(vpsAddr, tfjsonpath.New("id"), knownvalue.StringExact("spinehq-vps2")),
					statecheck.ExpectKnownValue(vpsAddr, tfjsonpath.New("operating_system"), knownvalue.StringExact("debian-13")),
				},
			},
		},
	})
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.cancelled["spinehq-vps1"] != "immediately" {
		t.Fatalf("expected the old VPS to be cancelled immediately, got %v", api.cancelled)
	}
}

func TestVps_unknownProductFailsAtPlan(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{{
			Config:      vpsConfig(`product_name = "vps-bladevps-x999"`),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`Unknown VPS product`),
		}},
	})
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.ordered) != 0 {
		t.Fatal("an order was placed for an unknown product")
	}
}

func TestVps_goneIsRemovedFromState(t *testing.T) {
	fastVpsPolling(t)
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{Config: vpsConfig(`product_name = "vps-bladevps-x1"`)},
			{
				PreConfig: func() {
					api.mu.Lock()
					delete(api.servers, "spinehq-vps1")
					api.mu.Unlock()
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: func(s *terraform.State) error {
					if _, ok := s.RootModule().Resources[vpsAddr]; ok {
						return fmt.Errorf("%s is still in state after the VPS disappeared", vpsAddr)
					}
					return nil
				},
			},
		},
	})
}

// TestAccVps orders a real, billable VPS. It runs only with TF_ACC=1,
// TRANSIP_ACC_BILLABLE=1 and your own credentials. Never run it casually.
func TestAccVps(t *testing.T) {
	if os.Getenv(resource.EnvTfAcc) == "" || os.Getenv("TRANSIP_ACC_BILLABLE") != "1" {
		t.Skip("orders a billable VPS: set TF_ACC=1, TRANSIP_ACC_BILLABLE=1 and TransIP credentials to run")
	}
	product := os.Getenv("TRANSIP_ACC_VPS_PRODUCT")
	if product == "" {
		product = "vps-bladevps-x1"
	}
	cfg := func(desc string) string {
		return fmt.Sprintf(`
resource "transip_vps" "test" {
  product_name     = %q
  operating_system = "ubuntu-24.04"
  description      = %q
}
`, product, desc)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg("tf-acc")},
			{
				Config: cfg("tf-acc-renamed"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(vpsAddr, plancheck.ResourceActionUpdate),
				}},
			},
			{
				ResourceName: vpsAddr, ImportState: true, ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{"timeouts", "status", "is_locked"},
			},
		},
	})
}
