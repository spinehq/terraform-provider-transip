# VPS sizes you can use as transip_vps.product_name.
data "transip_products" "vps" {
  category = "vps"
}

output "vps_products" {
  value = data.transip_products.vps.names
}
