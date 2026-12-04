# Security Policy

## Supported Versions

We release patches and security updates for the latest code on the `main` branch.

| Version | Supported          |
| ------- | ------------------ |
| main    | :white_check_mark: |

## Reporting a Vulnerability

If you discover a security vulnerability within Herbie, please do **not** open a public issue. Publicly disclosing a vulnerability can put the community and users at risk.

Instead, please send an email directly to:
**abubakar@casemaxplus.com**

Please include in your report:
- A clear description of the vulnerability
- Step-by-step instructions or proof-of-concept to reproduce the issue
- Potential impact and any suggested mitigations if known

We will acknowledge receipt of your vulnerability report within 48 hours, validate the findings, and work on a fix before public disclosure.

## Operating Herbie securely

Stored provider keys and tool credentials are encrypted at rest by the credentials vault. Set
`CREDENTIAL_ENCRYPTION_KEY` explicitly (otherwise it falls back to `JWT_SECRET`), keep backups and
keys in separate places, and follow the rotation and restore procedures in
[docs/operations.md](docs/operations.md). Note that `tools.headers` and `mcp_servers.headers` are
not vault-encrypted.
