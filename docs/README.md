# Documentation

Reverse-engineering notes for the BMCs that `ipmi-connect` talks to. Examples use `<bmc>` for the BMC's address.

| Document | Contents |
| :--- | :--- |
| [protocols.md](protocols.md) | Wire formats: Avocent APCP/BEEF packets, Dell AppWeb API, ATEN RFB |
| [dell-c6220.md](dell-c6220.md) | Dell C6220 II deep dive: auth flow, JNLP tokens, video engine, keepalives |
| [supermicro-x8dtl-6f.md](supermicro-x8dtl-6f.md) | Supermicro X8DTL-6F deep dive: CGI quirks, RFB auth, virtual media, power |
| [supermicro-aspeed.md](supermicro-aspeed.md) | Supermicro A1SRi-2558F (ASPEED AST2400) and similar boards: TLS 1.2 web UI, the "KVM SSL" port, the AST2100 (0x57) video payload |
| [lenovo-rd450x.md](lenovo-rd450x.md) | Lenovo RD450X (AMI MegaRAC): TLS/plaintext port selection, IVTP console and IUSB virtual media |

## Tested hardware & firmware

| | Dell PowerEdge C6220 II | Supermicro X8DTL-6F |
| :--- | :--- | :--- |
| BMC SoC | ASPEED AST2300 (ASIC type 7) | Winbond/Nuvoton WPCM450 (ARM926EJ-S) |
| Firmware | `2.62.5` (May 21 2015) | `0313` / `3.13` (Jan 02 2014), tag `BL_SUPERMICRO_X7SB3_2014-01-02_B` |
| Firmware vendor | Avocent MergePoint Embedded | ATEN |
| Host | C6220 II, BIOS 2.10.0 | X8DTL-6F, Intel 5500 / Dual LGA1366 |
| Web server | Mbedthis-Appweb 2.4.2 (HTTPS 443) | lighttpd 1.4.23 (HTTP 80, HTTPS 443) |
| TLS | TLSv1 only, `DHE-RSA-AES256-SHA` | TLSv1 only, `AES256-SHA` |
| KVM | TCP 7578 (APCP) | TCP 5900 (RFB) |
| Virtual media | TCP 7578 (AVMP) | TCP 623 (RMCP/USB) or CIFS/HTTP share |
| Default user | `root` | `root` |

Boards tried by a contributor on a later version; login, video and keyboard verified on each. Power commands, mouse and virtual media were not exercised.

| Board | BMC SoC | ATEN firmware | Web | KVM |
| :--- | :--- | :--- | :--- | :--- |
| Supermicro A1SRi-2558F | ASPEED AST2400 | `2.23` (reports product `X10SEAA-LN4F`), viewer `iKVM__V1.69.25` | lighttpd, TLS 1.2 only (`ECDHE-RSA-AES256-GCM-SHA384`) | TCP 5900 (RFB) and, with "KVM SSL", RFB inside TLS on 3520 |
| Supermicro X9SRi-3F / X9SRE-3F | Nuvoton WPCM450 | `3.20` (2014-11-17) | HTTPS on a non-default port (6443) | TCP 5900 (RFB) |
| Supermicro H8SGL-F | Nuvoton WPCM450 | `3.20` (product ID `0xa711`) | HTTPS 443 | TCP 5900 (RFB) |
