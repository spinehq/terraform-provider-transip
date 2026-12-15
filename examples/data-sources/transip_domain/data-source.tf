data "transip_domain" "example" {
  name = "example.com"
}

output "nameservers" {
  value = data.transip_domain.example.nameservers[*].hostname
}
