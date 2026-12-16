// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestOSNamer(t *testing.T) {
	list := []orderableOS{
		{Name: "ubuntu-24.04", Description: "Ubuntu 24.04 LTS"},
		{Name: "debian-13", Description: "Debian 13"},
		{Name: "WindowsServer2025Standard"}, // no description: compactOS must match
	}
	tests := []struct {
		name, reported string
		prior          types.String
		noList         bool
		want           string
	}{
		{"label keeps the install name", "Ubuntu 24.04 LTS", types.StringValue("ubuntu-24.04"), false, "ubuntu-24.04"},
		{"label without the list", "Ubuntu 24.04 LTS", types.StringValue("ubuntu-24.04"), true, "ubuntu-24.04"},
		{"windows label by compact form", "Windows Server 2025 Standard", types.StringNull(), false, "WindowsServer2025Standard"},
		{"import maps the label", "Ubuntu 24.04 LTS", types.StringNull(), false, "ubuntu-24.04"},
		{"import keeps an unknown value", "FreeBSD 14", types.StringNull(), false, "FreeBSD 14"},
		{"reinstall outside Terraform shows", "Debian 13", types.StringValue("ubuntu-24.04"), false, "debian-13"},
		{"unmappable value keeps the prior", "Ubuntu 18.04 LTS", types.StringValue("ubuntu-18.04"), false, "ubuntu-18.04"},
		{"unknown other OS keeps the prior", "Something New", types.StringValue("ubuntu-24.04"), false, "ubuntu-24.04"},
		{"label in prior state becomes the name", "Ubuntu 24.04 LTS", types.StringValue("Ubuntu 24.04 LTS"), false, "ubuntu-24.04"},
		{"name passes through", "debian-13", types.StringValue("debian-13"), false, "debian-13"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := &osNamer{fetched: true, list: list}
			if tt.noList {
				n.list = nil
			}
			if got := n.resolve(context.Background(), tt.reported, tt.prior); got != tt.want {
				t.Errorf("resolve(%q, %s) = %q, want %q", tt.reported, tt.prior, got, tt.want)
			}
		})
	}
}

func TestOSNamerSame(t *testing.T) {
	n := &osNamer{fetched: true, list: []orderableOS{{Name: "ubuntu-24.04", Description: "Ubuntu 24.04 LTS"}}}
	ctx := context.Background()
	for reported, want := range map[string]bool{
		"ubuntu-24.04":     true,
		"Ubuntu 24.04 LTS": true,
		"Ubuntu 18.04 LTS": false, // unmappable is not proof of the same OS
		"Debian 13":        false,
	} {
		if got := n.same(ctx, reported, "ubuntu-24.04"); got != want {
			t.Errorf("same(%q, ubuntu-24.04) = %v, want %v", reported, got, want)
		}
	}
}

func TestOSNamerSameRejectsConfiguredLabel(t *testing.T) {
	n := &osNamer{fetched: true, list: []orderableOS{{Name: "ubuntu-24.04", Description: "Ubuntu 24.04 LTS"}}}
	if n.same(context.Background(), "Ubuntu 24.04 LTS", "Ubuntu 24.04") {
		t.Error("a configured label must not pass: the order would be placed with it")
	}
	n = &osNamer{fetched: true} // list unavailable: compact comparison decides
	if !n.same(context.Background(), "Ubuntu 24.04 LTS", "ubuntu-24.04") {
		t.Error("expected a compact match without the list")
	}
}
