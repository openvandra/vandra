# Security Policy

## Supported Versions

Only the latest published release receives security updates.

| Version        | Supported |
| -------------- | --------- |
| Latest release | Yes       |
| Older releases | No        |

## Reporting a Vulnerability

Do not open a public issue, pull request, or discussion for an undisclosed
security vulnerability.

Report vulnerabilities privately through GitHub's private vulnerability
reporting on this repository (**Security → Advisories → Report a
vulnerability**).

Include:

- The affected component and version (release tag or commit SHA), plus OS and platform.
- Step-by-step reproduction instructions or a minimal proof of concept.
- The security impact: what boundary is bypassed, what an attacker gains, and any prerequisites.
- Relevant logs or traces, with tokens, keys, invitation links, credentials, local paths, and personal information removed.

## Scope

The following are in scope as security issues:

- **Pairing and device admission**: Bypassing keywire device identity or
  handshake authentication, six-digit pairing approval, invitation expiry or
  single-use enforcement, `VANDRA_PAIRING_TRUSTED_HOSTS` or Origin validation,
  Node password checks, OIDC or external admission plugin boundaries, or
  device and owner revocation.
- **Permissions and access tokens**: Escalating beyond a token's level
  (`Read`, `Message`, `Control`, `Manage`) or scope (session, project, Node,
  Network), bypassing device-only approval gates (such as secret requests or
  link prompts), accepting expired or revoked tokens, or cross-origin and DNS
  rebinding access to `/api` or `/mcp`.
- **Path and repository protection**: Reading or streaming files outside
  allowed directories or across symlinks and traversal paths, bypassing the
  private-path filter (`private-paths.json`, built-in sensitive directories, or
  Windows UNC and device namespace path checks), or executing untrusted git
  hooks, filters, or commands from hostile repositories.
- **Signed updates**: Bypassing Ed25519 release manifest signature checks,
  SHA-256 package digest verification, build-stamp downgrade protection, or
  macOS code-signature and Team ID verification during self-update.
- **Relay, Exit, and guest boundaries**: Breaking end-to-end encryption or
  Network membership checks on a relay, escaping guest share restrictions,
  crossing Exit grant or isolation boundaries, bypassing Claude Code sealed
  snapshot encryption or RAM-backed Exit storage when active on macOS or
  Linux, or leaking stored agent or provider credentials.

## Out of Scope

- **Agent plugins**: Plugins run unsandboxed as the Node's OS user and inherit
  its environment; only add plugins you trust.
- **Exit host and fallback limits**: Whoever controls a lending machine can
  read a live borrowed turn's memory on that machine. Plaintext disk fallback
  (on Windows, or when macOS/Linux RAM storage or vault setup fails) and
  unencrypted Linux swap are documented limitations rather than enforced
  security boundaries in default mode.
- **Plain HTTP on a LAN**: `--lan` and `--lan-api` serve unencrypted HTTP by
  design and are intended only for trusted local networks.
- **Third-party coding agents**: Vulnerabilities in external agent tools
  themselves should be reported to their respective maintainers.
