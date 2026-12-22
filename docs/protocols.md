# IPMI Wire Protocol Specifications

This document defines the wire-level packet structures, opcodes, and sequence diagrams for the proprietary protocols used by Dell (Avocent) and Supermicro (ATEN) BMCs.

---

## 1. Dell Avocent APCP Protocol (Port 7578)

The Avocent Proprietary Communication Protocol (APCP) operates over **TCP Port 7578** and requires **two concurrent sockets**:
- **Socket 1 (Control & Input)**: Handshake channel mode `0x03`
- **Socket 2 (Video Stream)**: Handshake channel mode `0x04`

### 1.1 Dual-Channel Connection & Activation Sequence

```mermaid
sequenceDiagram
    participant Client
    participant Ctrl as Dell Control (Port 7578 Mode 3)
    participant Video as Dell Video (Port 7578 Mode 4)

    Note over Client,Ctrl: 1. Control Handshake & Auth
    Client->>Ctrl: APCP Greeting (Mode 3, 53B)
    Ctrl-->>Client: APCP Response (53B)
    Client->>Ctrl: TLS 1.0 Handshake (TLS_RSA_WITH_AES_256_CBC_SHA)
    Client->>Ctrl: cb Packet (ID 258, 217B): userToken, passToken, shared_session=0
    Ctrl-->>Client: yb Packet (ID 0x8305, 115B): status=0, ApplianceSessionToken

    Note over Client,Video: 2. Video Handshake & Auth
    Client->>Video: APCP Greeting (Mode 4, 53B)
    Video-->>Client: APCP Response (53B)
    Client->>Video: TLS 1.0 Handshake
    Client->>Video: dc Packet (ID 1, 16B): clientRandom, ApplianceSessionToken
    Video-->>Client: ac Packet (ID 132, 16B): status=0

    Note over Client,Ctrl: 3. Video Activation Sequence
    Client->>Ctrl: fb(true) (ID 782, 16B): Enable video display
    Client->>Ctrl: y(1024, 768) (ID 770, 16B): Set video dimensions
    Client->>Ctrl: p() (ID 772, 16B): Activate pipeline

    Note over Client,Video: 4. Real-time Video Streaming Loop
    loop Every Video Frame
        Video-->>Client: ib Packet (0xDEADBEEF, ID 134, Aspeed Bitstream)
        Client->>Video: eb Video ACK (BEEF, ID 0, 16B, ack_count)
    end
```

### 1.2 Handshake Packet Byte Map (53 Bytes)

| Offset | Type | Field Name | Description |
| :---: | :---: | :--- | :--- |
| `0x00 - 0x03` | `char[4]` | `Magic` | ASCII string `"APCP"` (`0x41 0x50 0x43 0x50`) |
| `0x04 - 0x07` | `uint32` (BE) | `Length` | Packet length (`0x00000035` = 53 bytes) |
| `0x08 - 0x09` | `uint16` (BE) | `MessageType` | `0x0100` (Handshake Request) |
| `0x0A - 0x0B` | `uint16` (BE) | `Code` | Reserved (`0x0000`) |
| `0x0C` | `uint8` | `ChannelMode` | `0x03` = Control / Auth / Input, `0x04` = Video KVM Console |
| `0x0D` | `uint8` | `MajorVersion` | `0x02` (Client major version) |
| `0x0E` | `uint8` | `MinorVersion` | `0x22` = 34 (Client minor version) |
| `0x0F` | `uint8` | `Reserved` | `0x00` |
| `0x10 - 0x13` | `uint32` (BE) | `Capabilities` | Bit 0: Plain (`1`), Bit 2: TLS (`4`) -> `0x00000005` |
| `0x14` | `uint8` | `NonceLength` | `0x20` = 32 bytes |
| `0x15 - 0x34` | `byte[32]` | `ClientNonce` | 32 cryptographically random bytes |

### 1.3 Control Channel Authentication (`cb` Packet - ID 258)
- Total length: 217 bytes.
- Header: Magic `"BEEF"` (4 bytes), ID `0x0102` (258, 2 bytes), Length `217` (2 bytes).
- Payload:
  - Byte 0: `len(user)`
  - Bytes 1..96: UTF-8 user token string (padded to 96 bytes)
  - Byte 97: `len(password)`
  - Bytes 98..193: UTF-8 password token string (padded to 96 bytes)
  - Bytes 194..201: 8 zero bytes
  - Byte 202: Port (`1`)
  - Byte 203: Channel (`0`)
  - Bytes 204..207: Client random uint32 BE
  - Byte 208: `shared_session` flag: **MUST BE 0**!

### 1.4 Video Channel Authentication (`dc` Packet - ID 1)
- Total length: 16 bytes.
- Header: Magic `"BEEF"`, ID `0x0001` (1), Length `16`.
- Payload:
  - Bytes 0..3: Client random uint32 BE (matching `cb` packet)
  - Bytes 4..7: `ApplianceSessionToken` from `yb` packet response

### 1.5 Video Stream Framing (`ib` Packet - ID 134)
- **Magic**: `0xDEADBEEF` (`0xDE 0xAD 0xBE 0xEF`)!
- Packet ID: `0x0086` (134)
- Payload:
  - Byte 0: Mode (e.g. `5`). `mode420 = Mode & 1` (`1` = YUV420, `0` = YUV444)
  - Bytes 1..3: Packed 12-bit tile coordinates (`X = n3 >> 12 & 0xFFF`, `Y = n3 & 0xFFF`)
  - Bytes 4..5: Tile Height (rows)
  - Bytes 6..7: Tile Width (columns)
  - Byte 8: Flags (bit 0 = `isFirstChunk`, bit 1 = `isUpdate`)
  - Byte 11: Quantization table selectors (`selector = b & 0x0F`, `adv_selector = (b >> 4) & 0x0F`)
  - Bytes 12..: ASPEED compressed bitstream bytes

### 1.6 Video ACK (`eb` Packet - ID 0)
- Sent on Video Channel for each received video packet (`ib`).
- Header: `"BEEF"` + `uint16(0)` + `uint16(16)`
- Payload: `[0x01, 0, 0, 0, 0, 0, 0, 0]`
- **Quirk**: Payload byte 0 is the batch count of acknowledged packets (`1`), **not** a cumulative sequence counter. If treated as a cumulative counter modulo 256, sending `0` on the 256th packet causes the AST2300 engine to pause/stall.

### 1.7 Control Channel Heartbeat (`q` Packet - ID 1024 / `0x0400`)
- **CRITICAL WATCHDOG PREVENTION**: The AST2300 Avocent BMC firmware runs a strict 30-second inactivity watchdog on Channel Mode 3 (Control). If no packet is received for 30 seconds, the BMC sends EOF and terminates the entire KVM session and video stream.
- Sent every 5 to 10 seconds on the **Control Channel** (Mode 3):
  - Header: `"BEEF"` + `uint16(1024)` (`0x0400`) + `uint16(16)`
  - Payload: `[0, 0, 0, 0, 0, 0, 0, 0]` (8 zero bytes)
- In addition, the client must continuously read from the Control Channel in the background to drain capability and status notifications emitted by the BMC.

### 1.8 Video Frame Refresh (`p` Packet - ID 772 / `0x0304`)
- Header: `"BEEF"` + `uint16(772)` (`0x0304`) + `uint16(16)`
- Payload: `[0, 0, 0, 0, 0, 0, 0, 0]` (8 zero bytes)
- Direction: Client -> Control Channel (Mode 3)
- Purpose: Sent upon client connection or when the host screen has remained static for 15s. Forces the ASPEED AST2300 hardware video engine to emit a fresh full-frame bitstream chunk on Mode 4, preventing the 60-second idle disconnect on static BIOS screens.

### 1.9 Safe TCP Framing Over TLS
When framing packets over TCP/TLS (`BEEF` / `0xDEADBEEF` headers):
- **Never** set a timeout directly on `io.ReadFull(conn, header)` for a multi-byte header. If a timeout occurs after reading 1-3 bytes, those bytes are permanently discarded, offsetting the 8-byte framing on subsequent reads (`unexpected video frame magic 0x00000090`).
- **Safe Framing Rule**: Read the 1st byte with the caller's idle timeout. If it times out, 0 bytes were consumed and stream alignment is preserved. Once the first byte arrives, extend the deadline to a generous 3 seconds to read the remaining 7 header bytes and the payload.

### 1.10 Frame Reassembly & Alpha Channel
- **Multi-packet Chunking**: The AST2300 splits large frames (e.g. 720x400 full frame = 19,056 bytes) across multiple `ib` packets (e.g., Pkt 0: 8192 bytes, Pkt 1: 3568 bytes, Pkt 2: 7296 bytes).
- **Boundary Detection**: `pkt.Flags & 1 != 0` indicates the start of a new frame. When accumulating continuation chunks (`pkt.Flags & 1 == 0`), an adaptive 40ms read timeout safely identifies the end of the frame without relying on fragile packet size heuristics.
- **Alpha Masking**: The ASPEED hardware bitstream only encodes YUV luminance/chrominance channels. The software decoder must explicitly enforce full opacity (`A = 255` / `|= 0xFF000000`), or the HTML5 canvas renders translucent pixels that blend into dark grey backgrounds.

### 1.11 Remote Input (Control Channel)
- **Mouse (`jc`, ID 513 / 0x0201)**:
  - Header: `"BEEF"` + `uint16(513)` + `uint16(16)`
  - Payload: `[0, button_mask, X_hi, X_lo, Y_hi, Y_lo, wheel_hi, wheel_lo]`
- **Keyboard (`e`, ID 512 / 0x0200)**:
  - Header: `"BEEF"` + `uint16(512)` + `uint16(16)`
  - Payload: `[0, isDown ? 0 : 1, hidCode_hi, hidCode_lo, 0, 0, 0, 0]` (Standard USB HID key codes)

### 1.12 Dell AppWeb HTTP Power Control & Session Management
- **Power Action (`POST /data?ST1=<token>&set=pwState:<CODE>`)**:
  - Crucial requirement: `ST1` CSRF token MUST precede `set=pwState:...` in the URL query string.
  - Header: `Content-Type: application/x-www-form-urlencoded`
  - Header: `ST2: <token>`
  - Body: empty string (`""`)
  - Codes (IPMI Chassis Control): `0` = Off, `1` = On, `2` = Power Cycle, `3` = Hard Reset, `4` = NMI, `5` = ACPI Shutdown
- **Session Keepalive (`POST /data/keepGUISessionAlive?ST1=<token>`)**:
  - Prevents the AppWeb WebGUI session from timing out.
  - Header: `Content-Type: application/x-www-form-urlencoded`, Header: `ST2: <token>`.
- **Power State Polling (`POST /data?ST1=<token>&get=pwState,`)**:
  - Returns `<root><pwState>1</pwState><status>ok</status></root>`. Mandatory trailing comma on `pwState,`.

### 1.13 iDRAC7/8 differences (tested on a PowerEdge R230, iDRAC8 firmware 2.86)

iDRAC7/8 speak the same APCP as the C6220, with these differences.

**Detection.** `GET /cgi-bin/discover` needs no login and answers `<ENDPOINTTYPE>iDRAC8</ENDPOINTTYPE>` (or `iDRAC7`). The KVM runs on port 5900, which on its own would look like ATEN.

**Web session.** `POST /data/login` returns the tokens in its reply, `<forwardUrl>index.html?ST1=<hex>,ST2=<hex></forwardUrl>`, and `index.html` no longer carries them. `viewer.jnlp` wants ST1 inside the parentheses, after a window title: `GET /viewer.jnlp(<host>@0@<title>@<epoch_ms>@ST1=<st1>)`. The C6220's form (`viewer.jnlp(<host>@0@<epoch_ms>)?ST1=<st1>`) returns a JNLP without credentials. The JNLP names `kmport=5900` and `vport=5900`; both sockets go to `kmport`. The APCP 2.34 greeting and 217-byte login are accepted. Power control (section 1.12) works unchanged.

**Video: DVC instead of ASPEED.** Video packets are IDs 129, 130, 131 and 138 (also 0x8601, 0x8602, 0x8603, 0x860A), Avocent's DVC run-length codec. Every one must be acknowledged with the Video ACK (section 1.6), or the BMC closes the video socket after about 20 to 30 seconds. The first DVC packet, and any change of packet ID, is answered on the control channel with `SetDVCColorDepth` (ID 1027 / `0x0403`, payload `[1, 0, 0, 0, 0, 0, 0, 0]`).

| ID | Colour mode | Literal pixel |
| :--- | :--- | :--- |
| 129 | 15-bit RGB | 2 bytes: `0RRRRRGG GGGBBBBB` after the marker bit; each channel shifted left 3 |
| 130 | 7-bit fixed palette | 1 byte: palette index |
| 131 | 7-bit grey | 1 byte: grey level shifted left 1 |
| 138 | 23-bit RGB (8/8/7) | 3 bytes; blue shifted left 1 |

The R230 sends 129 (15-bit) by default.

Payload header (12 bytes): `DE AD BE EF` marker, height (u16 BE), width (u16 BE), flags, three zero bytes. Flag bit 0 starts a frame (cursor to pixel 0), bit 1 ends it, and bit 2 appears on frames that repaint every pixel. A large frame spans several packets (`05, 04, ..., 06`). A small update fits in one (`03`, or `07` for a full repaint).

The command bytes drive one cursor across the picture, row by row, with no row breaks. Commands may span packets within a frame:

| Byte | Command |
| :--- | :--- |
| `000nnnnn` | No change: skip *run* pixels (they keep the previous frame) |
| `001nnnnn` | Repeat left: fill *run* pixels with the pixel left of the cursor (alpha-0 black at pixel 0) |
| `010nnnnn` | Copy above: copy *run* pixels from one row up, one pixel at a time and forwards, so runs longer than a row repeat it. On the first row it does nothing. |
| `011cbbbb` | Two-colour series: A is the pixel left of the cursor, B is the nearest earlier pixel that differs from A. Draw 4 pixels from `bbbb`, most significant first (1 = B). While `c` is set, each following byte draws 7 more from its low 7 bits, and its bit 7 says another follows. |
| `1vvvvvvv` | Literal pixel (table above) |

A *run* is the command's low 5 bits, extended by up to four following bytes that carry the same top three bits, 5 bits each, least significant first. In the two 7-bit modes every run has 2 added.

**Virtual media.** It uses the same path as the C6220. The one-time credentials come from 0x0427 / 0x8434 on the control channel, and the AVMP channel (APCP mode 2, version 0.0) opens on `kmport`. Login, drive info, CD mapping and reads are unchanged. Two differences:

- The BMC sends heartbeats (0x0400 or 0x8400), some framed with `APCP` instead of `AVMP` (same layout). The client answers each one with a heartbeat.
- While the iDRAC's virtual media attach mode (`iDRAC.VirtualMedia.Attached`) is `Detached`, VDISK_INFO lists its drives with type 0, and nothing can be mapped. Set it to `Attached` or `AutoAttach`. In Auto-attach mode the first VDISK_INFO of a session can still show type 0, before the drives appear.

---

## 2. Supermicro ATEN iKVM (modified RFB, port 5900)

Sources: the X8DTL-6F's own viewer, cross-checked with smkvm, noVNC's ATEN fork and chicken-aten.
Where they disagree, the vendor library for this firmware wins.

### 2.1 Getting a session

1. `POST /cgi/login.cgi` with `name=<user>&pwd=<password>` → `SID` cookie. A body containing
   `login_alert` means the login failed.
2. `GET /cgi/url_redirect.cgi?url_name=ikvm&url_type=jwsk` (fallback `url_name=man_ikvm`) with
   `Cookie: SID=…` → a JNLP. Its arguments are anchored on the host argument: host, **one-time
   token**, the same token, unused, KVM port. Firmware with "KVM SSL" adds `1` and a TLS port.
   Tokens are single use: fetch a new JNLP for every connection.
3. `GET /cgi/logout.cgi` ends the web session **and kicks the KVM session**, so log out last.

### 2.2 Handshake

```mermaid
sequenceDiagram
    participant C as Client
    participant B as BMC :5900
    B-->>C: "RFB 003.008\n"
    C->>B: same 12 bytes
    B-->>C: u8 n, n security types (0x10 = ATEN)
    C->>B: 0x10 (else the last type offered)
    B-->>C: 24-byte challenge (ignored)
    C->>B: token[24] ‖ token[24], NUL-padded, max 23 chars each
    B-->>C: u32 result (0 = OK; else u32 len + reason)
    C->>B: ClientInit 0x00
    B-->>C: ServerInit + 12-byte ATEN trailer
    C->>B: 0x37 (mouse info), full FramebufferUpdateRequest
```

The ServerInit width, height and pixel format are placeholders. The trailer is 4 unused bytes, a
u32 session id, and four flags: video allowed, keyboard/mouse allowed, kick allowed, virtual
media allowed. The client never sends SetPixelFormat or SetEncodings.

### 2.3 Server messages

| Type | Body |
| :--- | :--- |
| `0x00` | FramebufferUpdate: pad, u16 count, then per rect u16 x, y, w, h, s32 encoding, u32 frame mode, u32 length, data |
| `0x04` | Cursor: five u32 (x, y, w, h, type); type 1 adds a u32 and a w×h×2 bitmap |
| `0x16` | Keep-alive, 1 byte |
| `0x33` | 4 bytes |
| `0x35` | Keyboard info (2) + mouse info (3) |
| `0x37` | Mouse info: encryption flag, mouse mode, power status (3 bytes on this firmware, 2 on later X9) |
| `0x39` | Privilege notice: u32 a, u32 b, 256-byte text; a=1, b=4 means another user has control |
| `0x3c` | Two u32 |

The rect width and height are the live resolution. `0xFD80×0xFE20` means the host has no video
signal; the BMC answers every update request instantly in that state, so do not reply, poll at
1 Hz instead. A 1×1 rect means another session holds the video.

### 2.4 Hermon video (encoding 0x59, or 0x00 on older firmware)

10-byte header: type (1 = raw full frame, else tiles), depth (0 = RGB555 little-endian, 2 bytes per
pixel; non-zero = RGB222, 1 byte per pixel), u32 BE tile count, u32 BE total length. Each tile is
4 unused bytes, row, column, then 16×16 pixels, placed at (col×16, row×16) and clipped at the
edges. Request the next update (`03 01 0000 0000 w h`) after each one received.

### 2.5 Client messages

All input messages are 18 bytes:

- **Key:** `04 00 down 00 00 <u32 BE USB HID usage> 00×9`.
- **Pointer:** `05 00 buttons <u16 x> <u16 y> 00×11` (left 1, middle 2, right 4, wheel 8/16).
  When the 0x37 reply sets the encryption flag, send `05 01` plus one AES-128-CBC block of
  `[buttons, x, y, 11 random bytes]`, key `2b7e151628aed2a6abf7158809cf4f3c`, IV `00…0f`.
- **Keep-alive:** `16 01` every 3 s.
- **Power:** `1a n` (0 off, 1 on, 2 reset, 3 soft off). Without a KVM session, use
  `POST /cgi/ipmi.cgi` with `POWER_INFO.XML=(1,N)` (IPMI chassis codes: 0 off, 1 on, 2 cycle,
  3 reset, 5 soft). `POWER_INFO.XML=(0,0)` returns `<POWER STATUS="ON"/>`.

## 3. AMI IVTP and IUSB

The web session logs in at `/rpc/WEBSES/create.asp`, requests `/Java/jviewer.jnlp`
with `SessionCookie`, and logs out at `/rpc/WEBSES/logout.asp`. Requesting the
JNLP allocates a video session; its `-kvmtoken` authenticates IVTP and IUSB.

| Service | Default TLS port | Default plaintext port |
| :--- | ---: | ---: |
| Web session | 443 | 80 |
| KVM | 7582 | 7578 |
| Virtual CD/DVD | 5124 | 5120 |
| Virtual floppy | 5126 | 5122 |
| Virtual removable disk | 5127 | 5123 |

The client probes HTTPS before sending credentials. With
`--allow-insecure-channels`, a refused or timed-out TCP connection allows
a credential-free HTTP probe. Some MegaRAC HTTP ports accept TCP but
ignore TLS. If TCP connects, both the modern and legacy TLS probes must
time out or receive a plaintext HTTP response before the client tries HTTP.
A TLS alert or certificate rejection stops the connection. Only a MegaRAC
login page or session API response enables HTTP login. An explicit web
port overrides either web default.

The client uses valid
`-kvmport`, `-cdport`, `-fdport` and `-hdport` values from the JNLP for
dedicated connections to the same BMC. Missing, invalid or repeated ports
use the defaults. With `--allow-insecure-channels`, `-kvmsecure 0` and
`-vmsecure 0` independently select plaintext for their respective service.
Without that flag, ports advertised for plaintext are ignored in favour of
the default TLS ports. The client maps one image per drive type at a time.

IVTP messages start with a little-endian header: 16-bit opcode, 32-bit
payload length and 16-bit status. After receiving acceptance (23), the client
sends connection complete (58) and validate (18); after successful validation
(19) it sends resume (6). Keepalive is opcode 57 and refresh is opcode 5.
HID messages (1) wrap USB reports in IUSB. Video messages (25) start with a
16-bit fragment index; bit 15 marks the final fragment. The assembled frame
starts with an 86-byte header: destination dimensions at offsets 13 and 15,
chroma mode at 55, and compressed size at 69.

Power requests use empty IVTP payloads. Opcode 34 queries state; the reply's
low status byte is 0 for off and 1 for on. Opcode 35 selects the action with
status 0 (off), 1 (on), 2 (cycle), 3 (hard reset), or 5 (orderly shutdown).
Opcode 36 reports the result, with status 0 for success. It does not report
the new power state or identify the command. After a five-second timeout
the result is unknown. Further power commands must wait for the late reply
or a new connection so that one command's reply cannot confirm another.

Each media drive opens its own IUSB socket. The client sends a type-5 header
with authentication command `0xf2`; the BMC replies with `0xf1` and success
status 1. IUSB headers are always 32 bytes, even when the acknowledgement
leaves the header-length byte at offset 10 unset. The little-endian length
at offset 12 counts only payload bytes. Replies echo the packet instance,
sequence and 12-byte SCSI command at payload offset 9. Bytes 21–24 carry
the result: all zeros for success, or 1 followed by the sense key, ASC and
ASCQ on failure. The sense remains available to REQUEST SENSE. Offsets 0
and 25 both carry the length of the appended data, zero on failure. WRITE
data is taken from the end of the request and echoed in the reply with
both data lengths zero. Transfers are limited to 128 KiB.

On a Lenovo ThinkServer RD450X with MegaRAC 2.43, the host read back
the CD, floppy and removable images with matching SHA-256 checksums.
On all three drives, READ(10) one block past the end returned CHECK
CONDITION with ILLEGAL REQUEST / logical block address out of range.
This check used read-only images and did not exercise writes.
