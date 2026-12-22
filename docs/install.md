# Installation

Skopos is one static binary for Linux with the web UI embedded. Each release on [GitHub](https://github.com/Nyktus/skopos/releases) has these files:

| File | Content |
|---|---|
| `skopos_<version>_linux_amd64.tar.gz`, `skopos_<version>_linux_arm64.tar.gz` | The binary `skopos` with `LICENSE`, `NOTICE`, `THIRD-PARTY-NOTICES.md` and `README.md` |
| `*.tar.gz.sbom.spdx.json` | The software bill of materials of each archive (SPDX): the Go modules in the binary |
| `checksums.txt` | The SHA-256 of every archive and SBOM |
| `checksums.txt.sigstore.json` | The signature of `checksums.txt` |

The binaries are built without cgo, so they run on any Linux of the architecture without further libraries. There are no builds for macOS or Windows; build from the source there (see [README.md](../README.md#build-from-source)).

## Check a download

The release workflow signs `checksums.txt` with [cosign](https://docs.sigstore.dev/cosign/) and no key of its own: the certificate in the signature names the workflow and the tag that produced the file, and the signature is recorded in a public transparency log. Check the signature first, then the archive against the checksums, before you run anything:

```sh
VERSION=0.1.0
cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json \
  --certificate-identity "https://github.com/Nyktus/skopos/.github/workflows/release.yml@refs/tags/v${VERSION}" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --check --ignore-missing checksums.txt
```

The first command prints `Verified OK`, the second `skopos_0.1.0_linux_amd64.tar.gz: OK` for the archive you downloaded. If either fails, do not use the file.

## Install

```sh
tar -xzf skopos_${VERSION}_linux_amd64.tar.gz skopos
sudo install -m 0755 skopos /usr/local/bin/skopos
skopos version
```

`skopos version` prints the version of the release, such as `skopos v0.1.0 go1.27.5 linux/amd64`. A binary built from a commit without a tag reports a pseudo-version instead.

Skopos reads its configuration from environment variables only; [configuration.md](configuration.md) lists them. The data directory defaults to `/data`, which suits a container; on a host, set `SKOPOS_DATA_DIR` to a directory that only the user running Skopos can read, such as `/var/lib/skopos`. A minimal start, with the web UI on loopback and the HTTPS capture listener on port 8443:

```sh
export SKOPOS_DATA_DIR=/var/lib/skopos
export SKOPOS_ADMIN_PASSWORD='at least 15 characters'
skopos
```

The web UI is then at `http://127.0.0.1:9090` on that host; from another machine, reach it through an SSH tunnel (`ssh -L 9090:127.0.0.1:9090 host`) or a TLS-terminating reverse proxy. Without a password, Skopos starts only while the UI listens on loopback.

## Upgrade

1. Check and unpack the new release as above.
2. Stop Skopos, replace the binary, start it again.

At start, Skopos applies the migrations of the database schema that the new release brings, in one transaction. Captured requests, groups and settings are kept; the analysis indexes stored requests again in the background when it has changed. Releases below 1.0 may still change configuration variables, the API and the codes of findings between minor versions; the notes of each release say what changed.

There is no way back to an older release with a database that a newer one has migrated: Skopos refuses a database whose schema is newer than the build knows. To be able to go back, copy the data directory while Skopos is stopped before an upgrade, and restore that copy together with the old binary.

Databases created by development builds before 0.1.0 are refused; delete them.
