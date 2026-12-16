# Contributing

Thanks for helping improve the TransIP provider. Bug reports, documentation fixes and new resources are
all welcome. This guide covers how to set up a development environment, how tests are organised, and
what a pull request needs before it can be merged.

By taking part you agree to follow the [Code of Conduct](CODE_OF_CONDUCT.md). Report security problems
privately as described in [SECURITY.md](SECURITY.md), never in a public issue.

## Before you start

- **Bugs:** open a [bug report](https://github.com/spinehq/terraform-provider-transip/issues/new?template=bug_report.yml)
  with the provider version, Terraform or OpenTofu version, a minimal configuration and the output.
- **New resources, data sources or larger changes:** open a
  [feature request](https://github.com/spinehq/terraform-provider-transip/issues/new?template=feature_request.yml)
  first, so we can agree on the schema before you write the code. Schema decisions (names, which fields
  force replacement, defaults for billable operations) are hard to change after a release.
- **Small fixes** (typos, docs, an obvious bug with a test) can go straight to a pull request.

## Development environment

You need:

- [Go](https://go.dev/doc/install), at the version in [`go.mod`](go.mod)
- [Terraform](https://developer.hashicorp.com/terraform/install) 1.16 or later. Some unit tests drive
  the provider through the Terraform CLI against a local fake of the TransIP API.
- [golangci-lint](https://golangci-lint.run/welcome/install/) v2
- GNU Make

```shell
git clone https://github.com/spinehq/terraform-provider-transip.git
cd terraform-provider-transip
make build
```

| Command | What it does |
| --- | --- |
| `make build` | `go build ./...` |
| `make install` | Builds and installs the provider binary into `$GOPATH/bin` |
| `make lint` | Runs golangci-lint with the repository's [`.golangci.yml`](.golangci.yml) |
| `make fmt` | Formats Go code with `gofmt -s` |
| `make test` | Unit tests. No credentials or network access to TransIP needed. |
| `make testacc` | Acceptance tests against the real TransIP API (see below) |
| `make generate` | Formats `examples/` and regenerates `docs/` with tfplugindocs |

### Trying a local build with Terraform

Point Terraform at your local binary with a
[development override](https://developer.hashicorp.com/terraform/cli/config/config-file#development-overrides-for-provider-developers)
in `~/.terraformrc`:

```hcl
provider_installation {
  dev_overrides {
    "spinehq/transip" = "/home/you/go/bin" # the directory `make install` writes to
  }
  direct {}
}
```

Then run `make install` and use `terraform plan` directly (skip `terraform init`). Set `demo = true` in
the provider block to work against the TransIP demo account without credentials of your own.

## Tests

There are three kinds of test, and CI runs the first two on every pull request.

1. **Unit tests** (`make test`) run offline. Many of them start a local fake of the TransIP API, so
   resource logic is tested end to end without touching a real account. Every change needs unit tests.
2. **Acceptance tests against the demo account** (`TestAcc*` tests whose configuration sets
   `demo = true`) run against the public TransIP demo account. The demo account is free, needs no
   credentials and cannot change anything real. CI runs these against every supported Terraform version.
3. **Acceptance tests against your own account** need real credentials (`TRANSIP_ACCOUNT_NAME` and
   `TRANSIP_PRIVATE_KEY`) and extra environment variables that name the objects they may touch, such as
   `TRANSIP_ACC_VPS_NAME` or `TRANSIP_ACC_FIREWALL_VPS_NAME`. Each such test skips itself, with a message
   naming what it needs, unless those variables are set. CI never runs them.

`make testacc` runs every `TestAcc*` test, so it runs tiers 2 and 3 together. With only `TF_ACC=1` set,
the tier 3 tests skip themselves. Once you export your own credentials and a `TRANSIP_ACC_*` object
name, they change that real object, so point them at a VPS or domain that exists only for testing.

### Billable tests

Some acceptance tests order, upgrade or cancel resources that **cost real money** at TransIP (a VPS, a
product upgrade, a domain). These are gated a second time by `TRANSIP_ACC_BILLABLE=1`.

- Never set `TRANSIP_ACC_BILLABLE=1` unless you mean to pay for what the test creates, on an account
  that is yours.
- VPS product upgrades cannot be undone through the API. A test that upgrades a VPS leaves it on the
  larger product until it is cancelled.
- CI never sets `TRANSIP_ACC_BILLABLE`, and pull requests must not change that.
- Maintainers do not expect contributors to run billable tests. If your change needs one, say so in the
  pull request and a maintainer decides whether to run it.

When you add a test that creates a billable resource, use this gate:

```go
if os.Getenv(resource.EnvTfAcc) == "" || os.Getenv("TRANSIP_ACC_BILLABLE") != "1" {
	t.Skip("orders a billable VPS: set TF_ACC=1, TRANSIP_ACC_BILLABLE=1 and TransIP credentials to run")
}
```

`test_mode = true` (`TRANSIP_TEST_MODE=1`) makes TransIP validate requests without executing them. It is
useful for manual checks, but it is not a replacement for the gate above.

## Provider design rules

These rules are what set this provider apart. Pull requests that break them will be asked to change.

- **Update in place.** Use `RequiresReplace` only where the TransIP API truly cannot change a field, and
  add a comment that names the API reason.
- **Billable or one-way operations fail safe.** Reject downgrades and other impossible changes at plan
  time with a clear diagnostic instead of planning a replacement. Destroying something that costs money
  or cannot be recovered (a domain, a VPS) must be explicit.
- **Import for everything.** Every resource supports `terraform import` and `import` blocks, with a test.
- **Stay close to `aequitas/transip`.** Keep resource and attribute names compatible with the community
  provider where that is sensible, and record every difference in the migration table in the README.
- **Docs come from the schema.** Write `MarkdownDescription` on every attribute and add an example under
  `examples/`, then run `make generate`. CI fails if `docs/` is out of date.

## Pull requests

1. Fork the repository and create a branch from `main`.
2. Make your change with tests, then run `make fmt lint test generate`.
3. Commit using [Conventional Commits](#commit-messages).
4. Open a pull request and fill in the template. Link the issue it closes.

A maintainer reviews every pull request. CI must be green before merge. `main` only accepts merge
commits, so keep each commit meaningful; you don't need to squash, but do clean up "fix typo" commits
before review if you can.

**For maintainers merging a pull request:** release-please also reads the merge commit's body, and
GitHub fills that body with the pull request title, so every `feat:` or `fix:` would appear twice in
the changelog. When you merge, replace the commit message (title `Merge pull request #N`, body
`See the individual commits.`), or merge through the API with `commit_title` and `commit_message`
set the same way.

### Commit messages

Commits and pull request titles follow [Conventional Commits](https://www.conventionalcommits.org).
[release-please](https://github.com/googleapis/release-please) reads them to choose the next version and
write [`CHANGELOG.md`](CHANGELOG.md), so the type matters:

| Type | Use for | Release effect |
| --- | --- | --- |
| `feat:` | A new resource, data source, attribute or behaviour | Minor version (while below 1.0), listed under Added |
| `fix:` | A bug fix | Patch version, listed under Fixed |
| `deps:` | Go module updates (Dependabot uses this) | Patch version, listed under Dependencies |
| `docs:` | Documentation only | None |
| `test:`, `refactor:`, `chore:`, `ci:`, `build:` | Everything else | None |

Mark a breaking change with `!` (for example `feat!: rename vps_name to name`) and explain it in a
`BREAKING CHANGE:` footer. Breaking changes to released resources need a migration note in the README.

Examples:

```text
feat: add transip_dns_record resource
fix: keep firewall rules in TransIP's canonical port form
docs: explain the demo account in the provider guide
```

### Releases

Only maintainers release. release-please keeps a release pull request open on `main`; merging it tags the
version and publishes it to the Terraform Registry. See [Releasing](README.md#releasing) in the README.

## License

By contributing you agree that your contributions are licensed under the
[Mozilla Public License 2.0](LICENSE), the same license as the project.
