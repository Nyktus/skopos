# Capture

Package `internal/capture` serves the listener that faces untrusted networks. It records what arrived, as it arrived, and answers without waiting for the store. Package `internal/rawhttp` reads the raw bytes; `internal/group` decides about each request (see [groups.md](groups.md)).

## One request per connection

- The capture listener keeps no connection alive. Every response carries `Connection: close`, and a connection carries exactly one request.
- Every byte on a connection therefore belongs to that request: its head, its body as framed on the wire, and the bytes that followed before the answer. Within a kept-alive connection, the boundary between two requests could only be guessed, because `net/http` reads ahead.
- It also keeps the `404` identical: on a kept-alive connection, `net/http` closes the connection or not depending on whether the body was read, which would tell a sender whether a group recorded the request.
- The cost, measured on loopback: a bare `net/http` server answers about 4.5 times fewer requests per second with a new connection per request than over kept-alive connections. The capture role answers close to that bound; storing is the narrower limit (see below).

## Raw bytes

- `Conn` wraps each accepted connection and records what `net/http` reads from it. Before the handler runs, it keeps the first bytes, at most the header limit plus the 4 KiB that `net/http` reads beyond it. The handler finds the end of the head with the own parser and tells `Conn` how the body is framed; from then on, `Conn` sorts every byte into body and trailing bytes, counting all and keeping the first ones.
- The body is framed the way `net/http` reads it: `Transfer-Encoding: chunked` overrides `Content-Length`, as RFC 9112 requires. A chunked body is found by `rawhttp.ChunkScanner`, which is fed the bytes in pieces and keeps no more than the current line, so that the end of a body is found however large it is. The scanner is more tolerant than `net/http` (it accepts lines ending in LF alone), so that it finds the end of every body `net/http` accepts.
- The handler reads the body through `net/http`, up to the read limit, only to make the bytes pass through `Conn`; the decoded bytes are discarded. What is stored are the bytes on the wire.
- Trailing bytes are what `net/http` had read past the request when the answer was given, at most one read buffer. Bytes the client sends later are not read.

## Parser

- `rawhttp.ParseHead` keeps what `net/http` normalizes away: the order, spelling and duplicates of fields, white space before a colon, lines without a colon, folded lines and LF line endings. It never fails; a head without its empty line is reported as incomplete.
- For every head that `net/http` accepts, the own parser ends the head at the same byte and reads the same method and target. The tests check this against `http.ReadRequest`, and the fuzz test checks it for every input.
- The capture role matches a request by the target and `Host` field as the own parser read them, so that requests that `net/http` rejects are matched the same way.
- A panic in the own parser is recovered per request; the request is then matched by what `net/http` read and stored with the code `parser_panic`.

## Deciding before reading the body

Every request that is not recorded takes the same path: it is decided about from its head alone, gets the identical `404`, and its body is never read. The order is:

1. Match the group. No group, a stopped group or a full window: `no_group`, `group_stopped` or `limit_reached`.
2. Reserve room in the store for the largest size the request can have: head, body up to the stored limit or its `Content-Length`, and 4 KiB of trailing bytes. No room: `storage_full`.
3. Reserve a place in the queue, for the same size. None: `queue_full`.
4. Only then read the body, store the request with its real size, and send the response of the group.

A request turned away in step 2 or 3 gives its place in the capture window back. Because nothing was read, a client that sent `Expect: 100-continue` gets no `100 Continue` from any of these paths.

## Queue and writer

- The queue is bounded by count and by bytes. One goroutine writes it in batches of 100 requests or every 100 ms, together with the counts of requests that were not recorded.
- When a write fails, the requests are lost and counted as `store_error` for their group; these counts and the others of the batch go into the next one, and the log says how many were lost. Retrying the requests would let a broken database fill the memory.
- At shutdown, after the listener has stopped, the queue is written before the store closes. Finishing requests and writing the queue share one deadline, the shutdown timeout; what is not written by then is reported as an error.
- A queued request holds the bytes it is counted with: its head is copied out of the connection's larger head buffer, the request line and `Host` are read again from the copy, and body and trailing bytes are handed over without spare capacity.
- Measured on an Apple M5 with four threads for client and server together, SQLite stores 17,000 to 21,000 requests of 512 bytes per second and about 100 MiB per second of 64 KiB bodies. Beyond that, requests are dropped as `queue_full` and counted. Matching against 200 groups costs no measurable time compared to one.

## Requests that net/http rejects

`net/http` rejects more than the own parser would: control characters other than tab in field values, NUL in the target, white space before a colon, two `Host` fields or none, differing `Content-Length` fields, transfer codings other than chunked, expectations other than `100-continue`, protocol versions other than HTTP/1.x and heads beyond the header limit. Scanners send exactly such requests, so they are recorded like any other.

- `net/http` answers them itself, before any handler runs: `400`, `417`, `431`, `501` or `505`, with a fixed text. The answer passes unchanged. It depends on the bytes alone, never on a group, so it is the same whether a group records the request, is stopped or full, or none matches, and whether the store or the queue is full. The identical `404` is for requests that reach the handler.
- When the connection closes, `Conn` hands what it kept to the handler, which matches the request by the target and `Host` field as the own parser read them, and takes the same steps as for every other request: a place in the capture window, room in the store, a place in the queue. A request that is not recorded is counted with the reason of that step. Matching and recording happen after the close, so that not even the time of the close depends on a group.
- The request is stored with the code `request_rejected` and the status `net/http` answered with. The head holds what arrived of it, at most the header limit plus the 4 KiB that `net/http` reads beyond it; without its empty line, the head size counts every byte that arrived, so that a cut head shows as such. The body was never read: whatever followed the head, as far as `net/http` read it, is stored as trailing bytes, and the body size is 0.
- Without a request line, the target is missing, and only a group on `/` matches (see [groups.md](groups.md)), as for a request in the asterisk form.
- When the own parser fails on such a request, there is nothing to match it by; it is counted as `malformed`. Matching and recording recover from a panic on their own, because they run after `net/http` handed the connection back, outside its recovery of handlers; such a request is counted as `malformed` as well.
- Before `net/http` closes a connection with bytes left unread, such as after a `431`, it half-closes it and waits briefly. `Conn` passes the half-close on to the TCP connection; otherwise the kernel would answer the unread bytes with a reset, which can discard the answer before the client reads it.

## TLS

- The HTTPS listener and the HTTP listener share one capture server: the groups, the limits, the connection slots and the queue. Each connection knows its scheme, which decides the default port its host loses when it is matched (see [groups.md](groups.md)).
- `Conn` wraps the TLS connection, so that it records the bytes after decryption, exactly as on the HTTP listener. Below the TLS connection, a thin wrapper counts the bytes the client sent and leads `GetCertificate` to the `Conn` above, which keeps the server name and the offered protocols of the ClientHello. Version and cipher suite come from the connection state once a request was read.
- `net/http` sees no `*tls.Conn` and does no handshake of its own. The handshake runs on the first read of `net/http`, in the goroutine of the connection, so a slow client never holds up `Accept`. Its reads are bounded by the read deadline `net/http` sets for the head; its writes by a write deadline of the same length, set when the connection is accepted, until `net/http` sets its own.
- While the setting `ja4` is on, `GetConfigForClient` computes the JA4 fingerprint (package `internal/ja4`) from what crypto/tls parsed of the ClientHello and keeps it with the cipher suites, extensions and signature algorithms. It sees only the first ClientHello of a connection: after a HelloRetryRequest, the second one has other extensions, and its fingerprint would not match what other tools compute. A ClientHello that crypto/tls cannot parse gets no fingerprint; its connection is counted as `tls_handshake`. Without the `supported_versions` extension, crypto/tls hands over the versions it knows up to the legacy version instead of the legacy version itself: for TLS 1.0 to 1.3 that gives the same version code, but a legacy version above TLS 1.3 gives `13` where the specification says `00`. No real client sends that; reading the legacy version from the raw records would take a second parser of hostile bytes. The setting is read once per handshake from an atomic value that the settings API updates, so a change applies to the next connections without a restart. JA4 is specified by FoxIO, LLC under the BSD 3-Clause license and is a trademark of FoxIO; Skopos implements it from the specification. The other methods of the JA4+ family are under a license that allows no commercial use, and Skopos does not implement them.
- A connection that sent bytes but never finished its handshake is counted as `tls_handshake` when it closes. One that finished its handshake and sent nothing more is not counted, like a connection that sent nothing on the HTTP listener.
- Session tickets are off, so every connection makes a full handshake and every ClientHello shows what its client offers.
- Before unread bytes (`431`), the half-close of `net/http` reaches `tls.Conn.CloseWrite`, which sends the alert that ends the TLS stream (`close_notify`); a client stops reading there, before the reset that closing with unread bytes causes. Closing the TLS connection sends the same alert.
- Certificates come from package `internal/tlsca`: the CA in the data directory, and a leaf for each host made in memory and cached (at most 1024, least recently used first out). The name of a leaf is checked before it goes into a certificate; a server name that is no valid DNS name or IP address gets the leaf of the local address. Two keys per process, ECDSA P-256 and RSA 2048, serve all leaves: a key per leaf would let any client make Skopos generate keys.

## Trusted proxies

Package `internal/forwarded` reads what a trusted proxy reports about the client. The capture role runs it on every recorded request, with the head as the own parser read it, so that a request `net/http` rejected is read the same way; the web UI runs it on the sign-in, to count failed attempts per client.

- Nothing is believed unless the direct peer lies in a range of `SKOPOS_CAPTURE_TRUSTED_PROXIES`. Then only the configured field counts. The request is stored with its peer, the client as Skopos believed it (`client_addr`) and, from a trusted peer, the report (`proxy_header`, `proxy_problem`, `proxy_proto`, `proxy_host`). The report is read once, at capture: a later change of the configuration does not change what a request says it was believed from.
- A list is read from the right. A client can write anything to its left, and the list can be as long as the head, so the reader keeps only the last 33 entries while it goes through the list: enough for 32 trusted proxies and the client. Time grows with the length, memory does not.
- An entry that has to be read and is no address (`invalid`), is `unknown` or an obfuscated name (`hidden`), or the header missing (`missing`) gives no client; the walk never skips such an entry, because what lies left of it was written by someone the proxy did not vouch for. A field that holds one address and comes twice or holds a list is `repeated`. A head that was not read whole, such as one cut off by the limit, or one with more fields than the parser keeps, gives no client (`incomplete`): a proxy that adds its field on a line of its own adds it last, so it may be what is missing, and what is left was written by the client.
- `Forwarded` is parsed after RFC 7239, with white space around separators, as some proxies write it. An element that does not parse, or names a parameter twice, is bad, and where the rest of its field starts cannot be known. A proxy may have appended its element to the value the client sent, behind an open quote of the client, so the right end of the field is read again: from the last comma leftwards, as long as what follows a comma parses whole, within the last 16 KiB and 66 commas. These elements stand right of the bad one. An element of a later field, which a proxy added on a line of its own, is read anyway. `proto` and `host` come from the element that names the client. With any other field, they come from the rightmost entry of `X-Forwarded-Proto` and `X-Forwarded-Host`, which the nearest proxy wrote, and only where `SKOPOS_CAPTURE_PROXY_FIELDS` names them: a proxy that does not set them passes on what the client sent, which would then stand in the detail as the proxy's.
- A scheme other than `http` or `https`, and a host that is not a host name or address with an optional port, are left out. The host is shown and never used.
- The report never decides anything at capture: the group, the default port and the answer depend on the request and the listener alone, so that a header cannot steer a request into a group or tell a sender anything about one.

## Connections that never reach a group

- At most `SKOPOS_CAPTURE_MAX_CONNECTIONS` connections are served at a time. A connection beyond that is accepted and closed at once, and counted as `connection_limit`. Leaving it in the backlog of the kernel would drop it without a trace.
- A connection that sent bytes but ended or timed out before the head was complete, without an answer from `net/http`, is counted as `incomplete` when it closes. A head that was cut off halfway and then closed by the client gets an answer from `net/http` (`400`) and is recorded as rejected.

## Codes of recorded requests

A request that was recorded although Skopos could not read it whole carries a code. Codes never contain captured data.

| Code | Meaning |
|---|---|
| `head_unparsed` | `net/http` accepted a head whose end the own parser did not find. |
| `parser_panic` | The own parser failed; the request was matched by what `net/http` read. |
| `chunked_malformed` | The body broke the chunked framing; every byte after the head counts as body. |
| `body_rejected` | `net/http` refused the framing of the body, which the own scanner accepted. |
| `body_incomplete` | The connection ended or timed out before the body was complete. |
| `framing_mismatch` | `net/http` and the own framing disagree about where the body ends. |
| `request_rejected` | `net/http` rejected the request and answered it itself; the body was not read, and the bytes after the head are trailing bytes. |

A body larger than the read limit carries no code: its size is a lower bound (`BodySizeExact` is false), and the connection is closed after the answer.
