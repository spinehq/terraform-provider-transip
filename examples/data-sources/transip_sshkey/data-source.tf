# Find a key added in the control panel by its name, for example to pass
# its key to transip_vps.ssh_keys (see the transip_vps example).
data "transip_sshkey" "laptop" {
  description = "laptop"
}

output "laptop_key_fingerprint" {
  value = data.transip_sshkey.laptop.md5_fingerprint
}
