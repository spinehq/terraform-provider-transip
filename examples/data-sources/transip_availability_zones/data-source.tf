data "transip_availability_zones" "all" {}

output "default_zone" {
  value = data.transip_availability_zones.all.default
}
