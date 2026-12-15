# Registers the domain (billable). Destroying this resource keeps the
# domain registered unless cancel_on_destroy is true.
resource "transip_domain" "example" {
  name               = "example.com"
  tags               = ["web"]
  is_transfer_locked = true
}

# A domain you want Terraform to cancel at the end of its contract term
# when the resource is destroyed.
resource "transip_domain" "campaign" {
  name              = "example-campaign.com"
  cancel_on_destroy = true
}
