# AGENTS.md

Instructions for coding agents working in this repository.

## Project

Skopos is a self-hosted tool for HTTP request inspection and forensics. It captures HTTP requests, breaks them down into a structured view, highlights known patterns and lets analysts search across what it captured. Every captured request is hostile input. Correctness and security take priority over speed and feature count.

The project is in early development. Prefer a clean design over compatibility with earlier drafts of unreleased code.

## Required reading

Read this before changing code. It is binding:

- [docs/development/secure-coding.md](docs/development/secure-coding.md)

## Stack

| Component | Technology |
|---|---|
| Server | Go, standard library `net/http` and `crypto/tls` |
| Storage | SQLite (default, pure Go driver without cgo) or PostgreSQL, behind one store interface |
| Web UI | Vue 3, TypeScript, Vite, embedded into the server binary (`web/`, build output in `web/dist`) |
| Live updates | Server-Sent Events |
| Container | Distroless static image, non-root, read-only root file system |

One instance serves one team. There is no multi-tenancy.

## Architecture

The binary `skopos` runs one or both roles in a process:

| Role | Responsibility | Exposure |
|---|---|---|
| `capture` | Accepts every request, matches it to a group, records it and sends the response of the group | Untrusted networks |
| `ui` | Web UI and its API: groups, captured requests, analysis, search | Analysts only |

Both roles share nothing but the store. Live updates between processes go through the store (PostgreSQL `LISTEN`/`NOTIFY`; in-process with SQLite).

Listener modes:

- **Two listeners** (default): capture and UI on separate ports; the UI listens on loopback only unless configured otherwise.
- **Single port**, for platforms that route one port to a container (Azure App Service): the UI answers only on a configured admin host name and always requires sign-in; every other request is captured.
- **Separate processes:** one instance runs `capture`, another `ui`, sharing a PostgreSQL database.

Sign-in is HTTP Basic authentication with one account: `SKOPOS_ADMIN_USER` (default `admin`) and `SKOPOS_ADMIN_PASSWORD`. Setting the password enables it. A UI that listens on anything but loopback requires it; without a password, the server refuses to start.

## Domain language

| Term | Meaning |
|---|---|
| Group | A rule that assigns captured requests: a path prefix, an optional host, a position in the order, a limit, a state and a response. The first matching group in the order takes the request. A group on `/` catches the rest. |
| Capture window | The period between starting a group and its stop. A group records up to its limit per window and stops on its own when the limit is reached. |
| Captured request | One recorded request: raw bytes, parsed structure, connection and TLS details, findings. |
| Malformed request | Bytes that did not parse as an HTTP request. Recorded with what could be read; never answered beyond closing the connection or a `400`. |
| Finding | A pattern that the analysis recognized in a captured request, with its location and kind. |
| Trusted proxy | A peer address range whose forwarding headers (client address, scheme, TLS details) are believed. Headers from any other peer are shown as data only. |

## Non-negotiable invariants

Never weaken these without an explicit decision by a maintainer:

1. Captured data is never executed, rendered as markup, followed as a URL, or used to build a file path, a shell command or SQL.
2. The web UI shows captured data as text only. `v-html`, `innerHTML` and their equivalents are forbidden for anything derived from captured data.
3. The capture listener never serves the web UI or its API. In single-port mode, only the admin host does, and only after sign-in.
4. Every request on the capture listener that is not recorded (group stopped, limit reached, no matching group) gets the identical `404` response.
5. Capturing never blocks on storage. Under pressure, requests are dropped and counted, and the count is shown.
6. Every input is bounded: header size, body size, decompressed size, connection time, stored bytes in total.
7. Forwarding headers are believed only from trusted proxies.
8. Skopos never sends a request because of captured data: no replay, no forwarding, no fetching of URLs it found.
9. SQL is parameterized.
10. Nothing is loaded from external sources at runtime, and nothing phones home.

## Working rules

- Keep changes within the scope of the task. Report unrelated problems instead of fixing them on the side.
- Do not add a dependency without asking. Explain why the standard library is not enough.
- Write or update tests with every change. A bug fix includes a regression test that fails without the fix. Parsers and the analysis get tests with hostile input.
- Both stores pass the same conformance tests.
- Comments explain *why*, in English. No history, no ticket identifiers, no commented-out code.
- Every new source file starts with an SPDX header:
  ```
  // SPDX-FileCopyrightText: The Skopos Authors
  // SPDX-License-Identifier: Apache-2.0
  ```
- Commits follow Conventional Commits and carry a DCO sign-off (`git commit -s`).
- Do not commit secrets, `.env` files, databases or generated build output.
- Directories are created when their first code lands. Do not add placeholder files. The one exception will be `web/dist/.gitkeep`, which the embedding of the web UI needs.
- `.localdev/` contains private planning notes. It is not part of the repository. Never reference it from tracked files.

## Commands

| Command | Purpose |
|---|---|
| `make test` | Unit tests with the race detector |
| `make lint` | Linters and formatting checks |
| `make fmt` | Format the code |
| `make vuln` | Scan for known vulnerabilities in the dependencies |
| `make secrets` | Scan the working tree for committed secrets |
| `make check` | Lint, tests, vulnerability scan and `go.mod` check, for the server and the web UI |
| `make web-build` | Build the web UI into `web/dist` |
| `make build` | Build the web UI, then the binary |

Tool versions are pinned in the `Makefile`; do not install linters globally or add tools to `go.mod`. The web UI has its own rules for npm packages in [docs/development/web.md](docs/development/web.md).
