data "transip_domains" "all" {}

# Look up each domain's details.
data "transip_domain" "each" {
  for_each = toset(data.transip_domains.all.domains)
  name     = each.value
}
