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
