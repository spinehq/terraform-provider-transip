resource "transip_vps_firewall" "web" {
  vps_name = "example-vps"

  inbound_rule {
    description = "SSH from the office"
    port        = "22"
    whitelist   = ["203.0.113.0/24", "2001:db8::/48"]
  }

  inbound_rule {
    description = "HTTPS"
    port        = "443"
  }

  inbound_rule {
    description = "Game servers"
    protocol    = "tcp_udp"
    port        = "27015-27030"
  }
}
