# Mini DNS Server (Go)

A tiny, dependency-free DNS server written in Go. It listens on a UDP port,
reads DNS queries, looks the requested name up in a small JSON "zone" file, and
answers with a valid DNS `A` response (or `NXDOMAIN` if unknown).

This is meant as a learning project and a lightweight, single-binary DNS
responder for small/homelab/edge setups.

---

## 1. Project layout

```
/tmp/test/
├── main.go      # the server (standard library only)
├── go.mod       # module definition (no external deps)
├── zones.json   # domain -> IPv4 mapping (20 sample entries)
└── dnsserver    # compiled binary (after `go build`)
```

- **zones.json** — a flat JSON object where keys are domain names and values are
  IPv4 addresses. This *is* your "zone file".
- **main.go** — parses DNS messages by hand (no `miekg/dns` dependency) and
  crafts replies byte-by-byte.
- **go.mod** — declares the module; uses only the Go standard library.

---

## 2. What is a DNS request?

DNS is a simple request/response protocol that normally runs over **UDP** port 53
(recursion, retries, and large answers use TCP, but we only handle UDP here).

A DNS **query** (the client → server message) looks like this on the wire:

```
+--+--+--+--+--+--+--+--+--+--+--+--+--+--+--+--+
|                      ID                       |  2 bytes: random, echoed back
+--+--+--+--+--+--+--+--+--+--+--+--+--+--+--+--+
|QR| Opcode |AA|TC|RD|RA| Z|        RCODE        |  2 bytes: flags
+--+--+--+--+--+--+--+--+--+--+--+--+--+--+--+--+
|                    QDCOUNT                    |  2 bytes: # questions (usually 1)
+--+--+--+--+--+--+--+--+--+--+--+--+--+--+--+--+
|                    ANCOUNT                    |  2 bytes: # answers (0 in a query)
+--+--+--+--+--+--+--+--+--+--+--+--+--+--+--+--+
|                    NSCOUNT                    |  2 bytes: # authority records
+--+--+--+--+--+--+--+--+--+--+--+--+--+--+--+--+
|                    ARCOUNT                    |  2 bytes: # additional records
+--+--+--+--+--+--+--+--+--+--+--+--+--+--+--+--+
|                     QUESTION                  |  QNAME + QTYPE + QCLASS
+--+--+--+--+--+--+--+--+--+--+--+--+--+--+--+--+
```

- **Header** is always the first **12 bytes**.
- **QNAME** is the domain name encoded as a sequence of labels: each label is a
  1-byte length followed by that many bytes, terminated by a `0x00` length
  (the root). Example `example.com` → `7 example 3 com 0`.
- **QTYPE** (2 bytes) is the record type. `1` = `A` (IPv4). `28` = `AAAA`, etc.
- **QCLASS** (2 bytes) is almost always `1` = `IN` (Internet).

---

## 3. What is a DNS response?

The server sends back a message with the **same 12-byte header** (but with the
`QR` bit set to 1 to mean "this is a response") plus:

1. The **question section** copied verbatim from the query.
2. An **answer section** (one or more resource records) when the name exists.

A resource record (RR) for an `A` answer contains:

```
NAME     2 bytes  -> 0xC00C : a "pointer" back to offset 12 (the question name)
TYPE     2 bytes  -> 0x0001 (A)
CLASS    2 bytes  -> 0x0001 (IN)
TTL      4 bytes  -> seconds the answer may be cached (we use 60)
RDLENGTH 2 bytes  -> length of RDATA (4 for an IPv4 address)
RDATA    N bytes  -> the raw IPv4 address, e.g. 93.184.216.34
```

### The `0xC00C` compression trick
Instead of repeating the domain name in the answer, DNS lets you point at a name
that already appeared in the packet. `0xC0` (top two bits `11`) marks a pointer,
and the lower 14 bits are the byte offset. `0xC00C` = offset `12` = the start of
the question section. This keeps responses small and valid.

### Flags we set in the response
- `QR = 1` — this is a response.
- `AA = 1` — Authoritative Answer (we are the source of truth for our zones).
- `RD = 1` — Recursion Desired (copied from the query so clients are happy).
- `RA = 1` — Recursion Available.
- For unknown names we set `RCODE = 3` (NXDOMAIN) and `ANCOUNT = 0`.

---

## 4. How the server crafts the response (logic)

For every UDP datagram received:

1. **Validate** the header is at least 12 bytes and has `QDCOUNT >= 1`.
2. **Parse the QNAME** from offset 12 by walking labels until a zero length.
   We lowercase and strip a trailing `.` so lookups are case-insensitive.
3. **Read QTYPE** (we only answer `A`; everything else is treated as "no answer").
4. **Build the reply:**
   - Copy `ID` (so the client matches the reply to its query).
   - Copy the question bytes exactly.
   - If the name is in `zones.json` **and** the stored value is a valid IPv4,
     append one answer RR (`0xC00C` name, type A, class IN, TTL 60, 4-byte IP).
   - Otherwise set `RCODE = 3` (NXDOMAIN) with zero answers.
5. **Send** the reply back to the client's address.

That's the whole protocol surface we implement — enough to be a real, valid
authoritative DNS responder for `A` records.

---

## 5. Using the project

Build and run:

```bash
cd /tmp/test
go build -o dnsserver .
./dnsserver                 # listens on udp :5353 (default)
./dnsserver -addr :5354     # override the listen address
```

Query it (here using `:5354` because port 53/5353 may be taken by system
services like avahi):

```bash
dig @127.0.0.1 -p 5354 example.com A
dig @127.0.0.1 -p 5354 github.com A +short
dig @127.0.0.1 -p 5354 does-not-exist.invalid A   # -> NXDOMAIN
```

Add or change records by editing `zones.json` and restarting:

```json
{
  "myhost.lan": "192.168.1.50",
  "service.lan": "192.168.1.51"
}
```

> For production use on port 53 you would run as root (or with `CAP_NET_BIND_SERVICE`)
> and point your resolver/client at this server's IP.

---

## 6. Code walkthrough (`main.go`)

- **`loadZones(path)`** — reads `zones.json`, unmarshals into a `map[string]string`,
  and normalizes keys to lowercase + no trailing dot so lookups are forgiving.

- **`main()`** — parses the `-addr` flag, loads zones, opens a UDP socket with
  `net.ListenUDP`, and loops on `ReadFromUDP`. Each datagram is passed to
  `handleRequest`, and the result is written back with `WriteToUDP`.

- **`handleRequest(req, zones)`** —
  - Checks the 12-byte header, copies `ID` and `QDCOUNT`.
  - Calls `readQName` to extract the requested name and the offset where the
    question ends.
  - Reads `QTYPE`.
  - Builds the response header + copied question.
  - If `QTYPE == 1 (A)` and the name resolves, sets `ANCOUNT = 1` and appends the
    answer RR with the 4-byte IP from `net.ParseIP(...).To4()`.
  - Else sets `RCODE = 3` (NXDOMAIN).

- **`readQName(msg, off)`** — walks DNS labels (length-prefixed chunks) until the
  terminating zero-length label, joining them with `.`. Returns the name and the
  offset just past the QNAME so the caller can read QTYPE/QCLASS.

The code deliberately avoids any third-party DNS library; everything is plain
byte slicing with `encoding/binary` for big-endian integers. That keeps the
binary tiny and the dependency tree empty.

---

## 7. Why a project like this instead of CoreDNS or BIND?

**BIND** and **CoreDNS** are industry-grade, battle-tested servers. They support
recursion, forwarding, caching, zone transfers (AXFR/IXFR), DNSSEC, TCP, EDNS,
views, plugins, metrics, and much more. For an ISP, enterprise, or public resolver
they are the right tool.

A 200-line single-binary server like this is a better fit when you need:

- **A static, authoritative "hosts file" over DNS** for a LAN, homelab, or
  container/edge network.
- **Zero dependencies / minimal attack surface** — no plugins, no config language,
  no zone-transfer machinery to misconfigure.
- **Tiny footprint** — one static binary, a few MB of RAM, instant startup.
- **Full understandability** — you can read and audit the entire server in minutes.

Trade-offs you accept:

- No recursion/forwarding (it only answers for names in its JSON).
- No TCP fallback, DNSSEC, EDNS, or caching beyond the client-side TTL.
- No hot reload (restart to apply `zones.json` changes).
- Only `A` records (easy to extend to `AAAA`, `CNAME`, `TXT` by adding RR builders).

For "I just want `printer.lan` to resolve to `192.168.1.50`", this is simpler,
safer, and easier to reason about than deploying and securing BIND or CoreDNS.
For anything resembling a real public DNS infrastructure, use the big tools.

---

## 8. Ideas to extend

- Add `AAAA`, `CNAME`, `TXT` RR builders (same shape as the `A` builder).
- Reload `zones.json` on `SIGHUP` instead of requiring a restart.
- Reply to `PTR` (reverse) queries from an `ip -> name` map.
- Add a tiny HTTP endpoint to edit records at runtime.
- Add TCP support for large responses (copy the same parse/encode logic).
