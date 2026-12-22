# Search

The list of captured requests can be searched for text and filtered by group, method, time, body size, tags, the codes of findings and anomalies and the JA4 fingerprint. Everything runs on the server: the web UI sends the term as typed and shows what the server found, and it never searches captured bytes itself (see [secure-coding.md](secure-coding.md)).

## What the search finds

- Text, as `strings(1)` finds it: runs of characters that are valid UTF-8 and not control characters. The term must be such text itself, of 3 to 256 bytes and at least three characters. A term with a control character, such as a line break, or with invalid UTF-8 is refused, because no run holds one.
- In the head, in the first 64 KiB of the body as received and, for a chunked body, in the first 64 KiB of its decoded data, because chunks can split a word. Of a body with content codings also in the decompressed text (see [analysis.md](analysis.md#decompression)): its first 64 KiB, but at most 16 times the size of the stored body. Without that bound, 30 bytes that expand to 64 KiB would fill the disk with the index while the limit of stored bytes is far away. Ordinary text compresses to a tenth or so and is searched whole. 64 KiB is what the detail of a request shows of a body, so every place the search finds can be marked there.
- The letters A to Z match in either case; every other character matches exactly. Decoded forms that the analysis finds, such as Base64 or percent escapes, are not searched: `union select` does not find `union%20select`. The tag `obfuscated` and the filter by finding cover them, and the form says so beside the field. Indexing the decoded forms too would make the index larger, which is left until running Skopos shows the need.

Package `internal/search` holds these rules: `ParseTerm` checks a term, `Text` derives what the index holds of some bytes, and `Find` returns the places of a term. Because a term is text, every place it occurs lies within one run, so the index finds a request exactly when `Find` finds the term in it. A fuzz test holds the two together.

## The index

- The pass after writing (see [analysis.md](analysis.md)) stores the text of every request. A request is searchable once the pass reached it, usually within a second of its arrival. Until then, the search and the filters by tag, finding or anomaly skip it; `/api/status` says how many requests wait, and the UI says so beside an active search.
- SQLite keeps the text in an FTS5 table with the trigram tokenizer, case-sensitive, without keeping the text itself (`content=''`): the index finds a term as a phrase of its trigrams, which is a substring of one column. Head, body, decoded chunks and decompressed body are a column each. The store lowers A to Z itself, so that folding is the same in every store. A trigger removes the entry with its request; its traces in the index go with the next purge (see [storage.md](storage.md#what-a-deletion-leaves-behind)).
- A term reaches FTS5 only as one string in double quotes, with every double quote doubled and bound as a parameter, so that no character of it is read as an operator of the query syntax. The conformance tests search for terms made of that syntax.
- Indexing only runs of text keeps random bytes, which make the largest index for their size, out of it. The index does not count towards the limit of stored bytes; [configuration.md](../configuration.md) says how large it can grow.
- PostgreSQL will keep the same text with `pg_trgm` and must pass the same conformance tests.

## Filters

| Parameter | Meaning |
|---|---|
| `q` | A search term, as above |
| `method` | The method, byte for byte; `post` does not match `POST` |
| `since`, `until` | Time of arrival in RFC 3339, `since` included, `until` not |
| `body_min`, `body_max` | Real size of the body in bytes, both included |
| `tag` | One or more tags, separated by commas, each once, such as `injection,scanner`; a request must carry all of them (see below) |
| `finding`, `anomaly` | A code the analysis stored for the request, for one exact code |
| `ja4` | The JA4 fingerprint of the ClientHello, exactly, such as `t13d1516h2_8daaf6152771_e5627efa2ab1`. Requests without a fingerprint never match. |
| `client` | The client address as Skopos believed it when the request arrived (`client_addr`): what a trusted proxy reported, otherwise the peer. Any spelling of an IP address finds the canonical one (`2001:DB8:0::1` finds `2001:db8::1`, `::ffff:192.0.2.1` finds `192.0.2.1`). Requests whose trusted proxy reported no client never match. |

Every condition that is set must hold. Each parameter may appear once, and an unknown parameter is refused, so that a typo never widens a list unnoticed.

## Tags

A tag is a name for a fixed set of codes of findings and anomalies; a request carries it when the analysis stored at least one of them. The table in `internal/api/tags.go` is the only source: the IDs, their order and the codes of each kind. Nobody creates, renames or changes a tag, and each code belongs to one tag at most; a test fails when a code the analysis or the anomalies know has no tag and is not listed as untagged (the parts of a token, `jwt_header` and `jwt_payload`, which stand inside the finding of their token).

| Tag | Codes |
|---|---|
| `injection` | `sql_injection`, `xss`, `template_injection`, `shell_injection`, `crlf_injection`, `log4shell` |
| `path_probe` | `path_traversal`, `probe_path` |
| `scanner` | `scanner_user_agent`, `oast_domain` |
| `hidden_text` | `tag_characters`, `bidi_control`, `zero_width` |
| `header_spoofing` | `override_header`, `forwarding_untrusted` |
| `credentials` | `jwt`, `jwt_alg_none`, `basic_auth` |
| `weak_tls` | `tls_old_version`, `tls_weak_cipher` |
| `smuggling` | anomalies `duplicate_content_length`, `duplicate_transfer_encoding`, `content_length_with_transfer_encoding`, `transfer_encoding_ignored`, `chunk_extension`, `chunked_trailer_fields`, `chunked_malformed`, `duplicate_host`, `trailing_bytes` |
| `malformed` | anomalies `bare_lf`, `obs_fold`, `field_without_colon`, `space_before_colon`, `leading_empty_lines`, `request_rejected` (a request Skopos could not read whole) |
| `compression` | `compression_ratio`, anomalies `content_encoding_malformed`, `content_encoding_unsupported` |
| `obfuscated` | `percent_encoding` |
| `encoded` | `base64`, `hex`, `hash`, `high_entropy` |
| `incomplete` | `analysis_partial`, `analysis_failed`, anomalies `head_incomplete`, `fields_dropped`, `body_truncated` |

- The tags of a request are derived from its stored codes whenever it is read, so a change of the table needs no new analysis. A request the pass after writing has not reached has no tags yet.
- The store knows nothing of tags. The API turns each tag of the filter into a set of codes (`store.CodeSet`), and the store keeps a request that has at least one code of every set, of the right kind: `r.id IN (SELECT request_id FROM request_codes WHERE (kind = 'finding' AND code IN (…)) OR (kind = 'anomaly' AND code IN (…)))` for each set, every code a bound parameter. The conformance tests hold PostgreSQL to the same.
- Several tags must all hold, like every other condition. A tag that is not in the table, one given twice, an empty value, an empty element or another spelling (`Injection`) is refused with `400`.
- The web UI holds the names, sentences and colours of the tags; `go test ./internal/api -run TestTagIDsShared -update` writes the IDs and their order to `web/src/lib/testdata/tags.json`, which the tests of both sides compare with their own list.
