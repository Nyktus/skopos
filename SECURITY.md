# Security Policy

Skopos receives requests from untrusted sources by design and shows their content to analysts. A flaw in how it parses, stores or displays a request can turn a captured payload into an attack on the analyst. We treat vulnerability reports with priority.

## Supported versions

Until version 1.0, only the latest release and the `main` branch receive security fixes.

## Reporting a vulnerability

Do not open a public issue, discussion or pull request for a vulnerability.

Report it privately through **GitHub private vulnerability reporting**: open a draft advisory in the *Security* tab of this repository.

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
- the reference deployment configuration.

Of particular interest are captured requests that:

- execute script, load resources or change the page in the web UI,
- inject commands, control sequences or misleading text into exports, logs or the clipboard,
- reach the web UI or its API through the capture listener,
- exhaust memory, disk or CPU despite the configured limits.
