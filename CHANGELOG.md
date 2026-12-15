# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `transip_vps_firewall` resource. Every change is applied in place with one API call; the firewall is
  never destroyed and recreated. Destroy disables the firewall and clears its rules.
- Shared retry with backoff for rate limits and "action running" locks, and an async poller.

## [0.1.0] - 2026-12-15

### Added

- Provider configuration: `account_name`, `private_key`, `access_token`, `read_only`, `test_mode` and
  `demo`, with `TRANSIP_*` environment variables.
- Token requests with a unique random label per request, and automatic refresh before expiry.
- `transip_vps` data source.
- Release pipeline: goreleaser with GPG-signed checksums for the Terraform Registry.
- CI: build, vet, golangci-lint, unit tests, docs generation check and `tfplugindocs validate`,
  and acceptance tests against the TransIP demo account.

[Unreleased]: https://github.com/spinehq/terraform-provider-transip/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/spinehq/terraform-provider-transip/releases/tag/v0.1.0
