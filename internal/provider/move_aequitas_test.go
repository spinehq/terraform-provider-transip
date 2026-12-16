// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

// aequitasStates are resource states as aequitas/transip v0.x (SDK v1,
// schema version 0) writes them, with every attribute it stores.
var aequitasStates = []struct {
	typeName, json, id string
	// attrs are attributes the move or the state upgrade must carry over.
	attrs map[string]string
}{
	{"transip_vps", `{"id":"spinehq-web1","name":"spinehq-web1","description":"web","product_name":"vps-bladevps-x4",
		"operating_system":"WindowsServer2025Standard","disk_size":157286400,"memory_size":8388608,"cpus":4,"status":"running",
		"ip_address":"37.97.254.1","mac_address":"52:54:00:00:00:01","is_blocked":false,"is_customer_locked":false,
		"availability_zone":"ams0","tags":["web","prod"],"install_text":null,"install_flavour":"preinstallable",
		"ipv4_addresses":["37.97.254.1"],"ipv6_addresses":["2a01:7c8::1"]}`,
		"spinehq-web1", map[string]string{"id": "spinehq-web1", "operating_system": "WindowsServer2025Standard", "availability_zone": "ams0", "cancellation_time": "immediately"}},
	{"transip_vps_firewall", `{"id":"spinehq-web1","vps_name":"spinehq-web1","is_enabled":true,
		"inbound_rule":[{"description":"RDP","protocol":"tcp","port":"3389","whitelist":["10.0.0.0/8"]}]}`,
		"spinehq-web1", map[string]string{"id": "spinehq-web1", "vps_name": "spinehq-web1"}},
	{"transip_dns_record", `{"id":"example.com/A/www","domain":"example.com","name":"www","type":"A","expire":300,
		"content":["192.0.2.1"]}`,
		"example.com/A/www", map[string]string{"id": "example.com/A/www", "domain": "example.com", "type": "A", "name": "www"}},
	{"transip_sshkey", `{"id":"1234","description":"deploy","key":"ssh-ed25519 AAAA deploy","md5_fingerprint":"aa:bb",
		"creation_date":"2026-01-01 08:00:00"}`,
		"1234", map[string]string{"id": "1234"}},
	{"transip_domain", `{"id":"example.com","name":"example.com"}`,
		"example.com", map[string]string{"id": "example.com"}},
}

func testProviderServer(t *testing.T) tfprotov6.ProviderServer {
	t.Helper()
	srv, err := providerserver.NewProtocol6WithError(&TransipProvider{version: "test"})()
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func resourceType(t *testing.T, srv tfprotov6.ProviderServer, typeName string) tftypes.Type {
	t.Helper()
	s, err := srv.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rs, ok := s.ResourceSchemas[typeName]
	if !ok {
		t.Fatalf("no resource %s", typeName)
	}
	return rs.ValueType()
}

func stringAttrs(t *testing.T, dv *tfprotov6.DynamicValue, typ tftypes.Type) map[string]string {
	t.Helper()
	v, err := dv.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]tftypes.Value
	if err := v.As(&obj); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for k, a := range obj {
		var s string
		if a.Type().Is(tftypes.String) && a.IsKnown() && !a.IsNull() {
			_ = a.As(&s)
			out[k] = s
		}
	}
	return out
}

func diagErrors(ds []*tfprotov6.Diagnostic) string {
	var b strings.Builder
	for _, d := range ds {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			b.WriteString(d.Summary + ": " + d.Detail + "\n")
		}
	}
	return b.String()
}

// TestMoveFromAequitas covers `moved` blocks (Terraform 1.8+) from an
// aequitas resource to this provider's resource of the same type.
func TestMoveFromAequitas(t *testing.T) {
	for _, tc := range aequitasStates {
		t.Run(tc.typeName, func(t *testing.T) {
			srv := testProviderServer(t)
			resp, err := srv.MoveResourceState(context.Background(), &tfprotov6.MoveResourceStateRequest{
				SourceProviderAddress: "registry.terraform.io/aequitas/transip",
				SourceTypeName:        tc.typeName,
				SourceState:           &tfprotov6.RawState{JSON: []byte(tc.json)},
				TargetTypeName:        tc.typeName,
			})
			if err != nil {
				t.Fatal(err)
			}
			if e := diagErrors(resp.Diagnostics); e != "" {
				t.Fatal(e)
			}
			if resp.TargetState == nil {
				t.Fatal("no target state")
			}
			got := stringAttrs(t, resp.TargetState, resourceType(t, srv, tc.typeName))
			for k, want := range tc.attrs {
				if got[k] != want {
					t.Errorf("%s = %q, want %q", k, got[k], want)
				}
			}
		})
	}
}

func TestMoveFromOtherProviderIsRefused(t *testing.T) {
	srv := testProviderServer(t)
	resp, err := srv.MoveResourceState(context.Background(), &tfprotov6.MoveResourceStateRequest{
		SourceProviderAddress: "registry.terraform.io/someone/transip",
		SourceTypeName:        "transip_vps",
		SourceState:           &tfprotov6.RawState{JSON: []byte(`{"id":"spinehq-web1"}`)},
		TargetTypeName:        "transip_vps",
	})
	if err != nil {
		t.Fatal(err)
	}
	if diagErrors(resp.Diagnostics) == "" {
		t.Fatal("a move from an unknown provider was accepted")
	}
}

// TestReplaceProviderFromAequitas covers `terraform state replace-provider
// aequitas/transip spinehq/transip`: Terraform then hands the aequitas state
// to this provider's UpgradeResourceState at schema version 0. Attributes
// only aequitas has are dropped; the rest must decode into this schema.
func TestReplaceProviderFromAequitas(t *testing.T) {
	for _, tc := range aequitasStates {
		t.Run(tc.typeName, func(t *testing.T) {
			srv := testProviderServer(t)
			resp, err := srv.UpgradeResourceState(context.Background(), &tfprotov6.UpgradeResourceStateRequest{
				TypeName: tc.typeName,
				Version:  0,
				RawState: &tfprotov6.RawState{JSON: []byte(tc.json)},
			})
			if err != nil {
				t.Fatal(err)
			}
			if e := diagErrors(resp.Diagnostics); e != "" {
				t.Fatal(e)
			}
			got := stringAttrs(t, resp.UpgradedState, resourceType(t, srv, tc.typeName))
			for k, want := range tc.attrs {
				if k == "cancellation_time" {
					continue // set by the move's ImportState, or by the next apply
				}
				if got[k] != want {
					t.Errorf("%s = %q, want %q", k, got[k], want)
				}
			}
		})
	}
}

// After replace-provider from aequitas the state keeps install_flavour. A
// configuration without it, like removing an install argument from any VPS,
// must update state in place instead of asking for a new VPS.
func TestVps_removingInstallArgumentUpdatesInPlace(t *testing.T) {
	fastVpsPolling(t)
	api := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactoriesWithURL(api.URL()),
		Steps: []resource.TestStep{
			{Config: vpsConfig(`
  product_name    = "vps-bladevps-x1"
  install_flavour = "cloudinit"
  username        = "deploy"`)},
			{
				Config: vpsConfig(`  product_name = "vps-bladevps-x1"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(vpsAddr, plancheck.ResourceActionUpdate),
				}},
			},
		},
	})
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.ordered) != 1 {
		t.Fatalf("expected one order (no replacement), got %d", len(api.ordered))
	}
}
