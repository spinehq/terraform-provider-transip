# Registers the domain (billable). Replace the name with a free domain you
# want to register. Destroying this resource keeps the domain registered
# unless cancel_on_destroy is true.
resource "transip_domain" "example" {
  name               = "my-new-domain.nl"
  tags               = ["web"]
  is_transfer_locked = true
}

# Also registers (billable): replace the placeholder name. Terraform cancels
# this domain at the end of its contract term
# when the resource is destroyed.
resource "transip_domain" "campaign" {
  name              = "my-campaign-domain.nl"
  cancel_on_destroy = true
}
