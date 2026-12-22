# Configuration

Skopos reads its configuration from environment variables only. It checks all of them at start and refuses to start if any is invalid, listing every problem at once.

The binary takes no flags. `skopos` starts the server; `skopos version` prints the version, the Go toolchain and the platform and exits. Any other argument is an error. The first log line of a start names the version as well.

- A variable that starts with `SKOPOS_` but is not listed here is an error, so that a typo cannot silently switch off a limit.
- A variable that is set but empty is an error. Unset it to use the default.
- Durations use Go syntax (`10s`, `2m`), must be greater than zero and at most one hour.
- Sizes are plain numbers of bytes.

## Roles and listeners

| Variable | Default | Meaning |
|---|---|---|
| `SKOPOS_ROLES` | `capture,ui` | Roles this process runs: `capture`, `ui` or both, separated by a comma. |
| `SKOPOS_CAPTURE_HTTPS_ADDR` | `:8443` | Listen address of the HTTPS capture listener, or `off`. See [TLS of the capture role](#tls-of-the-capture-role). |
| `SKOPOS_CAPTURE_HTTP_ADDR` | `off` | Listen address of the HTTP capture listener, such as `:8080`, or `off`. The capture role needs at least one of the two. |
| `SKOPOS_UI_ADDR` | `127.0.0.1:9090` | Listen address of the web UI. Must differ from the capture addresses. The container image sets `:9090`. |
| `SKOPOS_UI_HOSTS` | `localhost,127.0.0.1,::1` | Host names the web UI answers to, without a port, separated by a comma. Requests with any other `Host` header get `403`, which protects a UI on loopback against DNS rebinding. Add the name under which analysts reach the UI. |
| `SKOPOS_SHUTDOWN_TIMEOUT` | `10s` | How long running requests may take to finish after `SIGTERM` or `SIGINT`, together with writing the captured requests that still wait for the store. |

## Sign-in

| Variable | Default | Meaning |
|---|---|---|
| `SKOPOS_ADMIN_USER` | `admin` | User name. At most 64 bytes, no colon, no control characters. |
| `SKOPOS_ADMIN_PASSWORD` | unset | Password. Setting it enables HTTP Basic authentication for the web UI. At least 15 characters, at most 256 bytes, no control characters. |
| `SKOPOS_ADMIN_PASSWORD_FILE` | unset | Path of a file that holds the password, for Docker or Kubernetes secrets. One trailing line break is removed. Set either this or `SKOPOS_ADMIN_PASSWORD`, not both. |

**Start rule:** if the web UI listens on anything but loopback (`127.0.0.0/8`, `::1` or `localhost`) and no password is set, Skopos does not start. An address without a host, such as `:9090`, listens on every interface and is not loopback.

Failed sign-in attempts are throttled per client address (per `/64` network for IPv6): ten attempts at once, then one every 30 seconds. While a client is throttled, it gets `429` with `Retry-After`, even for correct credentials. A successful sign-in lifts the throttle. The client address is the address of the direct peer or, from a trusted proxy of the web UI, the client it reported (see [Trusted proxies](#trusted-proxies)). Behind a reverse proxy that is not configured as trusted, all clients share the proxy's address, and one of them can lock out the others.

Basic authentication sends the credentials with every request. Outside loopback, serve the UI over TLS, for example through a TLS-terminating reverse proxy. Signing out works only by closing the browser.

## Trusted proxies

Behind a reverse proxy or a load balancer, every request comes from the proxy's address, and the proxy names the client in a forwarding header. Skopos believes such a header only from a peer in a trusted range, and only the one field configured for the role; every other forwarding header, and every forwarding header from any other peer, stays captured data. Each role has its own ranges, because capture and web UI usually sit behind different proxies.

| Variable | Default | Meaning |
|---|---|---|
| `SKOPOS_CAPTURE_TRUSTED_PROXIES` | unset | Address ranges of the proxies in front of the capture listeners, in CIDR notation or as single addresses, separated by commas, such as `10.0.0.0/8,2001:db8::/32`. At most 64. |
| `SKOPOS_CAPTURE_PROXY_HEADER` | `X-Forwarded-For` | The field that names the client: `X-Forwarded-For`, `Forwarded` (RFC 7239, with the scheme and host from the element that names the client), or the name of a field that holds one address, such as `X-Real-IP` or `CF-Connecting-IP`. Needs `SKOPOS_CAPTURE_TRUSTED_PROXIES`. |
| `SKOPOS_CAPTURE_PROXY_FIELDS` | unset | With any header but `Forwarded`: `X-Forwarded-Proto`, `X-Forwarded-Host` or both, separated by a comma, to believe the scheme and host they name. Set it only for fields your proxy sets or removes in every request. Needs `SKOPOS_CAPTURE_TRUSTED_PROXIES`. |
| `SKOPOS_UI_TRUSTED_PROXIES` | unset | The same for the proxies in front of the web UI. The client they report is what the sign-in throttle counts. |
| `SKOPOS_UI_PROXY_HEADER` | `X-Forwarded-For` | The same for the web UI. Needs `SKOPOS_UI_TRUSTED_PROXIES`. |

- A range that covers every address (`0.0.0.0/0`, `::/0`) is refused, so that no setting means "believe anyone". So is a range with bits set beyond its prefix, such as `10.0.0.1/8`, which usually hides a typo, a zone, and an IPv4-mapped IPv6 range (give it as IPv4).
- A list such as `X-Forwarded-For` is read from the right, because each proxy appends the address it saw: addresses in a trusted range are skipped, and the first one that is not is the client. What a client wrote to the left of it is never read. If every address is trusted, the leftmost is the client. More than 32 trusted addresses in a row give no client.
- With any header but `Forwarded`, the scheme and host are believed only from the fields `SKOPOS_CAPTURE_PROXY_FIELDS` names. Skopos cannot tell whether a proxy set `X-Forwarded-Proto` or `X-Forwarded-Host` or passed on what the client sent, and many proxies set the field of the client but not these; unnamed, they are data like any other header. The web UI names the field each value came from.
- A trusted peer that sends no forwarding header at all is taken as the client itself, such as an analyst on the machine of the proxy. A sign-in through a trusted proxy whose report names no client for any other reason is refused without being checked, so that it cannot be counted as the proxy.
- The captured request keeps both views: the connection as Skopos saw it, and what the trusted proxy reported, which the web UI shows apart. A trusted proxy whose header is missing or holds no address where the client should be gives no client; the request says why.
- What a proxy reported never decides anything at capture: the group, the default port of the host and the answer depend on the request and the listener alone. The settings page shows the ranges and fields of both roles.

## TLS of the capture role

The HTTPS capture listener terminates TLS itself, with a certificate authority (CA) of its own, and records each request after decryption together with its TLS details: version, cipher suite, server name (SNI), the application protocols (ALPN) the client offered and, while the setting is on, the JA4 fingerprint of the ClientHello with the cipher suites, extensions and signature algorithms it comes from. The setting is on the Settings page of the web UI, on by default, and applies to new connections without a restart.

| Variable | Default | Meaning |
|---|---|---|
| `SKOPOS_CAPTURE_TLS_MIN_VERSION` | `1.2` | Oldest version of TLS accepted: `1.0`, `1.1`, `1.2` or `1.3`. Lower it to record what old clients send; such requests get the finding `tls_old_version` and the tag Weak TLS. |
| `SKOPOS_CAPTURE_CA_NAME` | `Root CA` and 8 hex digits of the serial number | Common name of the CA that Skopos creates, at most 64 bytes, no control characters. Read only when the CA is created. |

- At its first start with the HTTPS listener, Skopos creates the CA in the data directory: `capture-ca.pem` (the certificate) and `capture-ca-key.pem` (its private key), both with mode `0600`. The start log names the SHA-256 fingerprint of the certificate. The CA is valid for ten years. If one of the files is missing, does not match the other or has expired, Skopos does not start; remove both files to create a new CA, which clients must then be told to trust again.
- Every client of the HTTPS listener receives the CA certificate with the certificate of its host and sees the name of the CA. Apart from host names and addresses, it is the only text in the certificates, so it does not name Skopos: a fixed name would let anyone search scans of the internet for instances. The default is neutral but the same pattern everywhere; set `SKOPOS_CAPTURE_CA_NAME` to a name of your own. A CA that already exists keeps the name it was created with, including the name `Skopos capture CA` of development builds before 0.1.0; Skopos logs a warning when the configured name differs. Remove both files to create the CA again under the new name.
- For every host a client asks for, Skopos makes a certificate signed by the CA, valid for seven days, in memory only: the name the client sent (SNI) if it is a valid DNS name or IP address, otherwise the address the client connected to. Clients that support ECDSA get an ECDSA certificate, others an RSA certificate.
- To make a client trust the capture listener, give it `capture-ca.pem`, for example with `curl --cacert capture-ca.pem`. Copy it out of the data directory; Skopos does not offer it for download. Trust it in test clients only, never in the trust store of a system or browser that is used for anything else: whoever gets hold of the private key can impersonate any host to such a client.
- Every cipher suite that Go implements is accepted, the insecure ones included (RSA key exchange, 3DES, RC4), so that an old client gets as far as its request. Go chooses the best suite a client offers, so a client that offers a secure one gets it. Nothing is negotiated by ALPN: the listener speaks HTTP/1.1, and a client that offers only `h2` is not turned away.
- A connection that sent bytes but whose handshake failed or timed out (no common version or cipher suite, plain HTTP on the HTTPS port) is counted as `tls_handshake`. The handshake has `SKOPOS_CAPTURE_READ_HEADER_TIMEOUT` to finish.
- A host loses the default port of the listener its request arrived on: `:443` on HTTPS, `:80` on HTTP. The host of a group is stored without either, so a group on `example.com` catches the host on both listeners.

## Limits of the capture listener

The capture listener answers one request per connection and closes it (`Connection: close`). Bytes that arrive after the request and before the answer, such as a pipelined or smuggled second request, are stored with it as trailing bytes (at most 4 KiB).

| Variable | Default | Range | Meaning |
|---|---|---|---|
| `SKOPOS_CAPTURE_MAX_HEADER_BYTES` | `65536` | 1024 to 1048576 | Size of the request line and headers. Larger requests get `431`. |
| `SKOPOS_CAPTURE_MAX_BODY_BYTES` | `1048576` | 0 to 67108864 | Bytes of a body that are stored. |
| `SKOPOS_CAPTURE_MAX_READ_BYTES` | `16777216` | 0 to 1073741824 | Bytes of a body that are read to learn its size; beyond the stored part they are discarded. A larger body is stored with its size as a lower bound, and the connection is closed after the answer. Not smaller than `SKOPOS_CAPTURE_MAX_BODY_BYTES`. |
| `SKOPOS_CAPTURE_MAX_CONNECTIONS` | `256` | 1 to 65535 | Connections served at a time, over both capture listeners together. A connection beyond that is closed at once and counted. |
| `SKOPOS_CAPTURE_READ_HEADER_TIMEOUT` | `10s` | | Time to read the request line and headers. Not longer than the read timeout. |
| `SKOPOS_CAPTURE_READ_TIMEOUT` | `30s` | | Time to read the whole request. |
| `SKOPOS_CAPTURE_WRITE_TIMEOUT` | `30s` | | Time to write the response. |

## Queue and stored bytes

Captured requests go to the store through a queue, so that an answer never waits for the database. A request that does not fit into the queue or the store is not recorded: it gets the same `404` as a request that matches no group, and it is counted. A request that the HTTP server rejects as malformed gets its `400` (or `417`, `431`, `501`, `505`) instead, whether it is recorded or not.

| Variable | Default | Range | Meaning |
|---|---|---|---|
| `SKOPOS_QUEUE_SIZE` | `1000` | 1 to 1000000 | Requests that wait for the store. |
| `SKOPOS_QUEUE_MAX_BYTES` | `67108864` | 1048576 to 4294967296 | Bytes of requests that wait for the store. Must hold at least one request of the largest size: header limit plus 4 KiB, body limit, 4 KiB of trailing bytes and, with the HTTPS listener, 64 KiB for what a request keeps of its ClientHello. |
| `SKOPOS_MAX_STORAGE_BYTES` | `1073741824` | 1048576 to 1099511627776 | Captured bytes the store keeps: heads, stored bodies, trailing bytes and what requests keep of their ClientHello (server name, protocols, JA4 fingerprint and its lists). The database file is larger, by its own structure, its write-ahead log and the index of the search, which can reach several times the text it indexes (see below). When the limit is reached, new requests are counted as `storage_full`; groups keep running, and nothing is deleted on its own. Delete requests or groups to make room. |

A request is admitted when its largest possible size fits: its head, its body up to the stored limit (or its `Content-Length`, if smaller), 4 KiB of trailing bytes and what it keeps of its ClientHello. Once admitted, it counts with its real size.

The search indexes the text of every head and of the first 64 KiB of every body (and of its decoded chunks), and for a compressed body also the decompressed text, up to 64 KiB and 16 times the size of the stored body. Its index does not count towards `SKOPOS_MAX_STORAGE_BYTES`. Text makes an index of about one to two times its size, which for compressed JSON is about ten times the stored bytes; random printable characters make about seven times. The worst case a sender can choose is compressed text that expands a lot: measured, the database grew to 45 times the stored bytes. Plan the disk of the data directory for up to 50 times `SKOPOS_MAX_STORAGE_BYTES` when hostile senders can fill the store, or set a lower limit.

## Storage and logging

| Variable | Default | Meaning |
|---|---|---|
| `SKOPOS_DATA_DIR` | `/data` | Absolute path of the data directory. Created with mode `0700` if it does not exist. |
| `SKOPOS_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `SKOPOS_LOG_FORMAT` | `json` | `json` or `text`. Logs go to standard error. |

### Data directory

Skopos keeps its database in `skopos.db` in the data directory, next to the files `skopos.db-wal` and `skopos.db-shm` of SQLite's write-ahead log, and, with the HTTPS capture listener, the CA in `capture-ca.pem` and `capture-ca-key.pem`. All of them are created with mode `0600`. An existing directory or file that other users can access, including a write-ahead log left from a copy, is left as it is and reported with a warning at start, because the directory may be a mount point that Skopos does not own.

At start, Skopos brings the schema of the database up to date in one transaction. It refuses to start if the database was created by a build with a different schema, or by a newer build.

Deleting requests frees room for new ones, but the database file does not become smaller: SQLite uses the free pages again. Deleted requests, their text in the index of the search included, are overwritten in the files of the database within seconds, or within a minute or so when the store holds a lot. A fragment of a deleted request, under 4 KiB, can survive in an unused part of the file until SQLite uses it again. To be certain, stop Skopos and run `VACUUM` on `skopos.db` with the `sqlite3` command-line tool, which needs free space for a second copy. Skopos cannot reach copies outside these files either: backups, snapshots of the file system or the volume, and blocks that a file system or an SSD keeps after they were overwritten. Use an encrypted volume if that matters.

The data directory must be on a local file system. SQLite's write-ahead log needs memory shared between processes, which many network file systems do not provide reliably; Skopos refuses to start if SQLite cannot use the write-ahead log. To back up the database, stop Skopos and copy all three files.
