# Terraform provider for TransIP

[![Tests](https://github.com/spinehq/terraform-provider-transip/actions/workflows/test.yml/badge.svg?branch=main)](https://github.com/spinehq/terraform-provider-transip/actions/workflows/test.yml)
[![Latest release](https://img.shields.io/github/v/release/spinehq/terraform-provider-transip?sort=semver)](https://github.com/spinehq/terraform-provider-transip/releases/latest)
[![Go Report Card](https://goreportcard.com/badge/github.com/spinehq/terraform-provider-transip)](https://goreportcard.com/report/github.com/spinehq/terraform-provider-transip)
[![License: MPL-2.0](https://img.shields.io/badge/license-MPL--2.0-blue.svg)](LICENSE)
[![Conventional Commits](https://img.shields.io/badge/Conventional%20Commits-1.0.0-yellow.svg)](https://www.conventionalcommits.org)

A Terraform and OpenTofu provider for [TransIP](https://www.transip.nl), built on the
[Terraform Plugin Framework](https://developer.hashicorp.com/terraform/plugin/framework)
and the official [gotransip](https://github.com/transip/gotransip) SDK.

Registry address: [`spinehq/transip`](https://registry.terraform.io/providers/spinehq/transip).

> **Status:** early development. `v0.1.x` ships the MVP resources listed under [Roadmap](#roadmap); schemas may still change before `v1.0.0`.

## Why another TransIP provider?

The community provider [`aequitas/transip`](https://github.com/aequitas/terraform-provider-transip)
did a lot of good groundwork, but it is built on Terraform Plugin SDK v1, which reached end of
life in 2021, and most VPS and firewall attributes force replacement. Changing a single firewall
rule destroys and recreates the firewall, and changing a VPS product destroys the VPS.

This provider is built around updating in place:

- **In-place updates.** `RequiresReplace` is used only where the TransIP API truly cannot update a
  field, and every such case is commented with the API reason.
- **Safe defaults for billable and one-way operations.** VPS downgrades fail at plan time instead of
  replacing the VPS. Destroying a domain removes it from state unless you opt in to cancellation.
- **Plugin Framework.** Protocol 6, plan modifiers and import for every resource. `moved` blocks
  across providers are on the [roadmap](#roadmap).
- **Unique token labels per run.** The provider requests its own short-lived token with a random
  label on every run and never shares tokens through a cache file, so concurrent runs don't collide.

## Usage

```terraform
terraform {
  required_providers {
    transip = {
      source  = "spinehq/transip"
      version = "~> 0.1"
    }
  }
}

provider "transip" {
  # Alternatively, omit both arguments and set TRANSIP_ACCOUNT_NAME and
  # TRANSIP_PRIVATE_KEY. Explicit arguments take precedence over the environment.
  account_name = "example"
  private_key  = file(pathexpand("~/.config/transip/private.key"))
}

data "transip_vps" "web" {
  name = "example-vps"
}
```

### Authentication

Use exactly one of these:

| Method | Configuration | Environment |
| --- | --- | --- |
| Key pair (recommended) | `account_name`, `private_key` | `TRANSIP_ACCOUNT_NAME`, `TRANSIP_PRIVATE_KEY` |
| Pre-generated token | `access_token` | `TRANSIP_ACCESS_TOKEN` |
| TransIP demo account | `demo = true` | `TRANSIP_DEMO=1` |

`read_only` (`TRANSIP_READ_ONLY`) requests read-only tokens. `test_mode` (`TRANSIP_TEST_MODE`) uses
TransIP API test mode, where changes are validated but never executed.

With a key pair, the provider requests a one-hour token labelled
`terraform-spinehq-<timestamp>-<random>` and refreshes it before it expires. Generate the key pair in
the TransIP control panel under *Account > API*. If you whitelist IP addresses there, the provider still
requests tokens that are valid from any address, because CI runners rarely have a fixed egress IP.

See the [provider documentation](docs/index.md) for every option.

## Migrating from aequitas/transip

> This guide grows with every resource. It is a stub until `v0.2.0`.

Resource and attribute names follow `aequitas/transip` wherever that is sensible, so for most
configurations migration means changing `source`:

```diff
 terraform {
   required_providers {
     transip = {
-      source = "aequitas/transip"
+      source = "spinehq/transip"
     }
   }
 }
```

Existing state still records `registry.terraform.io/aequitas/transip` as the provider of every
resource, so point it at the new provider before planning:

```shell
terraform init -upgrade
terraform state replace-provider registry.terraform.io/aequitas/transip registry.terraform.io/spinehq/transip
terraform plan
```

`replace-provider` writes a state backup first. The plan should show no changes. If it shows a
replacement, stop and open an issue.

Known differences so far:

| Object | Difference |
| --- | --- |
| provider | `account_name` is optional when you use `access_token` or `demo`. New `demo` option. |
| provider | No shared token cache file. Each run requests its own token. |
| `data.transip_vps` | `ipv4_addresses` and `ipv6_addresses` are now filled correctly (the aequitas schema declares `ipv6_address` but writes `ipv6_addresses`). New `uuid` attribute. |
| `data.transip_domain` | Same arguments. `nameservers` is a list of objects (`hostname`, `ipv4`, `ipv6`) instead of maps; `nameservers[0].hostname` works for both. `registration_date` is now filled (aequitas wrote it to a misspelled key). `authcode` is marked sensitive. New `status`. |
| `data.transip_domains` | Same `domains` list, now sorted. New optional `tags` filter. |
| `data.transip_sshkey` | Same lookup arguments. Fails when more than one key matches instead of picking one. `key` matches regardless of surrounding whitespace, and `md5_fingerprint` regardless of case. `creation_date` is now in the schema. |
| `transip_vps_firewall` | Same arguments. Every change except `vps_name` is in place instead of a replacement. `whitelist = []` is rejected: omit it to allow everyone. Ports and CIDR ranges must be in the canonical form TransIP stores (`"22"`, not `"22-22"`; `10.0.0.0/24`, not `10.0.0.5/24`). A disabled firewall without rules stays in state instead of being planned for re-creation. |
| `transip_vps` | `description`, `tags` and `is_customer_locked` change in place (aequitas replaced the VPS for `description`). `product_name` upgrades in place; downgrades fail at plan time. `operating_system`, `availability_zone`, `install_text`, `install_flavour`, `hostname`, `username` and `ssh_keys` changes fail at plan time unless `allow_replace = true` (after an import, TransIP does not report the install-only ones, so setting them then changes nothing). `install_text` is plain text that the provider base64-encodes, as in aequitas. `tags` is a settable set. New `hostname`, `username`, `ssh_keys`, `cancellation_time` (default `immediately`, as in aequitas). |
| `transip_dns_record` | Same arguments and import ID (`domain/type/name`). `name` and `type` now change in place, removing the old entries (aequitas left the old type's entries behind). Content changes add new entries before removing old ones. `domain` must be lower case without a trailing dot (aequitas normalised it silently). Creating a record set that already exists fails and points to `terraform import`, as in aequitas. New type `NAPTR`, and a `timeouts` block. Renaming or retyping onto a record set that already exists fails instead of taking it over. |
| `transip_sshkey` | Same arguments and import ID. `description` changes in place (aequitas replaced the key). Whitespace around `key`, such as the newline `file()` keeps, no longer causes a diff. A key deleted outside Terraform is planned for re-creation instead of failing the refresh. `creation_date` uses the API format `YYYY-MM-DD hh:mm:ss`. |
| `transip_domain` | **Destroy no longer cancels the domain.** aequitas cancelled it immediately; this provider only removes it from state unless `cancel_on_destroy = true`, and then cancels at the end of the contract term. Same `name` argument and import ID. New in-place `tags` and `is_transfer_locked`, and the read-only attributes of the aequitas `transip_domain` data source (`authcode`, dates, `cancellation_status`, ...), except `nameservers`: read those with `data.transip_domain`. Planning a registration checks availability first and fails for a domain that is taken or already in your account. |

For resources, the guide will cover `moved` blocks across providers (Terraform 1.8+) and `import`
blocks.

## Roadmap

- **v0.1.x:** VPS, VPS firewall, DNS records, SSH keys, domains, and the matching data sources.
- **Next:** VPS snapshots (`transip_vps_snapshot`, a snapshots data source, and `source_snapshot` on
  `transip_vps` to build new VPSes from a golden image such as a sysprepped Windows snapshot), and
  plan-time checks that reject cloud-init-only arguments for operating systems without cloud-init.
- **Then:** parity with `aequitas/transip` (DNSSEC, nameservers, private networks, OpenStack) and `moved`
  block support for migration, followed by block storage, HA-IP, reverse DNS and VPS addons.

## Development

Requirements: Go (see `go.mod`), Terraform 1.16+ for tests, and
[golangci-lint](https://golangci-lint.run) v2.

```shell
make build          # go build
make lint           # golangci-lint
make test           # unit tests (some drive the Terraform CLI against a local fake API)
make testacc        # acceptance tests against the TransIP demo account
make generate       # format examples and regenerate docs/ with tfplugindocs
```

Acceptance tests use the TransIP demo account by default. Any test that orders, upgrades or cancels a
billable resource is also gated by `TRANSIP_ACC_BILLABLE=1` and runs against your own account.
Don't set it unless you mean to pay for what the test creates.

Commits follow [Conventional Commits](https://www.conventionalcommits.org): `feat:` and `fix:` commits
end up in [`CHANGELOG.md`](CHANGELOG.md) and decide the next version.

### Releasing

[release-please](https://github.com/googleapis/release-please) keeps a release pull request open on
`main` with the next version and its changelog. Merging that pull request tags the release, and the
same workflow runs goreleaser to build, sign and publish it to the Terraform Registry. A release can't
be taken back once the Registry has ingested it, so merge the release pull request deliberately.

release-please needs the repository setting **Settings → Actions → General → Allow GitHub Actions to
create and approve pull requests**. Without it the workflow fails when it tries to open the release
pull request.

## Contributing

Contributions are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) for the development setup, how the
test tiers work (including why you should never set `TRANSIP_ACC_BILLABLE` casually), the provider design
rules and the commit message format. For a new resource, open a
[feature request](https://github.com/spinehq/terraform-provider-transip/issues/new?template=feature_request.yml)
first so we can agree on the schema.

- [Report a bug](https://github.com/spinehq/terraform-provider-transip/issues/new?template=bug_report.yml)
- [Report a security vulnerability](SECURITY.md) (privately, never in a public issue)
- [Code of Conduct](CODE_OF_CONDUCT.md)

## License

[MPL-2.0](LICENSE). Copyright (c) Spine HQ.
