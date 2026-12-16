// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/transip/gotransip/v6/repository"
	"github.com/transip/gotransip/v6/rest"

	"github.com/spinehq/terraform-provider-transip/internal/retry"
)

// TransIP orders a VPS by the install name of its operating system
// (ubuntu-24.04), but GET /vps/{name} and the snapshot endpoints can report
// the display label instead (Ubuntu 24.04 LTS). Storing the label would make
// every plan after create see operating_system as changed, which forces a
// replacement. The helpers below map what TransIP reports back to the install
// name.

// listOrderableOS returns the operating systems that can be ordered.
func listOrderableOS(ctx context.Context, c repository.Client) ([]orderableOS, error) {
	var resp struct {
		OperatingSystems []orderableOS `json:"operatingSystems"`
	}
	err := retry.Do(ctx, func() error {
		return c.Get(rest.Request{Endpoint: "/vps/" + orderableOSVps + "/operating-systems"}, &resp)
	})
	return resp.OperatingSystems, err
}

// compactOS reduces an operating system name or label to lower-case letters
// and digits without a trailing "lts", so "Ubuntu 24.04 LTS" and
// "ubuntu-24.04" compare equal, as do "Windows Server 2025 Standard" and
// "WindowsServer2025Standard".
func compactOS(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return strings.TrimSuffix(b.String(), "lts")
}

// matchOS returns the install name in list that reported names, by name, by
// description, or by compactOS. It returns "" when none matches.
func matchOS(reported string, list []orderableOS) string {
	for _, o := range list {
		if o.Name == reported {
			return o.Name
		}
	}
	for _, o := range list {
		if o.Description != "" && strings.EqualFold(o.Description, reported) {
			return o.Name
		}
	}
	c := compactOS(reported)
	for _, o := range list {
		if compactOS(o.Name) == c {
			return o.Name
		}
	}
	return ""
}

// osNamer resolves reported operating systems to install names. It lists
// the operating systems at most once, and only when a value needs it.
type osNamer struct {
	client  repository.Client
	fetched bool
	list    []orderableOS
}

func newOSNamer(c repository.Client) *osNamer { return &osNamer{client: c} }

func (n *osNamer) orderable(ctx context.Context) []orderableOS {
	if !n.fetched {
		n.fetched = true
		// On an error the list stays empty and callers fall back to
		// compactOS or the prior value, which is safer than failing a read.
		n.list, _ = listOrderableOS(ctx, n.client)
	}
	return n.list
}

// name returns the install name for reported, or reported itself when it
// cannot be mapped.
func (n *osNamer) name(ctx context.Context, reported string) string {
	if reported == "" {
		return ""
	}
	if name := matchOS(reported, n.orderable(ctx)); name != "" {
		return name
	}
	return reported
}

// resolve returns the value to store for an operating system TransIP
// reports, given the prior value in state or plan. The prior value is kept
// when it names the same operating system, or when the reported value cannot
// be mapped at all (for example an operating system that can no longer be
// ordered), so a label never shows up as a change. It is replaced only when
// TransIP reports a different, known operating system, which means the VPS
// was reinstalled outside Terraform.
func (n *osNamer) resolve(ctx context.Context, reported string, prior types.String) string {
	if prior.IsNull() || prior.IsUnknown() || prior.ValueString() == "" {
		return n.name(ctx, reported)
	}
	p := prior.ValueString()
	if reported == p || compactOS(reported) == compactOS(p) {
		// Install names never contain spaces. A prior value that does is
		// a label, for example from aequitas state after
		// `terraform state replace-provider`, so map it to the name.
		if strings.Contains(p, " ") {
			if name := matchOS(p, n.orderable(ctx)); name != "" {
				return name
			}
		}
		return p
	}
	if name := matchOS(reported, n.orderable(ctx)); name != "" {
		return name
	}
	return p
}

// same reports whether reported names the install name name. Unlike
// resolve, it does not fall back to the prior value: a value it cannot map
// counts as a different operating system, which is what a validation needs.
//
// name must be an install name: with the orderable list available, a
// configured label such as "Ubuntu 24.04" does not count, because the order
// would be placed with it. Without the list, compactOS decides.
func (n *osNamer) same(ctx context.Context, reported, name string) bool {
	list := n.orderable(ctx)
	if len(list) == 0 {
		return reported == name || compactOS(reported) == compactOS(name)
	}
	if !slices.ContainsFunc(list, func(o orderableOS) bool { return o.Name == name }) {
		return false
	}
	return reported == name || matchOS(reported, list) == name
}
