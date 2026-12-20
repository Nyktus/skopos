# Secure coding

Skopos exists to receive hostile input and show it to people. Every byte of a captured request may have been written to attack the parser, the store, the web UI, the analyst's browser, their clipboard or their terminal. These rules apply to all code. The invariants in [AGENTS.md](../../AGENTS.md) take precedence over anything here.

## Capturing

- Read with limits. Every reader of request data has a byte limit; nothing reads to the end of an unbounded stream. Header size, body size, line length, number of headers and connection time are configured and enforced.
- Set `ReadHeaderTimeout`, `ReadTimeout`, `IdleTimeout` and `MaxHeaderBytes` on every server. A slow client must not hold a connection open indefinitely.
- Record the real size, store at most the configured number of bytes, and mark what was truncated.
- Decompress only for analysis, never in place of the original bytes, and only up to a limit on the decompressed size. Limit the compressed bytes read as well, because data can cost time and yield nothing. Stop at the limit and record that it was reached. The ratio of decompressed to compressed size is a finding in its own right.
- Keep the raw bytes as they arrived. The parsed view is derived from them and never replaces them.
- Answer before the store has finished writing. Capturing hands the request to a bounded queue; when the queue is full, the request is dropped and counted.
- Every request that is not recorded gets the same response, so that a sender cannot learn the state of a group.

## Trust in forwarding headers

- `X-Forwarded-For`, `Forwarded`, `X-Forwarded-Proto` and any configured TLS header are believed only when the direct peer is in a trusted proxy range. Otherwise they are captured data like any other header.
- Believe only the fields configured, and read a list from the right: the first entry that is not a trusted proxy is the client, and nothing left of it is read, because the client wrote it. Never trust a range that covers every address.
- Show both views: the connection as Skopos saw it, and what a trusted proxy reported. Never merge them silently.
- What a proxy reported is recorded and shown; it never decides which group takes a request or how it is answered.

## Parsing and analysis

- Parsers must not panic on any input. Recover at the boundary of each request, record the failure as a finding, and keep going.
- Use Go's `regexp` (RE2) for patterns on captured data. It runs in linear time. Never evaluate user-supplied or captured patterns in a backtracking engine, including the browser's.
- Search runs on the server. The browser never runs a regular expression from the search field over captured bodies.
- Findings carry offsets into the stored bytes and a kind. They never carry markup.
- Decoding (Base64, URL encoding, JWT segments) produces bytes for display, with the same rules as any other captured data. Never decode recursively without a depth limit.

## Storage

- SQL is parameterized. Identifiers in SQL come from code, never from input.
- Captured values are stored as bytes or text exactly as received. Escaping happens when they are shown, for the medium they are shown in.
- File names are never derived from captured data. Stored data has generated identifiers.

## Web UI

- Captured data is rendered as text through Vue's text interpolation only. `v-html`, `innerHTML`, `outerHTML`, `insertAdjacentHTML`, `document.write`, `eval`, `new Function` and string arguments to `setTimeout` are forbidden for anything derived from captured data. The linter enforces `vue/no-v-html`.
- Never render a captured body as HTML, SVG, PDF or image, and never put captured data into a URL, an `href`, a `src`, a `style` attribute or a CSS value.
- Make the invisible visible: control characters, Unicode bidirectional controls, zero-width characters, non-breaking spaces and invalid UTF-8 are shown as visible markers. A hex view is always available.
- Truncate long values for display and say so; never let one value break the layout.
- The UI is served with a strict Content Security Policy: `default-src 'self'`, no inline scripts or styles, `frame-ancestors 'none'`, `object-src 'none'`, `base-uri 'none'`. It also sends `X-Content-Type-Options: nosniff` and `Referrer-Policy: no-referrer`.
- The UI loads nothing from external sources: no fonts, scripts, images or analytics from other hosts.

## The API of the web UI

- Check the `Host` header against the configured names, so that DNS rebinding cannot reach a UI on loopback.
- State-changing requests from a browser must come from the UI's own origin, so that another page in the analyst's browser cannot submit them. The check is `http.CrossOriginProtection` from the standard library: it uses `Sec-Fetch-Site`, or else compares `Origin` with `Host`. Requests without either header come from clients other than browsers and cannot be forged by a web page. State-changing requests also require a JSON content type, which an HTML form cannot send.
- Sign-in is HTTP Basic authentication with one account from the configuration (`SKOPOS_ADMIN_USER`, default `admin`, and `SKOPOS_ADMIN_PASSWORD`). It is required whenever the UI listens on anything but loopback; without a password, the server refuses to start in that case.
- Compare the user name and the password in constant time (`crypto/subtle`), slow down failed attempts per client address, and never log the `Authorization` header or the password.
- Basic credentials travel with every request. Outside loopback, the UI is served over TLS, by Skopos itself or by a TLS-terminating proxy in front of it.
- A browser sends Basic credentials to the UI automatically, also for requests that another page started. That is why the cross-origin check on state-changing requests stays mandatory with sign-in enabled.
- The capture listener never answers with `WWW-Authenticate`, so that it never asks a client for credentials.
- API responses that contain captured data are `application/json` with `nosniff`; downloads use `Content-Disposition: attachment` with a generated file name.

## Exports and the clipboard

- A generated curl command quotes every value for a POSIX shell with single quotes and escapes embedded single quotes. Values with control characters (tab and line breaks included), NUL bytes, invisible characters or bytes that are not UTF-8 are not exported as a command; the export says so. A body that cannot go into the command is read from a downloaded file, with `--data-binary @file`; inline data uses `--data-raw`, which never reads a file.
- The web UI copies a command only as it is and only after its own check that every character is visible, never with escapes.
- Exported files (HAR, JSON, raw) carry the captured bytes unchanged and a generated file name. Bytes that JSON text cannot carry unchanged are Base64, marked as such, or the export is refused.

## Logging

- Never log captured headers or bodies. Log identifiers, sizes and outcomes.
- When a captured value must appear in a log line, such as the path of a malformed request, quote it with `strconv.Quote` so that control characters and terminal escape sequences cannot reach an operator's terminal.

## TLS

- Generated keys and certificates live in the data directory with mode `0600`. The private key of the generated CA never leaves it.
- The minimum TLS version for the capture listener is configurable down to TLS 1.0, because recording what old clients offer is part of the job. The UI listener accepts TLS 1.2 and later only.

## Dependencies and supply chain

- Prefer the standard library. A new dependency needs a reason and the approval of a maintainer.
- A dependency that reads captured bytes runs as plain Go: no cgo, and no assembly or `unsafe` where a build tag can turn them off, so that an error is a panic that can be recovered.
- Pin every tool in the `Makefile` and every package version exactly. In `web/`, packages must be at least seven days old (`min-release-age=7`) and install scripts are disabled.
- Pin base images by digest.
