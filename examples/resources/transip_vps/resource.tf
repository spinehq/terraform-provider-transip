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
# The snapshot's operating system must match operating_system, and install
# arguments (install_flavour, hostname, ssh_keys, ...) cannot be combined
# with source_snapshot. The data source lists snapshots oldest first, so reverse() picks the newest.
data "transip_vps_snapshots" "golden" {
  vps_name    = "spinehq-golden"
  description = "windows-golden"
}

resource "transip_vps" "app" {
  product_name     = "vps-bladevps-x8"
  operating_system = "windows-2025"
  description      = "app-1"

  source_snapshot = {
    vps_name      = "spinehq-golden"
    snapshot_name = reverse([for s in data.transip_vps_snapshots.golden.snapshots : s.name if s.status == "active"])[0]
  }

  timeouts {
    create = "90m"
  }
}
