# AMI MegaRAC (IVTP/IUSB)

This backend targets AMI MegaRAC firmware that uses IVTP for console video
and HID input and IUSB for virtual media on the ports below. `--type ami`
selects it explicitly. Auto-detection checks TCP 7582 before Dell's TCP 7578;
a plaintext-only AMI KVM needs explicit selection.

| Endpoint | Default (TLS) | Plaintext port (when permitted) |
| :--- | ---: | ---: |
| BMC web API (login, JNLP, logout) | 443 | 80 |
| IVTP KVM | 7582 | 7578 |
| IUSB CD/DVD | 5124 | 5120 |
| IUSB floppy | 5126 | 5122 |
| IUSB removable disk | 5127 | 5123 |

The web API uses HTTPS by default. `--allow-insecure-channels` switches
login, console launch and logout to HTTP and skips the HTTPS trust probe.
**HTTP sends credentials and session tokens in plaintext.** Supplying
`<host>:<port>` overrides the web port for either scheme.

With the flag, `-kvmsecure 0` in the launch JNLP permits plaintext IVTP, and
`-vmsecure 0` permits plaintext IUSB. The two settings are independent. If a
setting is secure, missing, invalid or repeated, that service uses TLS. All
TLS endpoints still use ipmi-connect's certificate policy; use
`--trust-fingerprint` to pin a service certificate when using an HTTP web
session. Port numbers in the JNLP do not override the fixed ports above. A
TLS failure never triggers a plaintext retry.

If mapping a CD fails with `connection refused` on 5124 and the BMC
advertises `-vmsecure 0`, enable Media Encryption on the BMC and start a
new session, or restart with `--allow-insecure-channels` to use port 5120.
With `-kvmsecure 1`, video and input still use TLS on 7582.

## Web session and console

On the reference firmware, the web server loads the certificate configured
in the BMC web UI. The dedicated KVM port is served by a separate TLS
proxy whose default configuration points at the factory certificate. Media
ports using the same proxy can also present that certificate. Check each
fingerprint independently; replacing the HTTPS certificate need not change
the other services' certificates.

The client posts form credentials to `/rpc/WEBSES/create.asp`, then fetches
`/Java/jviewer.jnlp` with the returned `SessionCookie`. The launch request
allocates a video session; its `-kvmtoken` is used on both IVTP and IUSB.
The client does not execute or download the viewer. Closing the console
closes media sockets and logs out at `/rpc/WEBSES/logout.asp`.

An IVTP message starts with an eight-byte little-endian header: 16-bit opcode,
32-bit payload length and 16-bit status. The server sends session acceptance
(23), the client replies with connection complete (58) and then validate (18).
After a successful validation reply (19), the client sends resume (6).
Keepalive is opcode 57; a video refresh request is opcode 5.

Video messages (25) begin with a little-endian 16-bit fragment number.
The low 15 bits are sequential from zero and the high bit marks the last
fragment. The complete frame starts with an 86-byte header. Destination
geometry is at offsets 13 and 15, with the chroma mode at 55 and compressed
size at 69. The ASPEED decoder holds the image across frame updates. IVTP HID
messages (1) wrap USB keyboard reports or absolute mouse reports in IUSB. The
pointer is scaled to 0–32767 using the current frame dimensions.

## Chassis power

Power actions travel on the active KVM connection as opcode 35 with an empty
body. The header status selects the action: 0 forces power off, 1 powers on,
2 cycles power, 3 performs a hard reset, and 5 requests an orderly shutdown.

The client uses opcode 34 with a zero status and no body to ask for chassis
state. An incoming opcode 34 uses the low byte of the header status: 0 is
`OFF`, 1 is `ON`, and other values are `UNKNOWN`. The client queries at
startup, every 15 seconds, and immediately after sending an action. It then
queries once a second for 30 seconds. State becomes `UNKNOWN` on disconnect
or after 30 seconds without a status update.

Opcode 36 reports the result of a command in the low byte of its header
status: zero means success; other values report BMC failure. The reported
result gives no assurance that the host transitioned to another power state.
The client sends each action once. If there is no reply, it reports an
unknown result and waits for the outstanding reply before allowing another
action on the same connection. Reply bodies are not used for either status
or command results.

## Virtual media

The existing image manager uses one IUSB connection per mapped drive. Each
starts with a type-5 IUSB header and a token authentication payload (`0xf2`);
the BMC acknowledges with `0xf1` and success status 1. The dedicated port
determines the drive type even for floppy and removable disks.

IUSB has a fixed 32-byte header. The client sends 32 at offset 10, but the
BMC can leave that byte zero in an authentication acknowledgement. In both
cases the length at offset 12 counts only payload bytes. The
mass-storage command starts at payload offset 9. Replies echo the command
envelope and packet instance and sequence, then append any data-in bytes.
Both payload offsets 0 and 25 contain the length of the appended data; the
BMC uses offset 25 for delivery to the host. A transfer is limited to 128 KiB.
WRITE data is taken from the end of the request. The reply echoes the entire
request payload, including those bytes, with both data lengths zero: there
are no additional data-in bytes. Only addressed sectors of a writable IMG
can be modified. ISO media is always read-only. A guest eject is acknowledged
before the drive socket is closed; the browser's eject action closes its
socket directly.

## Compatibility and verification

This integration was exercised against in-process HTTP, HTTPS, IVTP and IUSB peers
and synthetic ASPEED video. On a MegaRAC BMC, HTTP login and JNLP retrieval
were followed by a successful read-only ISO attachment and ejection over
TLS on port 5124, independently of the KVM handshake. The host issued no
reads during that check. Sector reads were verified against fake peers.
Chassis power commands, status updates and result handling were tested against
fake IVTP peers only. The client does not yet implement USB reset or separately
encrypted AMI video payloads. Opening another IUSB connection remaps the
image; it is not known to make the host re-enumerate the USB device while
preserving all mappings.
