# Every VPS tagged "web", for example to give all of them the same firewall.
data "transip_vps_list" "web" {
  tags = ["web"]
}

# Each firewall replaces the VPS's whole rule set, so keep the SSH rule.
resource "transip_vps_firewall" "web" {
  for_each = toset(data.transip_vps_list.web.names)
  vps_name = each.value

  inbound_rule {
    description = "SSH from the office"
    port        = "22"
    whitelist   = ["203.0.113.0/24"]
  }

  inbound_rule {
    description = "HTTPS"
    port        = "443"
  }
}
