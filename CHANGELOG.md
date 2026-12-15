# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Provider configuration: `account_name`, `private_key`, `access_token`, `read_only`, `test_mode` and
  `demo`, with `TRANSIP_*` environment variables.
- Token requests with a unique random label per request, and automatic refresh before expiry.
- `transip_vps` data source.
- Release pipeline: goreleaser with GPG-signed checksums for the Terraform Registry.
- CI: build, vet, golangci-lint, unit tests, docs generation check and `tfplugindocs validate`,
  and acceptance tests against the TransIP demo account.
