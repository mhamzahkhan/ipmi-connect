## [0.6.0](https://github.com/mhamzahkhan/ipmi-connect/compare/v0.5.0...v0.6.0) (2026-12-23)

### Features

* **release:** publish Windows amd64 and arm64 binaries ([#26](https://github.com/mhamzahkhan/ipmi-connect/issues/26)) ([f7c293a](https://github.com/mhamzahkhan/ipmi-connect/commit/f7c293a65cab677eed42d13b979673abe9db60c5))

## [0.5.0](https://github.com/mhamzahkhan/ipmi-connect/compare/v0.4.0...v0.5.0) (2026-12-22)

### Features

* add AMI MegaRAC KVM and virtual media support ([#25](https://github.com/mhamzahkhan/ipmi-connect/issues/25)) ([f297bb2](https://github.com/mhamzahkhan/ipmi-connect/commit/f297bb2d931c85ae500e3848b92e65bf6691d6c7))

## [0.4.0](https://github.com/mhamzahkhan/ipmi-connect/compare/v0.3.1...v0.4.0) (2026-12-15)

### Features

* support Dell iDRAC7/8 (PowerEdge 12th/13th gen, tested on an R230) ([#19](https://github.com/mhamzahkhan/ipmi-connect/issues/19)) ([9a68c9d](https://github.com/mhamzahkhan/ipmi-connect/commit/9a68c9d3fdebe9381811a4889eb80f1e3c852a6d))
* verify BMC certificates, asking on first use ([#23](https://github.com/mhamzahkhan/ipmi-connect/issues/23)) ([6690592](https://github.com/mhamzahkhan/ipmi-connect/commit/6690592eefff01a27783b4ef05fb8c94e07583e2))

### Bug Fixes

* build with Go 1.27.5, drop checkout credentials, scan for vulnerabilities, lock the release tooling ([#22](https://github.com/mhamzahkhan/ipmi-connect/issues/22)) ([d386322](https://github.com/mhamzahkhan/ipmi-connect/commit/d386322d5d9afdd74fcabf17bf31efdf92375662))
* **ui:** secondary button styles, dark selects and a docked type-text panel ([#20](https://github.com/mhamzahkhan/ipmi-connect/issues/20)) ([0748b12](https://github.com/mhamzahkhan/ipmi-connect/commit/0748b12cfb14a8c74815f75ddd121924d70b497c))
* working Ping stat, capped Dell web reads, no hidden files in disk images ([#21](https://github.com/mhamzahkhan/ipmi-connect/issues/21)) ([f31efb9](https://github.com/mhamzahkhan/ipmi-connect/commit/f31efb990ce379945139ca5140917a65c4e5b112))

## [0.3.1](https://github.com/mhamzahkhan/ipmi-connect/compare/v0.3.0...v0.3.1) (2026-11-30)

### Bug Fixes

* **supermicro:** time out a stalled TLS handshake on the KVM SSL port ([#11](https://github.com/mhamzahkhan/ipmi-connect/issues/11)) ([19a08f6](https://github.com/mhamzahkhan/ipmi-connect/commit/19a08f678937e935955f4de825e979db5fa04f90)), closes [#9](https://github.com/mhamzahkhan/ipmi-connect/issues/9)

## [0.3.0](https://github.com/mhamzahkhan/ipmi-connect/compare/v0.2.2...v0.3.0) (2026-11-30)

### Features

* **supermicro:** support ASPEED-based boards (AST2100 video, KVM SSL, TLS 1.2 GCM) ([#9](https://github.com/mhamzahkhan/ipmi-connect/issues/9)) ([97d3e06](https://github.com/mhamzahkhan/ipmi-connect/commit/97d3e06f8513565166d3738cafa9838190693c2b))

## [0.2.2](https://github.com/mhamzahkhan/ipmi-connect/compare/v0.2.1...v0.2.2) (2026-11-30)

### Bug Fixes

* **dell:** log the KVM address without the web port ([#10](https://github.com/mhamzahkhan/ipmi-connect/issues/10)) ([8fb6286](https://github.com/mhamzahkhan/ipmi-connect/commit/8fb628634bb17803bc338a921d591ba1e0eff804)), closes [#8](https://github.com/mhamzahkhan/ipmi-connect/issues/8)
* dial KVM and virtual media on the bare host when a web port is given ([#8](https://github.com/mhamzahkhan/ipmi-connect/issues/8)) ([409ef0e](https://github.com/mhamzahkhan/ipmi-connect/commit/409ef0eac267e28596f07d202f39832999ab1c44))

## [0.2.1](https://github.com/mhamzahkhan/ipmi-connect/compare/v0.2.0...v0.2.1) (2026-11-27)

### Bug Fixes

* **atenvm:** bound reads that Execute returns as one buffer ([466cd80](https://github.com/mhamzahkhan/ipmi-connect/commit/466cd80c96b0b8d352cbfbddc2328ce000952821))
* **atenvm:** handle truncated READ TOC and MODE SENSE(10) CDBs ([6dd3a9a](https://github.com/mhamzahkhan/ipmi-connect/commit/6dd3a9ad6021941e9d451afa910205431cd14d70))
* **atenvm:** read large frame payloads as their bytes arrive ([45e0a0c](https://github.com/mhamzahkhan/ipmi-connect/commit/45e0a0c4248869de84c738d2d4d86425ae4bdad1))
* **dell:** drop video frames of implausible geometry ([6d362d1](https://github.com/mhamzahkhan/ipmi-connect/commit/6d362d10d0d7553c53a0aacfaaccb80eeb6c5bce))
* quote the remaining request strings in log lines ([b2031b6](https://github.com/mhamzahkhan/ipmi-connect/commit/b2031b618e71780f75527f5055abb1255acc6004))
* **supermicro:** allocate at most one picture per framebuffer update ([e3c48b9](https://github.com/mhamzahkhan/ipmi-connect/commit/e3c48b9b4f8406fdd252e61cbaa24cff8d93ed38))
* **supermicro:** cap total framebuffer update size ([37439d4](https://github.com/mhamzahkhan/ipmi-connect/commit/37439d4e207c8a480996480a7b18d46e4eb2ef34))
* **supermicro:** reject implausibly long JNLP KVM tokens ([8f6df52](https://github.com/mhamzahkhan/ipmi-connect/commit/8f6df52e3bb0365ac0d1a40716a7459ed1885e25))
* **supermicro:** ride out host-reboot outages and reclaim keyboard/mouse control ([e2aae33](https://github.com/mhamzahkhan/ipmi-connect/commit/e2aae3347099b4a8e0d06867718c387827e362a3))
* **vmedia:** refuse an image file replaced since it was added ([0475a45](https://github.com/mhamzahkhan/ipmi-connect/commit/0475a45fb30d4d0e682f9ca5335a753838ff02bc))
* **web:** quote the macro name in its log line ([b3890e2](https://github.com/mhamzahkhan/ipmi-connect/commit/b3890e2e4bf29aa264bbaa5c66731a424af512d0)), closes [#11](https://github.com/mhamzahkhan/ipmi-connect/issues/11)

## [0.2.0](https://github.com/mhamzahkhan/ipmi-connect/compare/v0.1.0...v0.2.0) (2026-10-18)

### Features

* **cli:** add -v/--version flag ([6fe429a](https://github.com/mhamzahkhan/ipmi-connect/commit/6fe429a3d660911aa4c631cd6ae7a6222f37a2a1))

### Bug Fixes

* **ci:** gate release on CI, harden renovate automerge, and add buildinfo fallback ([08d7034](https://github.com/mhamzahkhan/ipmi-connect/commit/08d7034862a59088de4355c575d2efe479e62df3))
* **ci:** use golangci-lint v2 and fix flaky atenvm detach test ([fdbe112](https://github.com/mhamzahkhan/ipmi-connect/commit/fdbe1120b13a36ca14797858a27bf64c12cc3169))
