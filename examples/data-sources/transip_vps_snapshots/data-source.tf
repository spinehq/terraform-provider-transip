# The newest active golden image of a VPS.
data "transip_vps_snapshots" "golden" {
  vps_name    = "example-golden-vps"
  description = "windows-2025-golden"
}

locals {
  active_golden = [for s in data.transip_vps_snapshots.golden.snapshots : s.name if s.status == "active"]
  # The list is oldest first, so the last entry is the newest.
  golden_snapshot = length(local.active_golden) > 0 ? local.active_golden[length(local.active_golden) - 1] : null
}

output "golden_snapshot" {
  value = local.golden_snapshot
}
