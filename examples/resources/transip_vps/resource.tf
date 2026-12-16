resource "transip_vps" "web" {
  product_name     = "vps-bladevps-x4"
  operating_system = "ubuntu-24.04"
  description      = "web-1"
  tags             = ["web", "production"]

  install_flavour = "cloudinit"
  hostname        = "web-1"
  username        = "deploy"
  ssh_keys        = [file(pathexpand("~/.ssh/id_ed25519.pub"))]

  # Changing operating_system or another install setting fails the plan
  # unless this is true, because it needs a new VPS (all data is lost).
  allow_replace = false

  timeouts {
    create = "45m"
  }
}

# A Windows VPS built from a sysprepped golden snapshot of another VPS.
# The snapshot's operating system must match operating_system, install
# arguments (install_flavour, hostname, ssh_keys, ...) cannot be combined
# with source_snapshot, and the product needs at least the disk size of the
# golden VPS.
data "transip_vps_snapshots" "golden" {
  vps_name    = "spinehq-golden"
  description = "windows-golden"
}

locals {
  active_golden = [for s in data.transip_vps_snapshots.golden.snapshots : s.name if s.status == "active"]
  # The list is oldest first, so the last entry is the newest.
  golden_snapshot = length(local.active_golden) > 0 ? local.active_golden[length(local.active_golden) - 1] : null
}

resource "transip_vps" "app" {
  product_name     = "vps-bladevps-x8"
  operating_system = "WindowsServer2025Standard"
  description      = "app-1"

  source_snapshot = {
    vps_name      = data.transip_vps_snapshots.golden.vps_name
    snapshot_name = local.golden_snapshot
  }

  lifecycle {
    precondition {
      condition     = local.golden_snapshot != null
      error_message = "VPS ${data.transip_vps_snapshots.golden.vps_name} has no active snapshot described \"${data.transip_vps_snapshots.golden.description}\"."
    }
  }

  timeouts {
    create = "90m"
  }
}
