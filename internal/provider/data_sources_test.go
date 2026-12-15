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
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/transip/gotransip/v6/vps"
)

func strs(v ...string) knownvalue.Check {
	checks := make([]knownvalue.Check, len(v))
	for i, s := range v {
		checks[i] = knownvalue.StringExact(s)
	}
	return knownvalue.ListExact(checks)
}

func TestCatalogDataSources(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{{
			Config:      firewallProvider + `data "transip_products" "x" { category = "kubernetes" }`,
			ExpectError: regexp.MustCompile(`value must be one of`),
		}, {
			Config: firewallProvider + `
data "transip_products" "all" {}
data "transip_products" "vps" {
  category = "vps"
}
data "transip_availability_zones" "all" {}
`,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("data.transip_products.vps", tfjsonpath.New("names"),
					strs("vps-bladevps-x1", "vps-bladevps-x2", "vps-bladevps-x4")),
				statecheck.ExpectKnownValue("data.transip_products.vps", tfjsonpath.New("products").AtSliceIndex(0).AtMapKey("recurring_price"),
					knownvalue.Int64Exact(1000)),
				statecheck.ExpectKnownValue("data.transip_products.all", tfjsonpath.New("products"), knownvalue.ListSizeExact(4)),
				statecheck.ExpectKnownValue("data.transip_products.all", tfjsonpath.New("products").AtSliceIndex(3).AtMapKey("category"),
					knownvalue.StringExact("vps_addon")),
				statecheck.ExpectKnownValue("data.transip_availability_zones.all", tfjsonpath.New("names"), strs("ams0", "rtm0")),
				statecheck.ExpectKnownValue("data.transip_availability_zones.all", tfjsonpath.New("default"), knownvalue.StringExact("ams0")),
			},
		}},
	})
}

func TestVPSListDataSource(t *testing.T) {
	api := newFakeAPI(t)
	api.servers["web-2"] = &vps.Vps{Name: "web-2", ProductName: "vps-bladevps-x1", Tags: []string{"web", "prod"}}
	api.servers["web-1"] = &vps.Vps{Name: "web-1", ProductName: "vps-bladevps-x2", Tags: []string{"web"}}
	api.servers["db-1"] = &vps.Vps{Name: "db-1", ProductName: "vps-bladevps-x4"}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{{
			Config: firewallProvider + `
data "transip_vps_list" "all" {}
data "transip_vps_list" "web" {
  tags = ["web"]
}
`,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("data.transip_vps_list.all", tfjsonpath.New("names"), strs("db-1", "web-1", "web-2")),
				statecheck.ExpectKnownValue("data.transip_vps_list.all", tfjsonpath.New("items").AtSliceIndex(0).AtMapKey("tags"), strs()),
				statecheck.ExpectKnownValue("data.transip_vps_list.web", tfjsonpath.New("names"), strs("web-1", "web-2")),
				statecheck.ExpectKnownValue("data.transip_vps_list.web", tfjsonpath.New("items").AtSliceIndex(1).AtMapKey("product_name"),
					knownvalue.StringExact("vps-bladevps-x1")),
				statecheck.ExpectKnownValue("data.transip_vps_list.web", tfjsonpath.New("id"), knownvalue.StringExact("tags:web")),
			},
		}},
	})
}

func TestDomainDataSources(t *testing.T) {
	api := newFakeAPI(t)
	api.addDomain("spinehq.nl", "prod")
	api.addDomain("example.com")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{{
			Config: firewallProvider + `
data "transip_domains" "all" {}
data "transip_domains" "prod" {
  tags = ["prod"]
}
data "transip_domain" "test" {
  name = "spinehq.nl"
}
`,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("data.transip_domains.all", tfjsonpath.New("domains"), strs("example.com", "spinehq.nl")),
				statecheck.ExpectKnownValue("data.transip_domains.prod", tfjsonpath.New("domains"), strs("spinehq.nl")),
				statecheck.ExpectKnownValue("data.transip_domain.test", tfjsonpath.New("tags"), strs("prod")),
				statecheck.ExpectKnownValue("data.transip_domain.test", tfjsonpath.New("registration_date"), knownvalue.StringExact("2026-12-15")),
				statecheck.ExpectKnownValue("data.transip_domain.test", tfjsonpath.New("authcode"), knownvalue.StringExact("AUTH-spinehq.nl")),
				statecheck.ExpectKnownValue("data.transip_domain.test", tfjsonpath.New("nameservers"), knownvalue.ListExact([]knownvalue.Check{
					knownvalue.ObjectExact(map[string]knownvalue.Check{
						"hostname": knownvalue.StringExact("ns0.transip.net"), "ipv4": knownvalue.StringExact(""), "ipv6": knownvalue.StringExact(""),
					}),
					knownvalue.ObjectExact(map[string]knownvalue.Check{
						"hostname": knownvalue.StringExact("ns1.spinehq.nl"), "ipv4": knownvalue.StringExact("192.0.2.53"),
						"ipv6": knownvalue.StringExact("2001:db8::53"),
					}),
				})),
			},
		}, {
			Config:      firewallProvider + `data "transip_domain" "x" { name = "missing.nl" }`,
			ExpectError: regexp.MustCompile(`Unable to read domain`),
		}},
	})
}

func TestSSHKeyDataSource(t *testing.T) {
	api := newFakeAPI(t)
	for i, k := range []struct{ desc, key string }{{"laptop", testKeyA}, {"ci", testKeyB}, {"ci", testKeyA + "-2"}} {
		id := int64(200 + i)
		api.sshKeys[id] = map[string]any{"id": id, "key": k.key, "description": k.desc, "creationDate": "2026-12-15 12:00:00",
			"fingerprint": fmt.Sprintf("aa:%02d", i)}
	}
	cfg := func(body string) string {
		return firewallProvider + "data \"transip_sshkey\" \"test\" {\n" + body + "\n}\n"
	}
	addr := "data.transip_sshkey.test"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{Config: cfg(``), ExpectError: regexp.MustCompile(`At least one of these attributes must be configured`)},
			{
				Config: cfg(`description = "laptop"`),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("id"), knownvalue.StringExact("200")),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("key"), knownvalue.StringExact(testKeyA)),
				},
			},
			{
				// The key as file() returns it, with a newline, still matches.
				Config: cfg(fmt.Sprintf("key = %q", testKeyB+"\n")),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("id"), knownvalue.StringExact("201")),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("creation_date"), knownvalue.StringExact("2026-12-15 12:00:00")),
				},
			},
			{
				Config: cfg(`md5_fingerprint = "AA:02"`),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("id"), knownvalue.StringExact("202")),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("md5_fingerprint"), knownvalue.StringExact("AA:02")),
				},
			},
			{Config: cfg(`description = "ci"`), ExpectError: regexp.MustCompile(`SSH keys 201, 202 all match`)},
			{Config: cfg(`description = "nope"`), ExpectError: regexp.MustCompile(`No matching SSH key`)},
		},
	})
}

// TestAccCatalogDataSources reads products, zones and lists from the demo
// account. Nothing is written.
func TestAccCatalogDataSources(t *testing.T) {
	if os.Getenv(resource.EnvTfAcc) == "" {
		t.Skipf("set %s=1 to run acceptance tests", resource.EnvTfAcc)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `
provider "transip" {
  demo = true
}
data "transip_products" "vps" {
  category = "vps"
}
data "transip_availability_zones" "all" {}
data "transip_vps_list" "all" {}
data "transip_domains" "all" {}
data "transip_domain" "first" {
  count = length(data.transip_domains.all.domains) > 0 ? 1 : 0
  name  = data.transip_domains.all.domains[0]
}
`,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttrWith("data.transip_products.vps", "names.#", nonZero),
				resource.TestCheckResourceAttrWith("data.transip_availability_zones.all", "names.#", nonZero),
				resource.TestCheckResourceAttrSet("data.transip_availability_zones.all", "default"),
				resource.TestCheckResourceAttrSet("data.transip_vps_list.all", "names.#"),
			),
		}},
	})
}

func nonZero(v string) error {
	if v == "" || v == "0" {
		return fmt.Errorf("want a non-empty list, got %q items", v)
	}
	return nil
}
