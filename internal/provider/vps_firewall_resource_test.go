// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"os"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

const firewallProvider = `
provider "transip" {
  demo = true
}
`

func firewallConfig(body string) string {
	return firewallProvider + `
resource "transip_vps_firewall" "test" {
  vps_name = "web-1"
` + body + `
}
`
}

func TestVpsFirewall_inPlaceLifecycle(t *testing.T) {
	api := newFakeAPI(t, "web-1")
	const addr = "transip_vps_firewall.test"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		CheckDestroy: func(*terraform.State) error {
			fw := api.firewall("web-1")
			if fw.IsEnabled || len(fw.RuleSet) != 0 {
				return fmt.Errorf("expected firewall disabled and empty after destroy, got %+v", fw)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: firewallConfig(`
  inbound_rule {
    description = "SSH"
    port        = "22"
    whitelist   = ["203.0.113.10/32"]
  }
  inbound_rule {
    description = "HTTPS"
    port        = "443"
  }
`),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("id"), knownvalue.StringExact("web-1")),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("is_enabled"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("inbound_rule"), knownvalue.SetSizeExact(2)),
				},
				Check: func(*terraform.State) error {
					fw := api.firewall("web-1")
					if !fw.IsEnabled || len(fw.RuleSet) != 2 {
						return fmt.Errorf("unexpected API firewall %+v", fw)
					}
					return nil
				},
			},
			{
				// Change a rule, add a port range, and disable the firewall:
				// all of it must be one in-place update.
				Config: firewallConfig(`
  is_enabled = false
  inbound_rule {
    description = "SSH"
    port        = "22"
    whitelist   = ["203.0.113.0/24", "2001:db8::/48"]
  }
  inbound_rule {
    description = "Game"
    protocol    = "tcp_udp"
    port        = "27015-27030"
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: func(*terraform.State) error {
					fw := api.firewall("web-1")
					if fw.IsEnabled {
						return fmt.Errorf("expected firewall disabled")
					}
					for _, r := range fw.RuleSet {
						if r.Description == "Game" && (r.StartPort != 27015 || r.EndPort != 27030 || r.Protocol != "tcp_udp") {
							return fmt.Errorf("unexpected Game rule %+v", r)
						}
					}
					return nil
				},
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     "web-1",
				ImportStateVerify: true,
				// Timeouts are configuration only and never read from the API.
				ImportStateVerifyIgnore: []string{"timeouts"},
			},
		},
	})

	if n := api.countCalls("DELETE"); n != 0 {
		t.Fatalf("firewall must never be deleted through the API, saw %d DELETE calls", n)
	}
}

func TestVpsFirewall_retriesWhileActionRunning(t *testing.T) {
	api := newFakeAPI(t, "web-1")
	api.failNext = 2
	api.failStatus = 406
	api.failMessage = "VPS 'web-1' has an action running, no modification is allowed"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{
				Config: firewallConfig(`
  inbound_rule {
    description = "SSH"
    port        = "22"
  }
`),
				Check: func(*terraform.State) error {
					if api.failedAttempts != 2 {
						return fmt.Errorf("expected 2 failed attempts before success, got %d", api.failedAttempts)
					}
					if !api.firewall("web-1").IsEnabled {
						return fmt.Errorf("firewall was not applied after retries")
					}
					return nil
				},
			},
		},
	})
}

func TestVpsFirewall_vpsGone(t *testing.T) {
	api := newFakeAPI(t, "web-1")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{
				Config: firewallConfig(`
  inbound_rule {
    description = "SSH"
    port        = "22"
  }
`),
			},
			{
				PreConfig: func() {
					api.mu.Lock()
					delete(api.vpss, "web-1")
					api.mu.Unlock()
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: func(s *terraform.State) error {
					if _, ok := s.RootModule().Resources["transip_vps_firewall.test"]; ok {
						return fmt.Errorf("firewall of a deleted VPS is still in state")
					}
					return nil
				},
			},
		},
	})
}

func TestVpsFirewall_validation(t *testing.T) {
	api := newFakeAPI(t, "web-1")
	cases := map[string]struct {
		rule string
		want string
	}{
		"host bits set": {
			`inbound_rule {
    description = "x"
    port        = "22"
    whitelist   = ["203.0.113.10/24"]
  }`, `Write "203.0.113.10/24" as "203.0.113.0/24"`,
		},
		"not a cidr": {
			`inbound_rule {
    description = "x"
    port        = "22"
    whitelist   = ["203.0.113.10"]
  }`, `is not a CIDR range`,
		},
		"port out of range": {
			`inbound_rule {
    description = "x"
    port        = "70000"
  }`, `between 1 and 65535`,
		},
		"reversed range": {
			`inbound_rule {
    description = "x"
    port        = "90-80"
  }`, `between 1 and 65535`,
		},
		"non canonical range": {
			`inbound_rule {
    description = "x"
    port        = "22-22"
  }`, `Write port "22-22" as "22"`,
		},
		"bad protocol": {
			`inbound_rule {
    description = "x"
    port        = "22"
    protocol    = "icmp"
  }`, `value must be one of`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
				Steps: []resource.TestStep{
					{
						Config:      firewallConfig(tc.rule),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(regexp.QuoteMeta(tc.want)),
					},
				},
			})
		})
	}
	if n := api.countCalls("PUT"); n != 0 {
		t.Fatalf("invalid configuration reached the API: %d PUT calls", n)
	}
}

// TestAccVpsFirewall changes the firewall of a real VPS. It is not billable
// but it IS disruptive: run it only against a VPS dedicated to testing.
// The TransIP demo account has no VPS, so it needs your own credentials and
// TRANSIP_ACC_FIREWALL_VPS_NAME.
func TestAccVpsFirewall(t *testing.T) {
	name := os.Getenv("TRANSIP_ACC_FIREWALL_VPS_NAME")
	if os.Getenv(resource.EnvTfAcc) == "" || name == "" {
		t.Skip("set TF_ACC=1, TransIP credentials and TRANSIP_ACC_FIREWALL_VPS_NAME (a VPS dedicated to testing) to run")
	}
	cfg := func(port string) string {
		return fmt.Sprintf(`
resource "transip_vps_firewall" "test" {
  vps_name = %q
  inbound_rule {
    description = "SSH"
    port        = "22"
  }
  inbound_rule {
    description = "acc"
    port        = %q
  }
}
`, name, port)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg("8080")},
			{
				Config: cfg("8081"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("transip_vps_firewall.test", plancheck.ResourceActionUpdate),
					},
				},
			},
			{
				ResourceName:            "transip_vps_firewall.test",
				ImportState:             true,
				ImportStateId:           name,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts"},
			},
		},
	})
}

func TestVpsFirewall_emptyWhitelistRejected(t *testing.T) {
	api := newFakeAPI(t, "web-1")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{{
			Config: firewallConfig(`
  inbound_rule {
    description = "x"
    port        = "22"
    whitelist   = []
  }
`),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`at least 1`),
		}},
	})
}
