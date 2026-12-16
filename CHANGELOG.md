# Changelog

## [0.2.0](https://github.com/spinehq/terraform-provider-transip/compare/v0.1.0...v0.2.0) (2026-12-16)


### Added

* accept moved blocks from aequitas/transip resources ([d08d5ab](https://github.com/spinehq/terraform-provider-transip/commit/d08d5ab03dfc69d9a442928efc258ac4ec21e104))
* add whitelist_only_tokens to limit tokens to whitelisted IPs ([3a9cf7b](https://github.com/spinehq/terraform-provider-transip/commit/3a9cf7b6a22d08ff3dde21bcb9d3f64d02cfaf18))
* build a VPS from a snapshot with source_snapshot ([2570fb4](https://github.com/spinehq/terraform-provider-transip/commit/2570fb47114b124c2402d3e70df66fb7c22f369b))
* reject install arguments the operating system or flavour won't use ([382a611](https://github.com/spinehq/terraform-provider-transip/commit/382a611caaad34a0443697ea415a3f145737ed8a))
* transip_vps_snapshot resource and transip_vps_snapshots data source ([ea74d11](https://github.com/spinehq/terraform-provider-transip/commit/ea74d11ce3a824e5f703a7f958f490252fd6c5a5))


### Fixed

* don't let a configured OS label pass the source_snapshot check ([0738df3](https://github.com/spinehq/terraform-provider-transip/commit/0738df3b8f45e033815681fe1fa5c8144d2d4787))
* fail a move whose state can't be decoded, and test full carry-over ([a65bbf1](https://github.com/spinehq/terraform-provider-transip/commit/a65bbf1b3e19a73a43d5f0ee389bc54860c0b585))
* keep a slow snapshot untainted and clarify when the VPS stops ([7fece29](https://github.com/spinehq/terraform-provider-transip/commit/7fece29a1ece722038b4a11cf71a4d7afc3b74b7))
* keep real errors fatal while a new snapshot becomes active ([2790629](https://github.com/spinehq/terraform-provider-transip/commit/279062918f850401fe09e496f9f7cc462c5010b5))
* keep the install name of operating_system when TransIP reports a label ([7f042c1](https://github.com/spinehq/terraform-provider-transip/commit/7f042c17889726cb45737c107a856bc4250b3083))
* map an operating_system label already in state to the install name ([6436c21](https://github.com/spinehq/terraform-provider-transip/commit/6436c21817a605ce97410129d0bdc69c809efb48))
* reject a source_snapshot whose OS can't be shown to match ([10f97fa](https://github.com/spinehq/terraform-provider-transip/commit/10f97fab0e3f7c2dcf6dda8f311cc871fa8c8cbf))
* skip the restore when Create could not save the VPS ID ([ecc61b8](https://github.com/spinehq/terraform-provider-transip/commit/ecc61b83b63b773b2540fe9efad36cadbf2fc097))
* skip unknown install arguments and test the checks on replacement ([6a58e4f](https://github.com/spinehq/terraform-provider-transip/commit/6a58e4f166db93b31e5182c88171f0a30b7e2e31))
* tighten source_snapshot restores and install-only adoption ([ebefc65](https://github.com/spinehq/terraform-provider-transip/commit/ebefc65fffbdd843cf63f9bce4f4a5c428f9a017))

## 0.1.0 (2026-12-15)


### Added

* products, availability zones, vpss, domain, domains and sshkey data sources ([cef3bd3](https://github.com/spinehq/terraform-provider-transip/commit/cef3bd31709da68a04a739de5e4551ed77727c6e))
* provider skeleton, transip_vps data source and release pipeline ([90abf8b](https://github.com/spinehq/terraform-provider-transip/commit/90abf8b367eec69314c16fed5226207babd2df3b))
* rename the transip_vpss data source to transip_vps_list ([73ec872](https://github.com/spinehq/terraform-provider-transip/commit/73ec8723d6b8450917a9b81ac36538b9cbb13572))
* transip_dns_record resource with in-place updates ([ab5298f](https://github.com/spinehq/terraform-provider-transip/commit/ab5298fede4ad693b9ff3e89c36cf0b331f2957a))
* transip_domain resource that keeps the domain on destroy ([c6a6cdb](https://github.com/spinehq/terraform-provider-transip/commit/c6a6cdb15bb41e471f37572c07df17fe8042dd61))
* transip_sshkey resource with in-place description ([8f9bc8e](https://github.com/spinehq/terraform-provider-transip/commit/8f9bc8e151ff52fc48434f1b0b452da9386b76f5))
* transip_vps resource with in-place updates and upgrade-only products ([cea9027](https://github.com/spinehq/terraform-provider-transip/commit/cea9027ac065818d036667f1ce8b769c42caf254))
* transip_vps_firewall resource with in-place updates ([75f13b6](https://github.com/spinehq/terraform-provider-transip/commit/75f13b6741835d41b3ef4e63c26383dfaa0ca711))


### Fixed

* address review on docs, auth guard and acceptance coverage ([34477df](https://github.com/spinehq/terraform-provider-transip/commit/34477dfed1873b1eede9c3fb8a88222f1424ec35))
* address review on transip_vps cancellation, recovery hints and docs ([d47337c](https://github.com/spinehq/terraform-provider-transip/commit/d47337cf7bb22cf3eec67598a36a8ea84222e94c))
* bound polling without a deadline and guard zero retry policies ([8134d54](https://github.com/spinehq/terraform-provider-transip/commit/8134d5485a91f9e55bd0b64ac74a274dd7d0e34d))
* cancel domains once and use replaceable names in the example ([c9ffac6](https://github.com/spinehq/terraform-provider-transip/commit/c9ffac6ac654278f777f5fda9a53ca79e986a123))
* fall back to the configured retry.Default for zero policies ([3c2b262](https://github.com/spinehq/terraform-provider-transip/commit/3c2b26212cc343c2d6f7fb6ded550d967c3f4ba4))
* guard DNS renames onto existing sets and CNAME type changes ([1ea8112](https://github.com/spinehq/terraform-provider-transip/commit/1ea811241fe92182bf80f888c2764d310620553f))
* keep SSH in the vps_list example and tidy the catalog data sources ([62df4f5](https://github.com/spinehq/terraform-provider-transip/commit/62df4f5758224840b1da10b195fe55b9bda448ed))
* tighten retry semantics and firewall docs after review ([87428eb](https://github.com/spinehq/terraform-provider-transip/commit/87428eb3d01f39f47d1152e9c89dc7fac0b44aff))
* use valid test keys and a cloud-init VPS in the sshkey example ([1fadb62](https://github.com/spinehq/terraform-provider-transip/commit/1fadb6262c441e61b31989330ccfc015ab85f8cb))

## Changelog

All notable changes to this project are documented in this file. It is generated by
[release-please](https://github.com/googleapis/release-please) from
[Conventional Commits](https://www.conventionalcommits.org), with sections named after
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) (`feat` → Added, `fix` → Fixed,
`perf` → Changed). This project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

Don't edit released entries by hand. To change what the next release says, edit the release pull request.
