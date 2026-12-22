# Skopos

**Self-hosted HTTP request inspection and forensics.**

Skopos receives HTTP requests and breaks them down for analysis: request line, headers, query parameters, cookies, body, sizes, TLS parameters and the raw bytes as they arrived on the wire. It highlights known patterns such as encoded values, hashes, tokens and common attack payloads, and lets you search and filter across everything it captured.

It is built for the moment when a firewall or load balancer shows you that a request arrived, but not what it contained. Route the traffic to Skopos, or send requests to it directly with curl or any other client.

> **Status: 0.x.** Configuration, API and findings may still change between minor versions; the database schema is migrated, so captured data survives an upgrade.

## What Skopos does

- **Groups** by path prefix and optional host, matched in an order you set. The first matching group takes the request; a group on `/` catches everything that no other group takes.
- **Capture windows:** start and stop each group, or all of them at once. A group records up to its limit per window (25 by default, at most 10,000) and then stops on its own. Every request that is not recorded gets the same `404`, so a sender cannot tell whether a group runs.
- **Configurable responses** per group: status, headers and body.
- **All methods, all requests:** every HTTP method is accepted. Requests that the HTTP server rejects as malformed are recorded too, with what arrived of them.
- **Forensic detail:** raw bytes with the original order and case of the header fields, a hex view, bytes that followed the request, and control and invisible characters shown as visible markers.
- **TLS:** the HTTPS capture listener terminates TLS with a certificate authority of its own and records version, cipher suite, server name (SNI), offered protocols (ALPN) and the JA4 fingerprint of the ClientHello. TLS 1.0 and 1.1 can be accepted to record old clients.
- **Trusted proxies:** behind a proxy, Skopos believes forwarding headers only from address ranges you configure, and shows what the connection said beside what the proxy reported.
- **Analysis:** findings for JWTs, hashes, hex and Base64 values, high-entropy tokens, suspicious percent encoding, scanners, out-of-band testing domains, markers of common injection attacks, hidden Unicode text, spoofed forwarding and override headers, and weak TLS. Structural anomalies point at smuggling and malformed framing. Thirteen fixed tags group them for the list.
- **Decompression** of gzip, deflate, Brotli and zstd bodies for analysis, search and display, with limits on the bytes read and produced; the stored bytes stay as received.
- **Search and filters** across heads and bodies, by group, time, method, body size, client address, JA4, finding, anomaly and tag.
- **Exports:** raw bytes, HAR, and a curl command that is offered only when every character in it is visible.
- **Deleting** single requests, a selection or a whole group. Skopos also removes what deleted requests leave in the database files, as far as SQLite allows (see [storage](docs/development/storage.md#what-a-deletion-leaves-behind)).
- **Web UI** with live updates, light and dark. It loads nothing from other hosts and shows captured data as text only.

Not in 0.1.0: PostgreSQL, the single-port mode for platforms such as Azure App Service, running the capture and UI roles in separate processes, a container image, and responses generated from an OpenAPI document. Skopos stores its data in SQLite.

## Quickstart

Download the archive for your architecture, `checksums.txt` and `checksums.txt.sigstore.json` from the [releases](https://github.com/Nyktus/skopos/releases). Check the signature with [cosign](https://docs.sigstore.dev/cosign/), then the archive:

```sh
VERSION=0.1.0
cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json \
  --certificate-identity "https://github.com/Nyktus/skopos/.github/workflows/release.yml@refs/tags/v${VERSION}" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --check --ignore-missing checksums.txt
tar -xzf skopos_${VERSION}_linux_amd64.tar.gz skopos
```

Start it with a data directory and a password:

```sh
SKOPOS_DATA_DIR="$HOME/skopos-data" SKOPOS_ADMIN_PASSWORD='at least 15 characters' ./skopos
```

The web UI listens on `http://127.0.0.1:9090`, on loopback only; reach it from another machine through an SSH tunnel or a TLS-terminating reverse proxy. The HTTPS capture listener is on port 8443. Create a group in the UI, start it, and send a request; Skopos creates its CA in the data directory at the first start:

```sh
curl --cacert "$HOME/skopos-data/capture-ca.pem" https://localhost:8443/hello
```

[docs/install.md](docs/install.md) describes installing and upgrading, [docs/configuration.md](docs/configuration.md) every setting, including the plain HTTP listener and the limits.

## Build from source

You need Go (the version in `go.mod`), Node.js (the version in `web/.node-version`), npm and `make`.

```sh
make build        # builds the web UI, then bin/skopos
make check        # lint, tests and vulnerability scans for the server and the web UI
```

`compose.yaml` builds and runs a local container from the `Dockerfile`, after `make web-build`.

## Documentation

- [docs/install.md](docs/install.md): release files, checking a download, installing, upgrading
- [docs/configuration.md](docs/configuration.md): every environment variable
- [docs/development/](docs/development/): capture, groups, analysis, search, storage, API, web UI and the rules for secure code

## Contributing

Contributions are welcome. Please read [AGENTS.md](AGENTS.md) and [docs/development/secure-coding.md](docs/development/secure-coding.md) first: they hold the invariants and rules that every change follows.

- Run `make check` and `make secrets` before you open a pull request, and add tests with every change.
- Write the title of the pull request as a [Conventional Commit](https://www.conventionalcommits.org/); squash merging makes it the commit message and the changelog entry.
- Sign off every commit (`git commit -s`) to certify the [Developer Certificate of Origin](https://developercertificate.org/).
- Ask before adding a dependency.
- Report vulnerabilities privately as described in [SECURITY.md](SECURITY.md), never in a public issue.

## Security

Every captured request is treated as hostile. Skopos never renders, executes or follows anything it captured, and its user interface shows captured data as text only. See [SECURITY.md](SECURITY.md) to report a vulnerability.

## License

Skopos is licensed under the [Apache License, Version 2.0](LICENSE). The binary contains third-party software under its own licenses; see [NOTICE](NOTICE) and [THIRD-PARTY-NOTICES.md](THIRD-PARTY-NOTICES.md).
