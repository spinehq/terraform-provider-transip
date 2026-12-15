# A golden image: snapshot a sysprepped Windows VPS and leave it stopped.
# Taking a snapshot stops the VPS until the snapshot is made.
resource "transip_vps_snapshot" "windows_golden" {
  vps_name    = "example-golden-vps"
  description = "windows-2025-golden"
  start_vps   = false
}
