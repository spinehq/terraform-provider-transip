// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/transip/gotransip/v6/vps"

	"github.com/spinehq/terraform-provider-transip/internal/retry"
	"github.com/spinehq/terraform-provider-transip/internal/wait"
)

// restoreSettlePolls is how many consecutive idle polls (VPS running and
// unlocked, snapshot active) after the restore request count as finished
// when neither was ever seen busy. TransIP can take a moment to lock the
// VPS and mark the snapshot after accepting the request; at the default
// poll interval this waits about a minute.
const restoreSettlePolls = 6

type sourceSnapshotModel struct {
	VpsName      string `tfsdk:"vps_name"`
	SnapshotName string `tfsdk:"snapshot_name"`
}

// sourceSnapshot reads source_snapshot. ok is false when it is not set or
// not known yet.
func sourceSnapshot(ctx context.Context, obj types.Object, diags *diag.Diagnostics) (sourceSnapshotModel, bool) {
	var src sourceSnapshotModel
	if obj.IsNull() || obj.IsUnknown() {
		return src, false
	}
	for _, v := range obj.Attributes() {
		if v.IsUnknown() {
			return src, false
		}
	}
	d := obj.As(ctx, &src, basetypes.ObjectAsOptions{})
	diags.Append(d...)
	return src, !d.HasError()
}

// checkSourceSnapshot fails the plan when the snapshot to restore is missing,
// not active, has another operating system than the order, or is combined
// with install arguments it would overwrite.
func (r *VpsResource) checkSourceSnapshot(ctx context.Context, plan *vpsModel, diags *diag.Diagnostics) {
	src, ok := sourceSnapshot(ctx, plan.SourceSnapshot, diags)
	if !ok {
		return
	}
	at := path.Root("source_snapshot")

	var conflicting []string
	for name, v := range map[string]attr.Value{
		"install_flavour": plan.InstallFlavour, "install_text": plan.InstallText, "hostname": plan.Hostname,
		"username": plan.Username, "ssh_keys": plan.SSHKeys,
	} {
		if !v.IsNull() {
			conflicting = append(conflicting, name)
		}
	}
	if len(conflicting) > 0 {
		slices.Sort(conflicting)
		diags.AddAttributeError(at, "Install arguments conflict with source_snapshot",
			fmt.Sprintf("The snapshot replaces the installed system, so %s would have no effect. Remove them, or "+
				"remove source_snapshot.", strings.Join(conflicting, ", ")))
		return
	}

	repo := vps.Repository{Client: r.data.Client}
	var s vps.Snapshot
	err := retry.Do(ctx, func() error {
		var err error
		s, err = repo.GetSnapshotByName(src.VpsName, src.SnapshotName)
		return err
	})
	if retry.IsNotFound(err) {
		diags.AddAttributeError(at, "Source snapshot not found",
			fmt.Sprintf("VPS %q has no snapshot %q. List its snapshots with the transip_vps_snapshots data source.",
				src.VpsName, src.SnapshotName))
		return
	}
	if err != nil {
		diags.AddAttributeError(at, "Unable to read the source snapshot", err.Error())
		return
	}
	if s.Status != vps.SnapshotStatusActive {
		diags.AddAttributeError(at, "Source snapshot not active",
			fmt.Sprintf("Snapshot %q of VPS %q is %q. Only active snapshots can be restored; try again when it is "+
				"active.", src.SnapshotName, src.VpsName, s.Status))
		return
	}
	// The snapshot can report a display label (Ubuntu 24.04 LTS) where the
	// order needs the install name (ubuntu-24.04), so compare both as the
	// same operating system.
	if os := plan.OperatingSystem; !os.IsUnknown() && s.OperatingSystem != "" {
		n := newOSNamer(r.data.Client)
		if !n.same(ctx, s.OperatingSystem, os.ValueString()) {
			want := n.name(ctx, s.OperatingSystem)
			diags.AddAttributeError(path.Root("operating_system"), "operating_system does not match the source snapshot",
				fmt.Sprintf("Snapshot %q of VPS %q contains %s, but the VPS would be ordered with %s. Set "+
					"operating_system = %q, so TransIP bills and licenses the operating system that will run.",
					src.SnapshotName, src.VpsName, s.OperatingSystem, os.ValueString(), want))
		}
	}
}

// restoreSnapshot restores src onto the VPS dest and waits until dest is
// running again.
func restoreSnapshot(ctx context.Context, repo vps.Repository, src sourceSnapshotModel, dest string) error {
	// Not retried on server errors: a second restore would start over.
	err := retry.DoOnce(ctx, func() error {
		return repo.RevertSnapshotToOtherVps(src.VpsName, src.SnapshotName, dest)
	})
	if err != nil {
		return err
	}
	seenBusy, settled := false, 0
	return wait.Until(ctx, vpsPollInterval, fmt.Sprintf("the snapshot restore onto VPS %q to finish", dest), func() (string, bool, error) {
		v, err := repo.GetByName(dest)
		if err != nil {
			return "", false, err
		}
		// The source snapshot reports "reverting" while it is restored, which
		// TransIP can show before it locks the destination VPS.
		s, err := repo.GetSnapshotByName(src.VpsName, src.SnapshotName)
		if err != nil {
			return "", false, err
		}
		state := string(v.Status)
		if v.IsLocked {
			state += " (action running)"
		}
		if s.Status != vps.SnapshotStatusActive {
			state += ", snapshot " + string(s.Status)
		}
		if v.IsLocked || v.Status != vps.VpsStatusRunning || s.Status != vps.SnapshotStatusActive {
			seenBusy, settled = true, 0
			return state, false, nil
		}
		settled++
		return state, seenBusy || settled >= restoreSettlePolls, nil
	})
}
