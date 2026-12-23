# Changelog

## [0.3.0](https://github.com/rknightion/rfc6035-2otel/compare/v0.2.2...v0.3.0) (2026-12-23)


### ⚠ BREAKING CHANGES

* use the shared exporter names from the Weaver registry ([#387](https://github.com/rknightion/rfc6035-2otel/issues/387))

### Features

* use the shared exporter names from the Weaver registry ([#387](https://github.com/rknightion/rfc6035-2otel/issues/387)) ([dca72c7](https://github.com/rknightion/rfc6035-2otel/commit/dca72c7fb32fb1b7b74a9aa58b7353a9eea20bb5))


### Bug Fixes

* **ci:** accept a single dashboard in the GitSync check ([#381](https://github.com/rknightion/rfc6035-2otel/issues/381)) ([314a0de](https://github.com/rknightion/rfc6035-2otel/commit/314a0dee7abbe0093400dab77970541a9eb8da24))
* **ci:** publish the dashboard to the synced GitSync folder ([#379](https://github.com/rknightion/rfc6035-2otel/issues/379)) ([1ac7d34](https://github.com/rknightion/rfc6035-2otel/commit/1ac7d34853bb5bae2f25278a4d6ddcfad6882027))

## [0.2.2](https://github.com/rknightion/rfc6035-2otel/compare/v0.2.1...v0.2.2) (2026-12-21)


### Bug Fixes

* bound SIP listener work and tidy report field handling ([#362](https://github.com/rknightion/rfc6035-2otel/issues/362)) ([e3c5f10](https://github.com/rknightion/rfc6035-2otel/commit/e3c5f1037dd03d226863f8b210f77918dad7811e))
* **deps:** build with Go 1.27.5 for GO-2026-7052/7051/7038 ([#301](https://github.com/rknightion/rfc6035-2otel/issues/301)) ([cb0c786](https://github.com/rknightion/rfc6035-2otel/commit/cb0c786783546f70a2e769ce5e9cc8447addb6b6))

## [0.2.1](https://github.com/rknightion/rfc6035-2otel/compare/v0.2.0...v0.2.1) (2026-11-30)


### Bug Fixes

* **alerts:** label rules domain=observability so they route to IRM ([79beaf1](https://github.com/rknightion/rfc6035-2otel/commit/79beaf1cec6ccd557873dff71fd8463c7878ef9b))
* **ci:** repin rknightion/.github refs to v1.9.7 so Renovate can track them ([c8ccc82](https://github.com/rknightion/rfc6035-2otel/commit/c8ccc82098344aa61b8e8dcfeab88e2f9064f9ce))
* declare docs social card ([010bf6a](https://github.com/rknightion/rfc6035-2otel/commit/010bf6a4ff66955f92619bb293b49758de197895))
* **deps:** build with Go 1.27.4 ([#132](https://github.com/rknightion/rfc6035-2otel/issues/132)) ([150b7f6](https://github.com/rknightion/rfc6035-2otel/commit/150b7f6fcd38cc82b2290e67f9630546d15fd9bd))
* **deps:** Go 1.27.2, golang.org/x/net v0.60.0 and golangci-lint v2.14.0 for the stdlib and HTTP/2 fixes ([24bffac](https://github.com/rknightion/rfc6035-2otel/commit/24bffac16ec84f4f9d7941b651f0d9c191011123))
* **deps:** update opentelemetry to v1 ([#70](https://github.com/rknightion/rfc6035-2otel/issues/70)) ([9bce9d2](https://github.com/rknightion/rfc6035-2otel/commit/9bce9d295d415cb9c26d108ba9d0ecc32068e8a0))
* **deps:** update x/net for image security checks ([965505d](https://github.com/rknightion/rfc6035-2otel/commit/965505df4077ae7801bf08734477b200423c5d68))

## [0.2.0](https://github.com/rknightion/rfc6035-2otel/compare/v0.1.1...v0.2.0) (2026-08-13)


### Features

* **grafana:** add operational dashboard ([951cc2d](https://github.com/rknightion/rfc6035-2otel/commit/951cc2dd6f2afbe8b53481a69372315e1129f978)), closes [#21](https://github.com/rknightion/rfc6035-2otel/issues/21) [#22](https://github.com/rknightion/rfc6035-2otel/issues/22)


### Bug Fixes

* **ci:** align broker action contract ([23731cb](https://github.com/rknightion/rfc6035-2otel/commit/23731cbdb37d49e0b5023eebc7c33dde35b67102))
* **ci:** guard privileged manual dispatches ([66935b3](https://github.com/rknightion/rfc6035-2otel/commit/66935b3a3e932c992524fe07f01649763994d0fe))
* **grafana:** normalize alert readback defaults ([fae5290](https://github.com/rknightion/rfc6035-2otel/commit/fae5290a558505ead4f8cafe431d1a554bfcfaa7))
* **grafana:** separate rule inventory from manifests ([ccd0d60](https://github.com/rknightion/rfc6035-2otel/commit/ccd0d60d1fea5c4eb08000bbec58ceccb1257843))

## [0.1.1](https://github.com/rknightion/rfc6035-2otel/compare/v0.1.0...v0.1.1) (2026-08-12)


### Bug Fixes

* preserve build-info series name ([1259341](https://github.com/rknightion/rfc6035-2otel/commit/125934174e6c409ffbeb4f0389570ee73689e258)), closes [#18](https://github.com/rknightion/rfc6035-2otel/issues/18)

## 0.1.0 (2026-08-12)


### Features

* add collector self-observability signals ([4d264c6](https://github.com/rknightion/rfc6035-2otel/commit/4d264c68b5bc8ab530c7e394355af788da7ea43b)), closes [#5](https://github.com/rknightion/rfc6035-2otel/issues/5)
* add secure UDP Helm chart ([fceae20](https://github.com/rknightion/rfc6035-2otel/commit/fceae205c6c664ebc9a7eae8f942e2aedc38eb66)), closes [#10](https://github.com/rknightion/rfc6035-2otel/issues/10)
* complete Phase 1 project parity ([fda5313](https://github.com/rknightion/rfc6035-2otel/commit/fda53132af2fe053f51c70b1892852125ebb104c)), closes [#8](https://github.com/rknightion/rfc6035-2otel/issues/8) [#9](https://github.com/rknightion/rfc6035-2otel/issues/9) [#15](https://github.com/rknightion/rfc6035-2otel/issues/15)
* freeze rfc6035 signal contract ([d05f2d7](https://github.com/rknightion/rfc6035-2otel/commit/d05f2d7fc7c8631350d5abbfbb8cd25a5ab577b0)), closes [#4](https://github.com/rknightion/rfc6035-2otel/issues/4)
* parse measured Poly pre-standard reports ([206c6f1](https://github.com/rknightion/rfc6035-2otel/commit/206c6f1f01137a934462f8218cac98b6165f9cf6))
* ship RFC 6035 OTLP collector ([25f9b4d](https://github.com/rknightion/rfc6035-2otel/commit/25f9b4d954be9f7077dd9f07ff2654f4d9db6391)), closes [#2](https://github.com/rknightion/rfc6035-2otel/issues/2)


### Bug Fixes

* keep dialect enum parser-owned ([8763e9c](https://github.com/rknightion/rfc6035-2otel/commit/8763e9c8c17ae8c23eb46ea8253c5cd3631a4bfe))
* pin first release version ([973853c](https://github.com/rknightion/rfc6035-2otel/commit/973853cd37508c447cf77017a348c6a2f271da49)), closes [#6](https://github.com/rknightion/rfc6035-2otel/issues/6)

## Changelog

All notable changes to rfc6035-2otel will be documented here.
