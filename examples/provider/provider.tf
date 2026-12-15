terraform {
  required_providers {
    transip = {
      source  = "spinehq/transip"
      version = "~> 0.1"
    }
  }
}

# Recommended: authenticate with a key pair from the TransIP control panel,
# passed through the TRANSIP_ACCOUNT_NAME and TRANSIP_PRIVATE_KEY environment
# variables, so the provider block stays empty.
provider "transip" {}

# Or set the key pair in configuration. Explicit arguments take precedence
# over the environment variables.
provider "transip" {
  alias        = "explicit"
  account_name = "example"
  private_key  = file(pathexpand("~/.config/transip/private.key"))
}

# Try the provider without an account, against the TransIP demo account.
provider "transip" {
  alias = "demo"
  demo  = true
}
