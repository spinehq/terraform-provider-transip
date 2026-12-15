resource "transip_sshkey" "laptop" {
  description = "laptop"
  # Trailing newlines from file() are ignored.
  key = file(pathexpand("~/.ssh/id_ed25519.pub"))
}

# Install a VPS with this key. TransIP only uses ssh_keys for cloud-init installs.
resource "transip_vps" "web" {
  product_name     = "vps-bladevps-x1"
  operating_system = "ubuntu-24.04"
  install_flavour  = "cloudinit"
  username         = "deploy"
  ssh_keys         = [transip_sshkey.laptop.key]
}
