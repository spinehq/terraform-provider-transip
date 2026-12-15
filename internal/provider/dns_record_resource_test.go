// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/transip/gotransip/v6/domain"
)

const dnsAddr = "transip_dns_record.test"

func dnsConfig(attrs string) string {
	return firewallProvider + `
resource "transip_dns_record" "test" {
  domain = "example.com"
` + attrs + `
}
`
}

func (f *fakeAPI) dnsEntries(d string) []domain.DNSEntry {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.dns[d])
}

func TestDNSRecord_lifecycle(t *testing.T) {
	api := newFakeAPI(t)
	other := domain.DNSEntry{Name: "@", Type: "MX", Expire: 3600, Content: "10 mx.example.com."}
	api.dns["example.com"] = []domain.DNSEntry{other}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		CheckDestroy: func(*terraform.State) error {
			if got := api.dnsEntries("example.com"); !slices.Equal(got, []domain.DNSEntry{other}) {
				return fmt.Errorf("destroy touched unrelated entries or left some behind: %+v", got)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: dnsConfig(`
  name    = "www"
  type    = "A"
  content = ["203.0.113.10", "203.0.113.11"]
`),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(dnsAddr, tfjsonpath.New("id"), knownvalue.StringExact("example.com/A/www")),
					statecheck.ExpectKnownValue(dnsAddr, tfjsonpath.New("expire"), knownvalue.Int64Exact(86400)),
				},
			},
			{
				// Swap one address: add before remove.
				PreConfig: func() { api.mu.Lock(); api.calls = nil; api.mu.Unlock() },
				Config: dnsConfig(`
  name    = "www"
  type    = "A"
  content = ["203.0.113.10", "203.0.113.12"]
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(dnsAddr, plancheck.ResourceActionUpdate),
				}},
				Check: func(*terraform.State) error {
					api.mu.Lock()
					defer api.mu.Unlock()
					post := slices.Index(api.calls, "POST /domains/example.com/dns")
					del := slices.Index(api.calls, "DELETE /domains/example.com/dns")
					if post < 0 || del < 0 || post > del {
						return fmt.Errorf("expected add before remove, got %v", api.calls)
					}
					return nil
				},
			},
			{
				// Rename and change TTL in place.
				Config: dnsConfig(`
  name    = "app"
  type    = "A"
  expire  = 300
  content = ["203.0.113.10", "203.0.113.12"]
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(dnsAddr, plancheck.ResourceActionUpdate),
				}},
				Check: func(*terraform.State) error {
					var names []string
					for _, e := range api.dnsEntries("example.com") {
						names = append(names, fmt.Sprintf("%s/%s/%d/%s", e.Name, e.Type, e.Expire, e.Content))
					}
					slices.Sort(names)
					want := []string{"@/MX/3600/10 mx.example.com.", "app/A/300/203.0.113.10", "app/A/300/203.0.113.12"}
					if !slices.Equal(names, want) {
						return fmt.Errorf("got %v, want %v", names, want)
					}
					return nil
				},
			},
			{
				ResourceName:            dnsAddr,
				ImportState:             true,
				ImportStateId:           "example.com/A/app",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts"},
			},
		},
	})
}

func TestDNSRecord_existingEntriesNeedImport(t *testing.T) {
	api := newFakeAPI(t)
	api.dns["example.com"] = []domain.DNSEntry{{Name: "www", Type: "A", Expire: 86400, Content: "198.51.100.1"}}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{{
			Config: dnsConfig(`
  name    = "www"
  type    = "A"
  content = ["203.0.113.10"]
`),
			ExpectError: regexp.MustCompile(`(?s)already has A entries.*example.com/A/www`),
		}},
	})
	if got := api.dnsEntries("example.com"); len(got) != 1 || !strings.HasPrefix(got[0].Content, "198.") {
		t.Fatalf("existing entries were modified: %+v", got)
	}
}

func TestDNSRecord_validation(t *testing.T) {
	api := newFakeAPI(t)
	for name, tc := range map[string]struct{ cfg, want string }{
		"upper case domain": {`domain = "Example.com"`, "lower-case domain"},
		"trailing dot":      {`domain = "example.com."`, "lower-case domain"},
	} {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
				Steps: []resource.TestStep{{
					Config: firewallProvider + `
resource "transip_dns_record" "test" {
  ` + tc.cfg + `
  name    = "www"
  type    = "A"
  content = ["203.0.113.10"]
}
`,
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}

// TestAccDNSRecord manages a TXT record on a real domain. DNS records cost
// nothing, but the demo account does not keep writes, so it needs a real
// account and a domain dedicated to testing.
func TestAccDNSRecord(t *testing.T) {
	d := os.Getenv("TRANSIP_ACC_DNS_DOMAIN")
	if os.Getenv(resource.EnvTfAcc) == "" || d == "" {
		t.Skip("set TF_ACC=1, real TransIP credentials and TRANSIP_ACC_DNS_DOMAIN (a domain dedicated to testing) to run")
	}
	cfg := func(content string) string {
		return fmt.Sprintf(`
resource "transip_dns_record" "test" {
  domain  = %q
  name    = "tf-acc"
  type    = "TXT"
  expire  = 300
  content = [%q]
}
`, d, content)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg("one")},
			{
				Config: cfg("two"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(dnsAddr, plancheck.ResourceActionUpdate),
				}},
			},
			{ResourceName: dnsAddr, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"timeouts"}},
		},
	})
}
