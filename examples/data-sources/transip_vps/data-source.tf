data "transip_vps" "web" {
  name = "example-vps"
}

output "web_ipv4" {
  value = data.transip_vps.web.ipv4_addresses
}
