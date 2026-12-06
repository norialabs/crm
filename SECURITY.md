# Security Policy

## Reporting a vulnerability

Do not open a public GitHub issue for security vulnerabilities.

Instead, report vulnerabilities privately through GitHub Security Advisories on this repository
(Security -> Advisories -> Report a vulnerability), or email `security@noria.co.ke` with:

- A description of the vulnerability and its potential impact.
- Steps to reproduce or a proof of concept.
- Any suggested fix, if you have one.

We aim to acknowledge reports within 48 hours and provide a timeline for a fix once confirmed.

## Scope

Security issues we take especially seriously include:

- Cross-workspace data access or bypassing PostgreSQL row-level security.
- Authentication, session, 2FA, passkey, OAuth or API token bypasses.
- Remote code execution, SQL injection, XSS, CSRF or SSRF.
- Unauthorized AI tool execution or approval bypasses.

## Supported versions

Only the latest release on `main` receives security fixes.
