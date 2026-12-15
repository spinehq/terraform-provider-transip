resource "transip_dns_record" "www" {
  domain  = "example.com"
  name    = "www"
  type    = "A"
  expire  = 300
  content = ["203.0.113.10", "203.0.113.11"]
}

resource "transip_dns_record" "mx" {
  domain  = "example.com"
  name    = "@"
  type    = "MX"
  content = ["10 mx1.example.com.", "20 mx2.example.com."]
}
