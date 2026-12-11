# Skopos

**Self-hosted HTTP request inspection and forensics.**

Skopos receives HTTP requests and breaks them down for analysis: request line, headers, query parameters, cookies, body, sizes, TLS parameters and the raw bytes as they arrived on the wire. It highlights known patterns such as encoded values, hashes, tokens and common attack payloads, and lets you search and filter across everything it captured.

It is built for the moment when a firewall or load balancer shows you that a request arrived, but not what it contained. Route the traffic to Skopos, or send requests to it directly with curl or any other client.

> **Status:** early development. Nothing here is ready for use yet.

## Planned features

- **Groups** by path prefix and optional host, matched in a user-defined order. A group on `/` catches everything that no other group takes.
- **Capture windows:** start and stop each group, or all of them at once. Each group records a configurable number of requests (25 by default) and then stops on its own, so that a flood never fills the disk.
- **All methods, all requests:** every HTTP method is accepted, and malformed requests are recorded as well.
- **Forensic detail:** raw bytes with the original header order and case, a hex view, TLS version, cipher suite, SNI, ALPN and a JA4 fingerprint when Skopos terminates TLS itself; client and TLS details from trusted proxies when it does not.
- **Pattern highlighting** for encodings, hashes, JWTs, high-entropy values and known attack payloads.
- **Search and filters** across headers, query parameters and bodies.
- **Configurable responses** per group. Mocking from an OpenAPI document is planned for a later release.
- **Storage** in SQLite for a single container, or PostgreSQL for platforms without a reliable local disk, such as Azure App Service.

## Security

Every captured request is treated as hostile. Skopos never renders, executes or follows anything it captured, and its user interface shows captured data as text only. See [SECURITY.md](SECURITY.md) to report a vulnerability.

## License

Skopos is licensed under the [Apache License, Version 2.0](LICENSE).
