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

const (
	sshKeyAddr = "transip_sshkey.test"
	testKeyA   = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGq0b3V0bW9kZWxzYXJlZnVuYW5kd2VsbHRlc3RlZDE= a@example"
	testKeyB   = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHNlY29uZGtleWZvcnJlcGxhY2VtZW50dGVzdGluZzE= b@example"
)

func sshKeyConfig(description, key string) string {
	return firewallProvider + fmt.Sprintf(`
resource "transip_sshkey" "test" {
  description = %q
  key         = %q
}
`, description, key)
}

func (f *fakeAPI) sshKeyCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sshKeys)
}

func TestSSHKey_lifecycle(t *testing.T) {
	api := newFakeAPI(t)
	var firstID string

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		CheckDestroy: func(*terraform.State) error {
			if n := api.sshKeyCount(); n != 0 {
				return fmt.Errorf("%d SSH keys left after destroy", n)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				// A key read with file() ends in a newline. The API trims it;
				// that must not show up as a diff.
				Config: sshKeyConfig("laptop", testKeyA+"\n"),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(sshKeyAddr, tfjsonpath.New("id"), knownvalue.StringExact("101")),
					statecheck.ExpectKnownValue(sshKeyAddr, tfjsonpath.New("md5_fingerprint"),
						knownvalue.StringExact("bb:22:43:69:2b:0d:3e:16:58:91:27:8a:62:29:97:d1")),
					statecheck.ExpectKnownValue(sshKeyAddr, tfjsonpath.New("creation_date"), knownvalue.StringExact("2026-12-15 12:00:00")),
				},
				Check: resource.TestCheckResourceAttrWith(sshKeyAddr, "id", func(v string) error { firstID = v; return nil }),
			},
			{
				Config: sshKeyConfig("laptop (work)", testKeyA+"\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(sshKeyAddr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(sshKeyAddr, "description", "laptop (work)"),
					resource.TestCheckResourceAttrWith(sshKeyAddr, "id", func(v string) error {
						if v != firstID {
							return fmt.Errorf("description change replaced the key: id %s -> %s", firstID, v)
						}
						return nil
					}),
				),
			},
			{
				// Same key without the newline: still no change.
				Config:   sshKeyConfig("laptop (work)", testKeyA),
				PlanOnly: true,
			},
			{
				Config: sshKeyConfig("laptop (work)", testKeyB),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(sshKeyAddr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: func(*terraform.State) error {
					if n := api.sshKeyCount(); n != 1 {
						return fmt.Errorf("want 1 key after replace, got %d", n)
					}
					return nil
				},
			},
			{ResourceName: sshKeyAddr, ImportState: true, ImportStateVerify: true},
		},
	})
}

func TestSSHKey_deletedOutsideTerraform(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{Config: sshKeyConfig("laptop", testKeyA)},
			{
				PreConfig: func() { api.mu.Lock(); clear(api.sshKeys); api.mu.Unlock() },
				Config:    sshKeyConfig("laptop", testKeyA),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(sshKeyAddr, plancheck.ResourceActionCreate),
				}},
			},
		},
	})
}

func TestSSHKey_importInvalidID(t *testing.T) {
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{
				Config:        sshKeyConfig("laptop", testKeyA),
				ResourceName:  sshKeyAddr,
				ImportState:   true,
				ImportStateId: "laptop",
				ExpectError:   regexp.MustCompile(`Expected the numeric SSH key ID`),
			},
		},
	})
}

func TestTrimmedStringSemanticEquals(t *testing.T) {
	a, b := newTrimmedString("key\n"), newTrimmedString("  key")
	eq, diags := a.StringSemanticEquals(t.Context(), b)
	if diags.HasError() || !eq {
		t.Fatalf("want equal, got %v %v", eq, diags)
	}
	eq, _ = a.StringSemanticEquals(t.Context(), newTrimmedString("other"))
	if eq {
		t.Fatal("different keys compared equal")
	}
}

// TestAccSSHKey adds and removes a real SSH key. It costs nothing, but the
// demo account does not keep writes, so it needs a real account.
func TestAccSSHKey(t *testing.T) {
	if os.Getenv(resource.EnvTfAcc) == "" || os.Getenv("TRANSIP_ACC_SSHKEY") != "1" {
		t.Skip("set TF_ACC=1, TRANSIP_ACC_SSHKEY=1 and real TransIP credentials to run (the demo account does not keep writes)")
	}
	cfg := func(desc string) string {
		return fmt.Sprintf(`
resource "transip_sshkey" "test" {
  description = %q
  key         = %q
}
`, desc, testKeyA)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg("tf-acc")},
			{
				Config: cfg("tf-acc-renamed"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(sshKeyAddr, plancheck.ResourceActionUpdate),
				}},
			},
			{ResourceName: sshKeyAddr, ImportState: true, ImportStateVerify: true},
		},
	})
}
