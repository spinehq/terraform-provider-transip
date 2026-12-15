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
)

const domainAddr = "transip_domain.test"

func domainConfig(name, attrs string) string {
	return firewallProvider + fmt.Sprintf(`
resource "transip_domain" "test" {
  name = %q
%s
}
`, name, attrs)
}

func fastDomainPolling(t *testing.T) {
	old := domainPollInterval
	domainPollInterval = time.Millisecond
	t.Cleanup(func() { domainPollInterval = old })
}

func (f *fakeAPI) domainState(name string) (exists bool, cancelled string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.domains[name] != nil, f.domainCancelled[name]
}

func TestDomain_registerUpdateAndKeepOnDestroy(t *testing.T) {
	fastDomainPolling(t)
	api := newFakeAPI(t)
	const name = "spinehq-test.nl"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		CheckDestroy: func(*terraform.State) error {
			exists, cancelled := api.domainState(name)
			if !exists || cancelled != "" {
				return fmt.Errorf("destroy without cancel_on_destroy touched the domain: exists=%v cancelled=%q", exists, cancelled)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: domainConfig(name, `  tags = ["web"]`),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(domainAddr, tfjsonpath.New("id"), knownvalue.StringExact(name)),
					statecheck.ExpectKnownValue(domainAddr, tfjsonpath.New("tags"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("web")})),
					statecheck.ExpectKnownValue(domainAddr, tfjsonpath.New("cancel_on_destroy"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(domainAddr, tfjsonpath.New("renewal_date"), knownvalue.StringExact("2027-12-15")),
					statecheck.ExpectKnownValue(domainAddr, tfjsonpath.New("cancellation_status"), knownvalue.StringExact("")),
				},
				Check: func(*terraform.State) error {
					api.mu.Lock()
					defer api.mu.Unlock()
					if !slices.Equal(api.registered, []string{name}) {
						return fmt.Errorf("want one registration of %s, got %v", name, api.registered)
					}
					return nil
				},
			},
			{
				Config: domainConfig(name, `
  tags               = ["web", "prod"]
  is_transfer_locked = true
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(domainAddr, plancheck.ResourceActionUpdate),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(domainAddr, tfjsonpath.New("is_transfer_locked"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue(domainAddr, tfjsonpath.New("tags"), knownvalue.SetSizeExact(2)),
				},
			},
			{
				// Renaming is a replacement, and replacing keeps the old domain.
				Config: domainConfig("spinehq-other.nl", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(domainAddr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: func(*terraform.State) error {
					if exists, cancelled := api.domainState(name); !exists || cancelled != "" {
						return fmt.Errorf("replacement cancelled the old domain: exists=%v cancelled=%q", exists, cancelled)
					}
					return nil
				},
			},
			{ResourceName: domainAddr, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"timeouts"}},
		},
	})
}

func TestDomain_cancelOnDestroyUsesEndOfTerm(t *testing.T) {
	fastDomainPolling(t)
	api := newFakeAPI(t)
	const name = "spinehq-cancel.nl"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		CheckDestroy: func(*terraform.State) error {
			if _, cancelled := api.domainState(name); cancelled != "end" {
				return fmt.Errorf("want cancellation at end of term, got %q", cancelled)
			}
			return nil
		},
		Steps: []resource.TestStep{{Config: domainConfig(name, `  cancel_on_destroy = true`)}},
	})
}

func TestDomain_importExistingLeavesSettingsAlone(t *testing.T) {
	api := newFakeAPI(t)
	const name = "spinehq.nl"
	api.addDomain(name, "managed-elsewhere")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		CheckDestroy: func(*terraform.State) error {
			if exists, cancelled := api.domainState(name); !exists || cancelled != "" {
				return fmt.Errorf("destroy touched an imported domain: exists=%v cancelled=%q", exists, cancelled)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: domainConfig(name, ""), ResourceName: domainAddr,
				ImportState: true, ImportStateId: name, ImportStatePersist: true,
			},
			{
				Config: domainConfig(name, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(domainAddr, tfjsonpath.New("tags"),
						knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("managed-elsewhere")})),
				},
			},
		},
	})
}

func TestDomain_planRejectsUnavailableNames(t *testing.T) {
	api := newFakeAPI(t)
	api.addDomain("spinehq.nl")
	api.taken["google.com"] = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{Config: domainConfig("spinehq.nl", ""), ExpectError: regexp.MustCompile(`(?s)already in your TransIP account.*terraform import`)},
			{Config: domainConfig("google.com", ""), ExpectError: regexp.MustCompile(`Domain not available`)},
			{Config: domainConfig("Example.com", ""), ExpectError: regexp.MustCompile(`lower-case domain name`)},
		},
	})
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.registered) != 0 {
		t.Fatalf("plan-time errors must not register anything, got %v", api.registered)
	}
}

// TestDomain_renameToTakenFailsAtPlan checks that a new name, which replaces
// the resource and registers that name, is checked before anything changes.
func TestDomain_renameToTakenFailsAtPlan(t *testing.T) {
	fastDomainPolling(t)
	api := newFakeAPI(t)
	api.taken["google.com"] = true
	const name = "spinehq-test.nl"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{Config: domainConfig(name, "")},
			{Config: domainConfig("google.com", ""), ExpectError: regexp.MustCompile(`(?s)Domain not available.*cannot be\s+registered here`)},
			{Config: domainConfig(name, ""), PlanOnly: true},
		},
	})
	api.mu.Lock()
	defer api.mu.Unlock()
	if !slices.Equal(api.registered, []string{name}) {
		t.Fatalf("only the first name may be registered, got %v", api.registered)
	}
}

func TestDomain_removedOutsideTerraform(t *testing.T) {
	fastDomainPolling(t)
	api := newFakeAPI(t)
	const name = "spinehq-gone.nl"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{Config: domainConfig(name, "")},
			{
				PreConfig:          func() { api.mu.Lock(); delete(api.domains, name); api.mu.Unlock() },
				Config:             domainConfig(name, ""),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// TestAccDomain_import adopts an existing domain without registering or
// cancelling anything. Set TRANSIP_ACC_DOMAIN to a domain in the account.
func TestAccDomain_import(t *testing.T) {
	name := os.Getenv("TRANSIP_ACC_DOMAIN")
	if os.Getenv(resource.EnvTfAcc) == "" || name == "" {
		t.Skip("set TF_ACC=1, TransIP credentials and TRANSIP_ACC_DOMAIN (a domain in the account) to run")
	}
	cfg := fmt.Sprintf(`
resource "transip_domain" "test" {
  name = %q
}
`, name)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg, ResourceName: domainAddr, ImportState: true, ImportStateId: name, ImportStatePersist: true},
			{Config: cfg, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
		},
	})
}

// TestAccDomain_register registers a real domain and cancels it at the end
// of its term. Billable: gated by TRANSIP_ACC_BILLABLE.
func TestAccDomain_register(t *testing.T) {
	name := os.Getenv("TRANSIP_ACC_REGISTER_DOMAIN")
	if os.Getenv(resource.EnvTfAcc) == "" || os.Getenv("TRANSIP_ACC_BILLABLE") != "1" || name == "" {
		t.Skip("registers a billable domain: set TF_ACC=1, TRANSIP_ACC_BILLABLE=1, TRANSIP_ACC_REGISTER_DOMAIN and TransIP credentials to run")
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{Config: fmt.Sprintf(`
resource "transip_domain" "test" {
  name              = %q
  cancel_on_destroy = true
}
`, name)}},
	})
}
