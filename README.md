# ipmi-connect

A browser console for legacy Dell (Avocent, iDRAC7 and iDRAC8), Supermicro (ATEN) and compatible AMI MegaRAC (IVTP/IUSB) server BMCs. One Go binary brings video, keyboard, mouse, power control and virtual media to a browser tab on supported boards.

![The ipmi-connect console showing a Linux host with a virtual CD attached](docs/images/console.png)

## Why

I have a couple of older servers whose BMCs only offer a Java Web Start (`.jnlp`) remote console. Every time I needed the console I had to find yet another workaround to get an old Java running, with old TLS settings, just to see a screen. It irritated me enough to do something about it.

ipmi-connect talks to the BMCs' own KVM and virtual media protocols directly and shows the console in your browser. No Java, and no messing with browser TLS settings. It now works really well for me, virtual media included: I've booted OS installers over it.

## Screenshots

| Virtual media | Power control |
| :---: | :---: |
| ![Virtual media panel with a Debian ISO attached as a CD](docs/images/virtual-media.png) | ![Confirmation dialog for a hard reset](docs/images/power-confirm.png) |

## Supported hardware

It has been tested on the three boards I own. Other BMCs running the same firmware families may work, but I can't promise anything.

**Got a different board?** I'd love a PR that makes it work, even partly. You test on your hardware, and I'll keep it working. See [CONTRIBUTING.md](CONTRIBUTING.md).

| | Dell PowerEdge C6220 II | Dell PowerEdge R230 | Supermicro X8DTL-6F |
| :--- | :--- | :--- | :--- |
| BMC | ASPEED AST2300, Avocent firmware 2.62.5 | iDRAC8 firmware 2.86, Enterprise licence | Winbond WPCM450, ATEN firmware 3.13 |
| KVM protocol | Avocent APCP, two TLS sockets on 7578 | Avocent APCP, two TLS sockets on 5900 | ATEN RFB 3.8 on 5900 |

| Feature | Dell C6220 | Dell R230 (iDRAC8) | Supermicro |
| :--- | :--- | :--- | :--- |
| Login / clean logout | Works | Works | Works |
| Live video | Works (Go ASPEED decoder, verified frame-for-frame against Aspeed's reference) | Works (Go DVC decoder) | Works (Go Hermon decoder) |
| Keyboard | Works (USB HID) | Works (USB HID) | Works (USB HID) |
| Mouse | Works | Works (absolute position and buttons verified in System Setup) | Works (absolute position and buttons verified on hardware) |
| Macros (Ctrl+Alt+Del, F-keys…) | Works | Implemented | Implemented |
| Power control | Works | Works (status and hard reset verified) | Status verified; commands over the KVM socket or `ipmi.cgi` |
| Virtual media | Works: ISO on CD/DVD (booted an installer), IMG on removable or floppy (read-write), Create Image, transfer graph, USB reset | ISO on CD verified (booted from it); needs the iDRAC's virtual media attach mode set to Attached or Auto-attach | Works: ISO on CD, IMG on removable or floppy (read-write), Create Image (blank or from a folder), all verified byte-exact on hardware; one drive at a time, see known issues |

The console also has typed paste (send your clipboard as keystrokes), screenshots, scaling and fullscreen with keyboard lock.

**AMI MegaRAC (IVTP/IUSB).** This backend implements KVM (video, keyboard, mouse and macros), virtual media (read-only ISO, read-only or writable floppy/removable IMG), and in-band chassis power status and control for compatible firmware. Power controls include orderly shutdown, and the browser reports BMC command failures. The power indicator tracks chassis state separately. The AMI backend does not yet implement virtual media USB reset. ISO attachment and ejection over TLS were verified on a real BMC; sector reads were tested against fake peers. See the [AMI MegaRAC compatibility notes](docs/ami-megarac.md).

A contributor has also tried these Supermicro boards. Login, live video and the keyboard worked on all of them; the ASPEED board is described in [docs/supermicro-aspeed.md](docs/supermicro-aspeed.md).

| Board | BMC | ATEN firmware | Notes |
| :--- | :--- | :--- | :--- |
| A1SRi-2558F | ASPEED AST2400 | 2.23, `iKVM__V1.69.25` viewer | TLS 1.2 web UI, "KVM SSL" on, AST2100 video encoding; power status verified |
| X9SRi-3F / X9SRE-3F | Nuvoton WPCM450 | 3.20 (2014-11-17) | Web UI on a non-default port |
| H8SGL-F | Nuvoton WPCM450 | 3.20 | AMD Opteron board |

**Other Dell servers that probably work.** The R230 support covers the iDRAC8 firmware family, so other 13th-generation PowerEdge servers with iDRAC8 should work the same way. That's the R330, R430, R530, R630, R730, R730xd, R830 and R930, the T130, T330, T430 and T630, the M630 and FC630 blades, and the C6320. 12th-generation servers with iDRAC7 (R320, R420, R520, R620, R720, R720xd, R820, T320, T420, T620, M620) use the same protocols. Only the R230 has been tested. The iDRAC's virtual console needs an Enterprise licence, and virtual media needs its attach mode set to Attached or Auto-attach. If you try one of these, please open an issue or PR saying how it went.

## How to run

You need Go 1.27.2 or newer.

```bash
go install github.com/mhamzahkhan/ipmi-connect/cmd/ipmi-connect@latest

export IPMI_CONNECT_PASSWORD='your BMC password'
ipmi-connect 192.0.2.10                     # logs in as root and opens the console in your browser
ipmi-connect 192.0.2.20 -u admin --no-browser   # just print the console link
ipmi-connect 192.0.2.30:6443 -u admin           # web UI on a non-default port; KVM ports are unchanged
```

Or build from a clone with `make build`, which writes `bin/ipmi-connect`.

The console runs at `http://127.0.0.1:8080` (or the next free port). The vendor is detected automatically; force it with `--type dell|supermicro|ami`. Credentials come from flags, then environment variables, then defaults:

| | Flag | Environment | Default |
| :--- | :--- | :--- | :--- |
| User | `-u` | `IPMI_CONNECT_USER` | `root` |
| Password | `-p` | `IPMI_CONNECT_PASSWORD` | interactive prompt |

Prefer the environment variable or the prompt over `-p`, because flags are visible in the process list.

### AMI MegaRAC (IVTP/IUSB)

```bash
ipmi-connect 192.0.2.40 --type ami -u admin   # HTTPS and TLS
ipmi-connect 192.0.2.40 --type ami -u admin --allow-insecure-channels   # send web credentials over HTTP
```

AMI defaults to HTTPS for login, console launch (JNLP), and logout, and to TLS for KVM and virtual media. `--allow-insecure-channels` explicitly switches the AMI web session to HTTP on port 80 and skips the HTTPS trust prompt. **This sends your credentials and session tokens in plaintext.** A web port supplied in `<host>:<port>` is used with either scheme.

With the flag, KVM uses its plaintext port only when the launch JNLP says `-kvmsecure 0`; virtual media uses its plaintext ports only when it says `-vmsecure 0`. The services are independent, so a BMC can use TLS for KVM and plaintext for media. Missing or invalid settings keep TLS, and all TLS connections still verify certificates. Use `--type ami` if AMI KVM offers only plaintext because Dell also uses port 7578. TLS failures never trigger a plaintext retry.

| Service | TLS port | Plaintext port |
| :--- | ---: | ---: |
| Web session (login, JNLP, logout) | 443 | 80 |
| KVM | 7582 | 7578 |
| Virtual CD | 5124 | 5120 |
| Virtual floppy | 5126 | 5122 |
| Virtual removable disk | 5127 | 5123 |

### First run: trusting the BMC

The first time you connect to a BMC over HTTPS, ipmi-connect shows its certificate (subject, issuer, validity and SHA-256 fingerprint) and asks whether to trust it, before any password is sent. These BMCs use self-signed certificates and often require obsolete TLS, which the same question covers. A yes is saved in `trust.json` under your config directory (`~/.config/ipmi-connect/` on Linux, `~/Library/Application Support/ipmi-connect/` on macOS) and later runs do not ask. If the certificate changes, ipmi-connect refuses to connect and prints the new fingerprint.

For unattended runs, where there is no terminal to answer on, pass the decision on the command line:

```bash
ipmi-connect 192.0.2.10 --trust-fingerprint 3F:A2:...:9C --allow-legacy-tls   # the SHA-256 the first run printed
```

`--trust-fingerprint` (repeatable) pins a certificate and saves it; for a web certificate that changed it replaces the old pin, so the old certificate is no longer trusted. `--allow-legacy-tls` allows obsolete TLS for that run only. With AMI's HTTP mode, use `--trust-fingerprint` if a KVM or virtual media TLS certificate needs a pin. Dell and Supermicro still require HTTPS trust before login even with `--allow-insecure-channels`; on Dell, the flag permits a KVM channel that offers no TLS.

Press Ctrl+C to exit. ipmi-connect logs out of the BMC first, because the Dell allows only **one** console session; an unclean exit locks you out until the BMC times the session out.

## Use at your own risk

This is a hobby project, provided as is, with no warranty. If you use it, you do so at your own risk, and I'm not responsible for any damage or data loss it causes.

Be aware that it can power-cycle and reset servers, and that virtual media can write to disk images. Only use it on hardware you own or are allowed to manage, and try it on something unimportant first.

## Security

These BMCs predate modern TLS, so use ipmi-connect on a trusted management network.

- BMC certificates are pinned on first use (see [First run](#first-run-trusting-the-bmc)), so a different certificate later is refused. The first connection is only as safe as your check of the fingerprint. Many BMCs ship the same factory certificate: every Dell C6220 I've tested presents Avocent's, whose private key is in the firmware, so a pin on it proves less than a pin on a certificate generated per BMC. The TLS is still 1.0 with old ciphers.
- Supermicro KVM and virtual media are not encrypted on most firmware. The screen and keystrokes travel in plain RFB unless the firmware's "KVM SSL" option is on, in which case the KVM session runs inside TLS (checked against the same pins); virtual media uses RC4 under a fixed key published in the vendor client. Your password is not sent on these channels: they use one-time tickets from the web session.
- Any AMI service using plaintext exposes its session token and traffic to the network. AMI verifies each TLS service certificate with the same trust policy as HTTPS.
- The local console listens on 127.0.0.1 only. API and WebSocket requests need a per-run token, obtained through the one-time code in the launch link, and cross-site requests are refused.

## How it was built

This was entirely vibe coded, and I'm not ashamed of it lol. Without AI it would never have got done.

I used two models and switched between them. I generally prefer Claude Opus 5.5 (in [Claude Code](https://claude.com/claude-code)), but I only have the Pro plan and kept running out of tokens, so I also used Gemini 3.8 Flash (in [Antigravity](https://antigravity.google)).

Gemini did the reverse engineering, using [REA](https://github.com/morluto/rea) to work out the protocols from the vendors' viewer applets and BMC firmware. Claude did the refining and optimising, and fixed the mistakes Gemini made.

The hardware verification status is listed above, and the protocol notes are in [docs/](docs/README.md). No vendor code is included; see [NOTICE](NOTICE).

## Similar projects

Other tools do some of this, but none did everything I wanted: both of my boards, in a browser, with virtual media from local files.

| Project | What it does | Why it didn't fit |
| :--- | :--- | :--- |
| [smkvm](https://github.com/glennswest/smkvm) | Native macOS console for ATEN iKVM (X8/X9/X10) | macOS only; no virtual media |
| [modern-idrac-client](https://github.com/the-curve-consulting/modern-idrac-client) | Go client and console for Dell iDRAC6/7/8/9 | iDRACs only; its virtual media and power control need Redfish; no Supermicro |
| [idrac-6-rs](https://github.com/SeineEloquenz/idrac-6-rs) | Java-free iDRAC6 console via a VNC bridge | iDRAC6 only; no virtual media or power control |
| [idrac-kvmclient](https://github.com/Informatic/idrac-kvmclient) | Python iDRAC KVM client with a VNC proxy | iDRAC only; virtual media listed as missing |
| [noVNC ATEN fork](https://github.com/kelleyk/noVNC) | noVNC with ATEN iKVM support | Video and input only; last updated in 2017 |
| [chicken-aten-ikvm](https://github.com/thefloweringash/chicken-aten-ikvm) | macOS VNC viewer with ATEN iKVM support | macOS only; no virtual media |
| [drac-kvm](https://github.com/PaulMaddox/drac-kvm) | Launcher for Dell's Java viewers | Still needs Java |

## Future plans

Help with any of these is welcome; open an issue to say you're picking one up.

- Load BMC credentials from HashiCorp Vault
- An easy way to switch between servers
- A hosted option: run it in a container on your network, sign in with OAuth, and connect to any of your BMCs from the browser
- Screen recording
- Serial over LAN (SOL)

## Contributing

PRs are welcome, and you don't need my hardware to send one. Support for other boards and firmware is the most useful thing you can add, followed by fixes and good bug reports.

[CONTRIBUTING.md](CONTRIBUTING.md) has the details: how to send a PR, the code layout, testing, and the clean-room rules (no vendor code or files). In short: run `make` before you send it, keep it to one topic, and say what you tested on real hardware.

## Known issues

- Supermicro: while the BMC's own web-UI media mount is active, it has one free virtual media slot, so a second drive is refused with "slots are full or busy".
- `--port` is accepted for compatibility but ignored.

## Credits

- [REA](https://github.com/morluto/rea), the agent-driven reverse-engineering toolkit used to work out the protocols
- Eclypsium's [USBAnywhere](https://github.com/eclypsium/USBAnywhere) research, whose published Supermicro virtual media capture gave the test vectors
- ASPEED's [aspeed_codec](https://github.com/AspeedTech-BMC/aspeed_codec), the reference video decoder the Go decoder is ported from
- [a5m0](https://github.com/a5m0)'s [fork](https://github.com/a5m0/ipmi-connect), source of the certificate pinning, fuzz targets, hardening fixes, the docked type-text panel and other improvements
- The projects in [Similar projects](#similar-projects), used as references to cross-check protocol details (no code was copied)
- Libraries: [coder/websocket](https://github.com/coder/websocket), [go-diskfs](https://github.com/diskfs/go-diskfs) and [golang.org/x/term](https://pkg.go.dev/golang.org/x/term)

## License

Apache License 2.0; see [LICENSE](LICENSE) and [NOTICE](NOTICE). The ASPEED video decoder in `internal/aspeed/` and the derived [AMI video policies](internal/ami/video_policy.go) stay under the Mozilla Public License 2.0; see [internal/aspeed/LICENSE](internal/aspeed/LICENSE).

ipmi-connect is an independent project, not affiliated with or endorsed by Dell, Vertiv (Avocent), ATEN, Supermicro, AMI or ASPEED. Their names are used only to describe compatibility; see [NOTICE](NOTICE) for the trademark details.
