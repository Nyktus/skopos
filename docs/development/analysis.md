# Analysis

Package `internal/analysis` recognizes patterns in a captured request and reports them as findings: a code, a part, offsets and, for an encoding, the decoded bytes. The API sends them with the detail of a request (see [api.md](api.md)); the web UI writes the words for each code.

## When it runs

The analysis runs whenever the detail of a request is read, like the parsing of its structure. Its offsets therefore always fit the stored bytes, and better detectors apply to requests captured earlier. The capture role and the writer of the store never run it, so it cannot slow down capturing.

The filters of the list need the codes of every request. Package `internal/indexer` stores them, together with the text of the search (see [search.md](search.md)), in a pass of its own after writing: it runs with the UI role, reads the requests that are due in the order of their IDs, analyzes them and writes their codes in small transactions, so that the writer of the capture role never waits long for the write lock. Every entry carries the version of what derived it (`api.IndexVersion`, made of `analysis.Version`, the version of the anomalies and `search.Version`); when a new build raises one of them, the pass analyzes every stored request again, and until it reaches a request, filters use its old codes. Raise `analysis.Version` whenever a change of a detector can change the codes it reports for a stored request.

## Limits

Every limit is a count of bytes or findings, never a clock, so that the result does not depend on the load of the server.

| Limit | Value |
|---|---|
| Body analyzed | the first 1 MiB, and as much of the decompressed body; the finding `analysis_partial` says when there was more |
| Findings reported | 200; the rest is counted. When there are more, markers of attacks (the rows marked attack below) take their places first, and the report keeps its order by part and offset, so that a sender cannot push a marker out with harmless tokens |
| Decoded bytes kept | 4 KiB per finding, 64 KiB per request |
| Decoding | two levels: bytes decoded from the request are searched again, and what that finds is decoded but not searched |
| One Log4j lookup | 512 bytes and 32 nested lookups resolved |
| Hidden text | 64 findings of each code in one buffer (the head, a body, decoded bytes, the decoded values of a part); beyond that the code still counts |

Patterns are Go's `regexp` (RE2) and run in linear time. A pattern must not put a bounded repeat in front of what it looks for, such as `[a-z.]{0,200}\.example`: RE2 then follows that repeat from every byte, which is linear in theory and 200 times slower in practice. Such cases are found by their fixed part with `bytes.Index` and widened from there. `TestWorstCase` analyzes a body of the full size (a sixteenth of it under the race detector) made of what each detector matches most often and fails when one takes longer than ten seconds.

A detector must never panic. `Analyze` recovers anyway and reports the finding `analysis_failed` instead of any others, so that the request stays readable; the fuzz test fails on that finding. The pass after writing recovers around the whole analysis of a request, the parsing of its head and body included, and stores `analysis_failed` without text for it, so that one request can neither stop the process nor block the requests after it.

`Result.Codes` names every code the analysis recognized, also those of findings beyond the limits: the markers of attacks are searched before tokens in every part, zero-width characters after them, and a code is counted even when its finding is not kept. The filters of the list and the tags use these codes. A JWT of the variant `alg_none` adds the code `jwt_alg_none` there, so that a list can mark and filter it as an attack, and Basic credentials (a `base64` finding of the variant `basic_auth`) add `basic_auth`.

## Decompression

Package `internal/decompress` undoes the content codings of a body for the analysis, the search and the API, which use nothing else for it. The stored bytes stay the source. The capture role never decompresses anything; the linter keeps the package out of it.

- It undoes `gzip` (also `x-gzip`), `deflate`, `br` and `zstd`, after the chunked framing and in the reverse order of the `Content-Encoding` fields, which count as one list. `identity` and empty elements are skipped. Nothing is guessed from magic numbers: without the field, a body is what it is.
- `deflate` means the zlib format, but many clients send bare DEFLATE data. The header of the zlib format decides which of the two is read, and the detail says which it was.
- The decoders of gzip and DEFLATE are those of the standard library. Brotli and zstd come from `github.com/andybalholm/brotli` and `github.com/klauspost/compress/zstd`, which the standard library has no counterpart for.

| Limit | Value |
|---|---|
| Output | 1 MiB for each coding, as much as the analysis reads |
| Input read | 1 MiB + 64 KiB for each coding. Data can be made that costs time and yields nothing: the worst found, Brotli with 256 block types and a context map in every meta-block, takes about 0.5 s for each MiB. Ordinary data reaches the limit of the output first |
| Codings | 3; with more, none is undone |
| Window | 8 MiB for zstd ([RFC 9659](https://www.rfc-editor.org/rfc/rfc9659)), 16 MiB for Brotli (RFC 7932, without the large window extension) |
| At a time | one in the pass after writing, two in the API; further requests wait |

When a body does not decompress to its end, what came out is kept, and the result gives a reason: a limit (`output_limit`, `input_limit`, `body_cut` for a body that was not stored whole), data that is broken (`truncated`, `malformed`, `trailing_data`, `failed`) or data Skopos does not decompress (`unknown_coding`, `too_many_codings`, `window_too_large`, `dictionary_needed`). Broken data is the anomaly `content_encoding_malformed`, data Skopos does not decompress is `content_encoding_unsupported`, and the limits of the output and the input are the finding `analysis_partial`. A limit of the output or the input is the reason also for a body that was not stored whole, because it ends what came out first; broken data inside wins over every limit.

A decoder that panics yields the reason `failed`; `Body` recovers around every coding. That only works for Go code: an error in assembly can read or write out of bounds and end the process. The zstd module has assembly and unsafe code for amd64 and arm64, so Skopos is built with the tags `noasm` and `nounsafe`, set in the `Makefile`, the `Dockerfile` and the configuration of the linter. A plain `go build` without them works, but holds the assembly. The decoder runs in the calling goroutine only, because a panic in another one could not be recovered.

## What the analysis gets besides the bytes

The detectors work on bytes, except for two facts that Skopos recorded about the connection and that no byte of the request shows: the TLS version and cipher suite it negotiated, and whether the peer was a trusted proxy. `analysis.Input` carries them as plain values (`TLS`, `TrustedPeer`), filled by the API from the stored request, so that the analysis needs nothing of the store. A request carries a report of a proxy exactly when its peer was a trusted proxy. A finding about the connection has no place in the bytes.

## Where detectors look

- **Head:** the raw bytes for tokens and attack markers; the `User-Agent` field for scanners; the path of the target alone for probe paths and a path that ends in `..`; and the path, every query parameter, every header value and every cookie in percent-decoded form (twice decoded when it was encoded twice), for attack markers that only show decoded. Folded values are not a piece of the head and are searched only in their raw lines.
- **Body:** the stored bytes, or the decoded data of a chunked body, which is what the receiver reads. The parameters of a body of the type `application/x-www-form-urlencoded` are percent-decoded like a query.
- **Decompressed body:** the body without its content codings, like a body of its own. The body before decompression is analyzed too, because a receiver may ignore the coding, and plain text can stand behind compressed data.
- **Decoded bytes:** what a Base64, hex or JWT finding decoded, and the text that tag characters spell, is searched for tokens, attack markers and hidden text. A value that was percent-decoded to find a marker is not searched again.
- **Hidden text** is looked for in the raw head, every body form and decoded bytes, and in the percent-decoded form of every value of the head and of a form body. Found only in the decoded form, it covers the raw value; tag characters then carry the text they spell, the other codes the decoded value.

A marker that the raw bytes show already is not reported again for the decoded form of the same value.

## Detectors

| Code | Mark | What it finds |
|---|---|---|
| `jwt`, `jwt_header`, `jwt_payload` | recognized | A JSON Web Token; header and payload decoded from Base64url. The signature is never checked. `alg: none` is the variant `alg_none`, shown as an attack marker |
| `hash` | recognized | Hex of the length of MD5/NTLM, SHA-1, SHA-224, SHA-256, SHA-384 or SHA-512 (one case, digits and letters), and crypt hashes (`$1$`, `$2a$`/`$2b$`/`$2x$`/`$2y$`, `$5$`, `$6$`, `$argon2…$`) |
| `hex` | recognized | Other hex blocks of 16 bytes or more, decoded |
| `base64` | recognized | Base64 or Base64url of 16 characters or more that decodes strictly (one alphabet, fitting padding, zero unused bits) to at least 12 bytes that are mostly printable UTF-8 or start like gzip, ZIP, ELF, PNG or a Windows executable. A slash also splits a token, because it is both a Base64 character and a path separator. Basic credentials are always decoded (variant `basic_auth`) |
| `high_entropy` | recognized | A token of 32 characters or more with at least 4.5 bits per character that no detector above took (variant `token`); a body of 256 bytes or more with at least 7.5 bits per byte (variant `body`), unless it was decompressed, which explains it |
| `percent_encoding` | recognized | A value whose escapes hide something: an escaped percent sign that starts another escape (`double`), escaped control characters (`control`), or escaped letters, digits and `-._~`, which never need an escape (`unreserved`). Escapes of reserved characters, such as a space, are ordinary and not reported |
| `scanner_user_agent` | attack | A scanner that names itself in `User-Agent`, from a fixed list |
| `oast_domain` | attack | A host name under a domain of an out-of-band testing service, such as Burp Collaborator or Interactsh. Skopos never resolves it |
| `path_traversal`, `sql_injection`, `xss`, `template_injection`, `shell_injection`, `crlf_injection`, `probe_path` | attack | Markers of these attacks, from a short list of our own (CRLF only in the head) |
| `log4shell` | attack | A Log4j lookup: `jndi` when nested lookups that only rewrite text (`lower`, `upper`, `date`, defaults such as `${::-j}`) spell a JNDI lookup, `lookup` for any other lookup at the start |
| `compression_ratio` | attack | A body that expands like a decompression bomb: to at least 64 KiB and 100 times the compressed bytes read for it. The largest output of any coding counts. Text and JSON shrink to a tenth or so |
| `tag_characters` | attack | A run of Unicode tag characters (U+E0000–U+E007F), which mirror ASCII invisibly and smuggle text past a reader, a filter or a language model; decoded to the ASCII it spells. A flag made of them (U+1F3F4, two to seven tag letters or digits, the cancel tag, as UTS #51 defines it) is left out |
| `bidi_control` | attack | A run of bidirectional embeddings, overrides or isolates (U+202A–U+202E, U+2066–U+2069), which reorder how text reads (Trojan Source). LRM, RLM and ALM are left out: right-to-left text needs them |
| `zero_width` | recognized | A run of zero-width characters (U+200B–U+200D, U+2060–U+2064, U+FEFF) between two printable ASCII characters, which splits a word for a filter while it reads the same. Elsewhere they join emoji or shape Persian or Indic text, and a byte order mark starts text |
| `override_header` | recognized | A field that asks a server behind a proxy to take another path or method than the request line, from a fixed list (`X-Original-URL`, `X-Rewrite-URL`, `X-HTTP-Method-Override`, `X-HTTP-Method`, `X-Method-Override`); the variant is its name. Clients such as those of some Google APIs send them legitimately |
| `forwarding_untrusted` | recognized | A forwarding field (`Forwarded`, `X-Forwarded-*`, `X-Real-IP`, `True-Client-IP` and a few more, a fixed list that the web UI shares) from a peer that is not a trusted proxy: anybody can send it, and Skopos does not believe it. The web UI shows it with the mark for what is not believed |
| `tls_old_version` | recognized | The connection negotiated TLS 1.0 or 1.1 (variants `tls1_0`, `tls1_1`). Skopos accepts them only when `SKOPOS_CAPTURE_TLS_MIN_VERSION` was lowered from its default 1.2 |
| `tls_weak_cipher` | recognized | The negotiated cipher suite uses RC4, 3DES, the key exchange by RSA or CBC; the variant is the worst reason in that order (`rc4`, `3des`, `rsa_kex`, `cbc`). A table places every suite of `crypto/tls`, and a test fails when a new version of Go knows one it does not place. What the client only offered is not reported: nearly every client still offers CBC |

Neither TLS code is an attack marker: an old client attacks nothing. Unusual spaces, the soft hyphen, variation selectors and the marks of right-to-left text get no code; the web UI marks them in the text. Homoglyphs, such as a Cyrillic "а" in "admin", are not detected: that needs the confusables table of Unicode and exceptions for each language, and reports mixed-language text wrongly without them.

The tokens of the first five rows are reported by the most precise detector only: a JWT or a crypt hash takes its range first; then a token is hex, Base64 or high entropy, in that order. A template marker inside a Log4j lookup is left out.

The list of attack markers is small on purpose. Each marks the bytes it found, so that an analyst sees why; none decides anything. Rule sets built for firewalls, such as the OWASP Core Rule Set, score requests after chains of transformations and do not give offsets in the raw bytes.

## Adding a detector

- Return offsets in the bytes it was given, a code, and a variant from a fixed list in the code. Never a sentence, never captured bytes outside `Decoded`.
- Add the words for the code to `web/src/lib/requests.ts` and say which mark it gets; add it to the codes the list can be filtered by, unless it only stands inside another finding.
- Give the code a tag in `internal/api/tags.go`, or list it as untagged with a reason; a test fails otherwise.
- Raise `analysis.Version`, so that stored requests are analyzed again.
- Test it with hostile input (NUL, invalid UTF-8, very long runs) and with the near misses that must not match, add its worst input to `TestWorstCase`, and keep `FuzzAnalyze` passing.
