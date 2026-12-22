# Security Policy

Skopos receives requests from untrusted sources by design and shows their content to analysts. A flaw in how it parses, stores or displays a request can turn a captured payload into an attack on the analyst. We treat vulnerability reports with priority.

## Supported versions

| Version | Security fixes |
|---|---|
| Latest 0.x release | Yes |
| Older 0.x releases | No: upgrade to the latest release |
| `main` | Yes |

Until version 1.0, a fix ships in a new release of the latest minor version. [docs/install.md](docs/install.md) describes how to check a release and upgrade.

## Reporting a vulnerability

Do not open a public issue, discussion or pull request for a vulnerability.

Report it privately through **GitHub private vulnerability reporting**: open the [*Security* tab of the repository](https://github.com/Nyktus/skopos/security) and choose *Report a vulnerability*.

Please include:

- the affected component and version or commit,
- a description of the issue and its impact,
- steps to reproduce, ideally a minimal proof of concept,
- any known mitigation.

## What to expect

- An acknowledgement of your report within 7 days.
- An initial assessment within 14 days.
- Coordinated disclosure: we publish an advisory once a fix is available, and no later than 90 days after the report unless we agree on a different timeline with you.
- Credit in the advisory, unless you prefer to remain anonymous.

## Scope

In scope:

- the server, including the capture listener, the parsers and the analysis,
- the web UI,
- the release archives, their signatures and the workflows that build them,
- the reference deployment configuration (`Dockerfile`, `compose.yaml`).

Of particular interest are captured requests that:

- execute script, load resources or change the page in the web UI,
- inject commands, control sequences or misleading text into exports, logs or the clipboard,
- reach the web UI or its API through the capture listener,
- exhaust memory, disk or CPU despite the configured limits.
