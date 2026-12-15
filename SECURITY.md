# Security policy

## Supported versions

The provider is in early development. Security fixes land on `main` and ship in the next release. Only
the latest release is supported; upgrade to it before reporting.

## Reporting a vulnerability

**Do not open a public issue, pull request or discussion for a security problem.**

Report it privately through GitHub:
[**Report a vulnerability**](https://github.com/spinehq/terraform-provider-transip/security/advisories/new)
(the *Security* tab, then *Report a vulnerability*). Only the maintainers can see the report.

Please include:

- the provider version and Terraform or OpenTofu version
- what an attacker could do, and under which conditions
- steps or a minimal configuration that reproduce it
- whether the issue is already public

You can expect an acknowledgement within 5 working days and an assessment within 14 days. We will keep
you informed while we work on a fix, agree a disclosure date with you, and credit you in the advisory
unless you prefer otherwise.

## Scope

In scope: this provider's code and release artifacts, for example:

- TransIP private keys or access tokens leaking into logs, plan output, state or error messages
- tokens requested with more access or a longer lifetime than documented
- a plan that hides a billable or destructive action
- problems in the release signing or build pipeline

Out of scope:

- vulnerabilities in the TransIP API or control panel itself. Report those to TransIP.
- vulnerabilities in Terraform, OpenTofu or the `gotransip` SDK. Report those upstream (we're happy to
  help coordinate if the provider is affected).
- secrets in Terraform state. State always holds sensitive values; protect it with an encrypted backend.

## Handling credentials safely

- Store the private key outside your configuration, for example with `file(...)` or the
  `TRANSIP_PRIVATE_KEY` environment variable, and never commit it.
- Use `read_only = true` for configurations that only read data.
- If a key may have leaked, revoke it in the TransIP control panel under *Account > API* and create a new
  one.
