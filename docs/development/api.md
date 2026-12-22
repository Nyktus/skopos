# API of the web UI

Package `internal/api` serves the JSON API under `/api/` on the UI listener. The web UI is its only intended client, but every route works with any HTTP client. The checks of package `internal/ui` run first, in this order: security headers, the `Host` header, the cross-origin check, sign-in. `/api/health` answers without sign-in.

## Requests

- A request that changes state (`POST`, `PUT`, `DELETE`) needs `Content-Type: application/json`, also without a body, and is refused with `415` otherwise. An HTML form cannot send this type, which closes cross-site form submissions on top of the cross-origin check.
- Bodies have at most 512 KiB (`413`), enough for the largest valid group from a client that escapes every non-ASCII character. Actions such as start and stop take an empty body or `{}`.
- JSON is read with `encoding/json/v2`: unknown and duplicate member names, names in another case, invalid UTF-8 and data after the value are refused (`400`).
- IDs in paths are written in canonical decimal form from 1 to 2^53−1, the range a browser keeps exact, without percent escapes; anything else is `404`. Numbers in the query, such as `limit`, follow the same form.

## Responses

- Every answer but a download of captured bytes is `application/json`, errors of downloads included, with `<`, `>`, `&`, U+2028 and U+2029 escaped. Errors have the form `{"error":{"code":"…","message":"…"}}`. Messages are fixed sentences and never repeat the input, so that a client can show them as they are.
- Members are in `snake_case`. Times are RFC 3339 in UTC with microseconds, the precision of the store.
- A deletion of requests answers `{"deleted_requests": n, "capture_updated": true}`. It goes on when the client goes away. A large one runs in steps; when it fails on the way, the answer is a `500`, part of the requests is gone, and sending it again deletes the rest. The log names the kind and the number, never a captured byte.
- A change to the groups, the settings or the stored requests that the store accepted, but the capture role in the process did not take over, is a success: the answer carries `"capture_updated": false`, and the log says why. The change stays.

## Captured bytes

- Every value that comes from a captured request is Base64 in JSON, never text, so that the UI decides how to show each byte. `null` means that Skopos could not read the value.
- Structure derived from the raw bytes (request line, header fields, query parameters, cookies, chunks) is sent as offsets `[start, end)` into the raw bytes. Only values that are not a piece of the raw bytes are sent as Base64 of their own: a folded header value joined, a percent-decoded query parameter, a cookie of a folded `Cookie` field.
- `tls` in a request is `null` for plain HTTP, and otherwise holds `version` and `cipher_suite` as numbers with `version_name` and `cipher_suite_name` as crypto/tls names them, and `server_name` (SNI) as Base64, `null` if the client sent none. Lists cut the server name like the other values. The detail adds `alpn`, the application protocols the client offered, each Base64, in its order; `null` without TLS or without the extension.
- `tls.ja4` is the JA4 fingerprint of the ClientHello, which Skopos computed, `null` when the setting was off. The detail adds `client_hello`, `null` without a fingerprint: the other forms of JA4 (`ja4_r` sorted and not hashed, `ja4_o` in the order of the client and hashed, `ja4_ro` in that order and not hashed) and the lists the fingerprint was computed from, in the order of the client: `cipher_suites`, `extensions` and `signature_schemes`, each entry with its `code`, its `name` (`null` for one Skopos does not know) and `grease` for the values that RFC 8701 reserves and JA4 ignores. Part a of the other forms comes from the stored fingerprint, because the versions of the ClientHello are not kept.
- `peer_addr` is the direct peer as Skopos saw it. `client_addr` is the client as Skopos believed it when the request arrived: what a trusted proxy reported, otherwise the address of the peer; `null` when a trusted proxy reported none. `proxy` is `null` when the peer was no trusted proxy, and otherwise holds `header`, the configured field that was believed, `problem`, why it gave no client (`missing`, `invalid`, `hidden`, `repeated`, `too_many`, `incomplete`), and the `proto` and `host` the proxy reported, each `null` when it reported none that is valid. All of them are written by Skopos, as text: an address in its canonical form, codes, and a host checked to hold only a host name or address with a port. See [capture.md](capture.md#trusted-proxies).
- The body is not part of the detail of a request, because it can be large. `GET /api/requests/{id}/body` serves the stored bytes `…/body/decoded` the decoded data of a chunked body, and `…/body/decompressed` the body without its content codings, all as `application/octet-stream` with `Content-Disposition: attachment` and support for ranges.
- `body.decompressed` in the detail describes the body without its content codings (see [analysis.md](analysis.md#decompression)); it is `null` without a body or a coding. `stages` lists the codings that were undone, the outermost first, each with `coding`, `form` (`zlib` or `raw` for deflate, otherwise `null`) and the bytes read (`in`) and written (`out`). `undone` is the number of stages whose output the download holds, `size` its size, and `ratio` the largest output of a stage to the compressed bytes it was made from, rounded to two decimals, `null` when that is 0. `reason` says why this is not the whole body without any coding, and is `null` when it is. All of it comes from fixed lists and counts, never from the field.
- `…/body/decompressed` serves what came out, also when the data was cut off or broken or a coding is left, and answers `409` when nothing was undone. `…/body/decoded` and the exports only remove the chunks: an export keeps the `Content-Encoding` field, so its body stays compressed.
- A body is decompressed for every answer that needs it (the detail, its matches and the download), at most two at a time; further requests wait. The pass that indexes stored requests decompresses one more body at a time.
- A body is framed as `net/http` framed it: `Transfer-Encoding` means chunked and overrides `Content-Length`, except before HTTP/1.1, where `net/http` ignores it.
- Anomalies are structural oddities that the parser and the chunk decoder see on the way, such as bare line feeds in the head or in the framing of a chunked body, folded lines, duplicate `Host` or `Content-Length` fields, `Content-Length` together with `Transfer-Encoding`, and `Transfer-Encoding` in a request before HTTP/1.1. A request with a `parse_error` has the anomaly `request_rejected`, without a place, so that the filters and tags reach it. Each has a code, the part it points into, at most 100 ranges and a count. Findings of the analysis are a separate list, described below.

## Findings

`findings` in the detail of a request lists the patterns that the analysis in `internal/analysis` recognized (see [analysis.md](analysis.md)). They are computed whenever the detail is read, like the structure, so they always fit the stored bytes.

- Each finding has a `code`, an optional `variant` from a fixed list, the part it points into (`in`: `head`, `body`, `body_decoded` for the decoded data of a chunked body, `body_decompressed` for the body without its content codings, `decoded` for the decoded bytes of another finding, or none), and a `range` `[start, end)` in that part, `null` without a part.
- `parent` is the index of the finding whose decoded bytes a finding with `in: "decoded"` was found in, and `null` otherwise. Findings are ordered by part and offset, and the findings in decoded bytes follow their parent.
- `decoded` is Base64 of what the bytes decode to, at most 4 KiB per finding and 64 KiB per request; `decoded_size` is the size of everything decoded, and `truncated` says that `decoded` holds less, or nothing once the budget of the request is spent. It is `null` when nothing was decoded. A marker of an attack that only shows in the percent-decoded form of a value covers the raw value and carries that form.
- At most 200 findings are listed, markers of attacks first when there are more; `findings_dropped` counts the rest.
- A finding never carries a sentence or markup. The web UI holds the words for every code.

## Exports

`export` in the detail of a request says whether it can be exported as a curl command and as HAR, and what each leaves out or changes. It is computed with the detail, so that the UI holds the command before the click that copies it: a browser may refuse to write to the clipboard after the click waited for the network. Package `internal/export` makes both.

- `curl.command` is Base64 of one line for a POSIX shell, `null` when `curl.refused` gives the reason: a `code` (`unreadable`, `unsafe`, `not_token`), the part it is `in` (`head`, `method`, `target`, `field`) and the index of the `field` in `parsed.fields`, `null` for other parts.
- A command is made of visible characters only. A target or field value with a control character (tab and line breaks included), an invisible character (format characters such as bidirectional controls, spaces other than U+0020, default ignorable code points, variation selectors), a private use or unassigned code point, U+FFFD or bytes that are not UTF-8 gets no command. Method and field names must be HTTP tokens.
- Every value stands in single quotes, with `'` written as `'\''`. The target goes in with `--request-target`, so that dot segments, escapes and forms other than a path are sent exactly; the URL is `http://`, or `https://` for a request that came over TLS, and the `Host` field when it is a host name or address with an optional port, and `host.invalid`, which never resolves, otherwise. Fields curl would add on its own (`Host`, `User-Agent`, `Accept`, and with a body `Content-Type` and `Expect`) are removed when the request had none; curl writes `Content-Length` itself. Over TLS, the command does not add `--insecure`: curl checks the certificate of the system it sends to, and turning that off is the analyst's choice.
- A body of at most 64 KiB of visible characters goes in with `--data-raw`, which never reads a file. Any other body is read with `--data-binary @request-{id}-body.bin` (or `-body-decoded.bin` for a chunked body) from the body download, and `curl.body_file` says which (`body`, `body_decoded`).
- `har.refused` says why there is no HAR file (`unreadable`, `not_utf8`): JSON text carries only UTF-8, so the request line and every field must be UTF-8. A body that is not UTF-8, or holds control characters other than tab, CR and LF, is Base64 in `postData.text` with `"encoding": "base64"`, so that the file of a binary body stays a third larger than the body instead of six times. Members HAR does not define start with an underscore: `_requestTarget` (the target exactly) and `_peerAddress`.
- `notes` lists codes of what an export changes: `body_file`, `body_base64`, `body_decoded` (a chunked body is exported decoded), `body_cut`, `body_incomplete`, `content_length`, `trailers_dropped`, `trailing_dropped`, `fields_dropped`, `folded_joined`, `proto_changed`, `host_placeholder`, `parse_error` and `server_name` (the request came over TLS with a server name other than the host of the URL, or with none, which neither curl nor HAR can carry). The HAR file carries them as fixed sentences in `request.comment`.
- Both are rebuilt from the parsed head: line endings, white space and what followed the request are only in the raw download, `GET /api/requests/{id}/raw`, which holds the head, the stored body and the trailing bytes as they arrived.
- Every download is named by the ID alone (`request-{id}-raw.bin`, `request-{id}.har`, `request-{id}-body.bin`), never by captured data. A HAR file for a request whose detail refuses one is a `409` with the code `not_exportable`.

## Lists, search and filters

- A summary in a list carries the codes of findings and anomalies that the analysis after writing stored (`findings`, `anomalies`, each code once, sorted) and `analyzed`, which says that they come from the analysis of this build. Before the analysis reached a request, both lists are empty and `analyzed` is false.
- `tags` in a summary, and so in the detail, lists the IDs of the tags of the stored codes in the order of the table of tags (see [search.md](search.md#tags)); it is empty until the analysis reached the request. The detail computes its findings and anomalies anew, but its tags come from the stored codes like those of the list, so that the two agree with the filter.
- The filters of the list and their rules are in [search.md](search.md). Each parameter may appear once; an unknown one, a term that is not text of 3 to 256 bytes, a time that is not RFC 3339, a size that is not a canonical decimal, and a code of other characters than `a`–`z`, digits and `_`, a `tag` that is not a list of known tags, each once, a `ja4` not in the form of a fingerprint and a `client` that is not an IP address are refused with `400` and a fixed sentence that names the parameter, never its value.
- `GET /api/requests/{id}/matches?q=` returns the places of a term in the head (`in: "head"`), the first 64 KiB of the body (`body`) and of the decoded data of a chunked body (`body_decoded`), and the part of the decompressed body that the search covers (`body_decompressed`): at most 200 ranges, and `count` for all of them. The places do not overlap. The UI frames them, so that it never searches captured bytes itself.

## Endpoints

| Method | Path | Purpose |
|---|---|---|
| GET | `/api/groups` | All groups in their order, with their number of stored requests, the open capture window (`window`) and, while stopped, the last one (`last_window`) |
| POST | `/api/groups` | Create a group; only `path_prefix` is required |
| GET, PUT, DELETE | `/api/groups/{id}` | Read, replace (every setting required), delete with its requests |
| DELETE | `/api/groups/{id}/requests` | Empty a group: delete the requests it holds. The group, its order, its capture window with what it counted, and its counts stay; a running group goes on recording |
| PUT | `/api/groups/order` | New order, `{"ids":[…]}` naming every group once |
| POST | `/api/groups/{id}/start`, `/stop` | Start or stop one group |
| POST | `/api/groups/start-all`, `/stop-all` | Start or stop every group |
| GET | `/api/requests?group=&before=&after=&limit=` and the filters | Captured requests, newest first; `after` lists only newer ones, `next_before` continues the list. Filters: `q`, `method`, `since`, `until`, `body_min`, `body_max`, `tag`, `finding`, `anomaly`, `ja4`, `client` (see [search.md](search.md)) |
| POST | `/api/requests/delete` | Delete a selection, `{"ids":[…]}` with 1 to 1000 IDs; an ID that is gone already is no error |
| GET | `/api/requests/{id}` | One request: summary, head, trailing bytes, structure, anomalies, findings, exports |
| DELETE | `/api/requests/{id}` | Delete one request; `404` if there is none |
| GET | `/api/requests/{id}/body`, `/body/decoded`, `/body/decompressed` | The body as stored, decoded from its chunks, or without its content codings |
| GET | `/api/requests/{id}/matches?q=` | Where a search term occurs in the parts the search covers |
| GET | `/api/requests/{id}/raw` | Every byte Skopos kept of the request, as it arrived |
| GET | `/api/requests/{id}/har` | The request as a HAR 1.2 file |
| GET | `/api/status` | Stored bytes, bytes on their way to the store, the limit, the counts of requests that were not recorded, and the requests that wait for the analysis after writing (`index`, `null` without it in the process) |
| GET, PUT | `/api/settings` | The settings of the instance: `{"ja4": true, "trusted_proxies": {…}}`. `trusted_proxies` shows the trusted proxies of the `capture` and `ui` roles of this process (`ranges`, `header` and `fields`, the fields believed for scheme and host; `capture` is `null` without the role); they come from the environment, and a PUT that sends them is refused as malformed. PUT requires every setting, so that a client that does not know a newer one cannot turn it off by leaving it out, and answers with `settings` and `capture_updated` |
| GET | `/api/events` | A stream of Server-Sent Events that says which kinds of data changed |

## Live updates

`GET /api/events` keeps the response open and sends an event named `change` whenever data changed, with the kinds as a JSON array: `requests` (new requests are stored), `groups` (a group was changed or requests were deleted through the API; the counts of a capture window and a stop at its limit come with `requests`, because they change with every stored request) and `status` (stored bytes or counts of requests that were not recorded). An event carries no data of its own and never a byte of a captured request: the client reads the data through the endpoints above. The stream reads nothing from the store, so it never holds a read transaction open.

- In one process, the capture role reports every batch it wrote and the group service every change. Separate processes will report through the database; the stream stays the same.
- A stream sends at most one event per second. The first change after a quiet second goes out at once; later ones are merged into the next event, so that a stream that cannot keep up costs no memory and a busy capture listener does not flood the UI with reads.
- Events have no ID, and `Last-Event-ID` is ignored. A client loads everything again whenever it connects, because it cannot know what changed in between. The stream starts with `retry: 5000` for the reconnection delay of the browser.
- A comment line every 25 seconds keeps proxies from closing a quiet stream. Every write has a deadline of 10 seconds, so a client that stops reading loses its stream. The read deadline of the server does not end a stream, because `net/http` clears it once the request is read.
- At most 32 streams are open at a time. Beyond that, the answer is `503` with `Retry-After: 60` and the error code `too_many_streams`. A browser keeps at most six connections to a host over HTTP/1.1, and every open stream takes one, so the UI holds a stream only while its tab is visible.
- When the server shuts down, it ends every stream at once, so that the shutdown does not wait for them.
- The stream answers `GET` only and changes nothing, so the cross-origin check has nothing to protect; it runs behind the same checks as every other route.
