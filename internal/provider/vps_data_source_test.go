// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/transip/gotransip/v6/ipaddress"
	"github.com/transip/gotransip/v6/vps"

	"github.com/spinehq/terraform-provider-transip/internal/client"
)

func TestSplitIPs(t *testing.T) {
	ips := []ipaddress.IPAddress{
		{Address: net.ParseIP("37.97.254.1")},
		{Address: net.ParseIP("2a01:7c8:3:1337::1")},
		{Address: nil},
		{Address: net.ParseIP("149.210.192.1")},
	}
	v4, v6 := splitIPs(ips)
	if want := []string{"37.97.254.1", "149.210.192.1"}; !reflect.DeepEqual(v4, want) {
		t.Errorf("v4 = %v, want %v", v4, want)
	}
	if want := []string{"2a01:7c8:3:1337::1"}; !reflect.DeepEqual(v6, want) {
		t.Errorf("v6 = %v, want %v", v6, want)
	}
}

const fakeVps = `{"vps":{
  "name":"example-vps","uuid":"bfa08ad9-6c12-4e03-95dd-a888b97ffe49","description":"web",
  "productName":"vps-bladevps-x1","operatingSystem":"ubuntu-24.04","diskSize":157286400,
  "memorySize":4194304,"cpus":2,"status":"running","ipAddress":"37.97.254.6",
  "macAddress":"52:54:00:3b:52:65","currentSnapshots":1,"maxSnapshots":10,"isLocked":false,
  "isBlocked":false,"isCustomerLocked":false,"availabilityZone":"ams0","tags":["web","prod"]}}`

const fakeIPs = `{"ipAddresses":[
  {"address":"37.97.254.6","subnetMask":"255.255.255.0","gateway":"37.97.254.1","reverseDns":"example.com"},
  {"address":"2a01:7c8:3:1337::6","subnetMask":"/48","gateway":"2a01:7c8:3:1337::1","reverseDns":"example.com"}]}`

// TestVpsDataSource_fakeAPI exercises the full provider and data source
// wiring against a local fake of the TransIP API. It needs a Terraform CLI
// but no network access to TransIP.
func TestVpsDataSource_fakeAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/vps/example-vps":
			_, _ = w.Write([]byte(fakeVps))
		case "/vps/example-vps/ip-addresses":
			_, _ = w.Write([]byte(fakeIPs))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"VPS with name 'missing' not found"}`))
		}
	}))
	defer srv.Close()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(srv.URL),
		Steps: []resource.TestStep{
			{
				Config: `
provider "transip" {
  demo = true
}

data "transip_vps" "test" {
  name = "example-vps"
}
`,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("data.transip_vps.test", tfjsonpath.New("id"), knownvalue.StringExact("example-vps")),
					statecheck.ExpectKnownValue("data.transip_vps.test", tfjsonpath.New("product_name"), knownvalue.StringExact("vps-bladevps-x1")),
					statecheck.ExpectKnownValue("data.transip_vps.test", tfjsonpath.New("cpus"), knownvalue.Int64Exact(2)),
					statecheck.ExpectKnownValue("data.transip_vps.test", tfjsonpath.New("status"), knownvalue.StringExact("running")),
					statecheck.ExpectKnownValue("data.transip_vps.test", tfjsonpath.New("tags"),
						knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("web"), knownvalue.StringExact("prod")})),
					statecheck.ExpectKnownValue("data.transip_vps.test", tfjsonpath.New("ipv4_addresses"),
						knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("37.97.254.6")})),
					statecheck.ExpectKnownValue("data.transip_vps.test", tfjsonpath.New("ipv6_addresses"),
						knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("2a01:7c8:3:1337::6")})),
				},
			},
		},
	})
}

// demoVpsName returns TRANSIP_ACC_VPS_NAME, or else the first VPS in the
// TransIP demo account. As of December 2026 the demo account has no VPS, so
// without TRANSIP_ACC_VPS_NAME this test skips; demoNotFound covers the API.
func demoVpsName(t *testing.T) string {
	t.Helper()
	if name := os.Getenv("TRANSIP_ACC_VPS_NAME"); name != "" {
		return name
	}
	c, err := client.New(client.Config{Demo: true})
	if err != nil {
		t.Fatal(err)
	}
	all, err := (&vps.Repository{Client: c}).GetAll()
	if err != nil {
		t.Fatalf("listing demo VPSs: %v", err)
	}
	if len(all) == 0 {
		t.Skip("TransIP demo account has no VPS")
	}
	return all[0].Name
}

func TestAccVpsDataSource_demo(t *testing.T) {
	if os.Getenv(resource.EnvTfAcc) == "" {
		t.Skipf("set %s=1 to run acceptance tests", resource.EnvTfAcc)
	}
	name := demoVpsName(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
provider "transip" {
  demo = true
}

data "transip_vps" "test" {
  name = "` + name + `"
}
`,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("data.transip_vps.test", tfjsonpath.New("id"), knownvalue.StringExact(name)),
					statecheck.ExpectKnownValue("data.transip_vps.test", tfjsonpath.New("uuid"), knownvalue.NotNull()),
					statecheck.ExpectKnownValue("data.transip_vps.test", tfjsonpath.New("product_name"), knownvalue.NotNull()),
				},
			},
		},
	})
}

func TestVpsDataSource_notFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"VPS with name 'missing' not found"}`))
	}))
	defer srv.Close()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(srv.URL),
		Steps: []resource.TestStep{
			{
				Config: `
provider "transip" {
  demo = true
}

data "transip_vps" "test" {
  name = "missing"
}
`,
				ExpectError: regexp.MustCompile(`VPS with name 'missing' not found`),
			},
		},
	})
}

// TestAccVpsDataSource_demoNotFound always runs against the real API: the
// demo account has no VPS, so this is what proves authentication and the
// request path work end to end.
func TestAccVpsDataSource_demoNotFound(t *testing.T) {
	if os.Getenv(resource.EnvTfAcc) == "" {
		t.Skipf("set %s=1 to run acceptance tests", resource.EnvTfAcc)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
provider "transip" {
  demo = true
}

data "transip_vps" "test" {
  name = "spinehq-acc-does-not-exist"
}
`,
				ExpectError: regexp.MustCompile(`(?i)Unable to read VPS(.|\n)*not found`),
			},
		},
	})
}
