// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// TestAccVps_sourceSnapshot is the golden-image flow against the real API:
// order a source VPS, snapshot it, order a second VPS from that snapshot,
// then destroy everything (both VPSes are cancelled immediately).
//
// Billable: it orders two VPSes. It runs only with TF_ACC=1,
// TRANSIP_ACC_BILLABLE=1 and real credentials. TRANSIP_ACC_VPS_PRODUCT
// picks the product (default vps-bladevps-x1) and TRANSIP_ACC_VPS_OS the
// operating system (default ubuntu-24.04, which needs no license).
func TestAccVps_sourceSnapshot(t *testing.T) {
	if os.Getenv(resource.EnvTfAcc) == "" || os.Getenv("TRANSIP_ACC_BILLABLE") != "1" {
		t.Skip("orders two billable VPSes: set TF_ACC=1, TRANSIP_ACC_BILLABLE=1 and TransIP credentials to run")
	}
	product := os.Getenv("TRANSIP_ACC_VPS_PRODUCT")
	if product == "" {
		product = "vps-bladevps-x1"
	}
	osName := os.Getenv("TRANSIP_ACC_VPS_OS")
	if osName == "" {
		osName = "ubuntu-24.04"
	}

	cfg := fmt.Sprintf(`
resource "transip_vps" "source" {
  product_name     = %[1]q
  operating_system = %[2]q
  description      = "tf-acc-golden"
}

resource "transip_vps_snapshot" "golden" {
  vps_name    = transip_vps.source.name
  description = "tf-acc-golden"
}

resource "transip_vps" "copy" {
  product_name     = %[1]q
  operating_system = %[2]q
  description      = "tf-acc-copy"

  source_snapshot = {
    vps_name      = transip_vps_snapshot.golden.vps_name
    snapshot_name = transip_vps_snapshot.golden.name
  }
}
`, product, osName)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("transip_vps_snapshot.golden", tfjsonpath.New("status"), knownvalue.StringExact("active")),
					statecheck.ExpectKnownValue("transip_vps.copy", tfjsonpath.New("status"), knownvalue.StringExact("running")),
					statecheck.ExpectKnownValue("transip_vps.copy", tfjsonpath.New("is_locked"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue("transip_vps.copy", tfjsonpath.New("operating_system"), knownvalue.StringExact(osName)),
				},
			},
			{
				// The restore must not happen again or plan anything.
				Config:           cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}
