terraform {
  required_providers {
    transip = {
      source  = "spinehq/transip"
      version = "~> 0.1"
    }
  }
}

# Recommended: authenticate with a key pair from the TransIP control panel.
# Prefer the TRANSIP_ACCOUNT_NAME and TRANSIP_PRIVATE_KEY environment
# variables over putting the key in configuration.
provider "transip" {
  account_name = "example"
  private_key  = file("~/.config/transip/private.key")
}

# Try the provider without an account, against the TransIP demo account.
provider "transip" {
  alias = "demo"
  demo  = true
}
