## What and why

<!-- What does this change, and why? Link the issue: "Closes #123". -->

## How it was tested

<!-- Unit tests, demo-account acceptance tests, manual checks. Paste plan output where it helps. -->

- [ ] `make test` passes
- [ ] `make lint` passes
- [ ] `make generate` run and `docs/` committed

## Checklist

- [ ] The PR title follows [Conventional Commits](https://www.conventionalcommits.org) (`feat:`, `fix:`, `docs:` ...)
- [ ] New or changed attributes update in place, or the `RequiresReplace` is commented with the API reason
- [ ] Billable or irreversible operations are gated (plan-time errors, `TRANSIP_ACC_BILLABLE` for tests)
- [ ] New resources support import and have an example under `examples/`
- [ ] Differences from `aequitas/transip` are added to the migration table in the README
- [ ] No credentials, account names or real IP addresses in code, tests or output
