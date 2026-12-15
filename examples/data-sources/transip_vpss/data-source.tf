# Every VPS tagged "web", for example to open a port on all of them.
data "transip_vpss" "web" {
  tags = ["web"]
}

resource "transip_vps_firewall" "web" {
  for_each = toset(data.transip_vpss.web.names)
  vps_name = each.value

  inbound_rule {
    description = "HTTPS"
    port        = "443"
  }
}
