# Find a key added in the control panel by its name.
data "transip_sshkey" "laptop" {
  description = "laptop"
}

resource "transip_vps" "web" {
  product_name     = "vps-bladevps-x1"
  operating_system = "ubuntu-24.04"
  ssh_keys         = [data.transip_sshkey.laptop.key]
}
