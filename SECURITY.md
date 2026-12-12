# Security policy

## Supported versions

Only the latest release receives fixes.

| Version | Supported |
|---|---|
| 2.x | ✅ |
| 1.x | ❌ |

## Reporting a vulnerability

Do not open a public issue for a security problem.

- Email the maintainer, or
- Open a private report on the repository host (GitLab: *Issues → New issue →
  Confidential*; GitHub: *Security → Report a vulnerability*).

Please include:

- the affected route or package,
- a minimal reproduction (request, response, version),
- the impact you believe it has,
- whether the issue is already public.

You will get an acknowledgement within a few days. If the report is valid, a
fix ships in the next patch release and you are credited unless you ask not to
be.

## Scope

In scope:

- the HTTP surface: authentication bypass, request smuggling, SSRF through the
  `url`/`proxy` parameters,
- the proxy pool: credential leakage into logs or responses,
- the envelope: a state reported as solved without a real credential,
- the container image: an unnecessary binary, an escape, a bad file mode.

Out of scope:

- the behaviour of third-party challenge providers,
- rate limits applied to you by those providers,
- anything that requires a modified binary or a patched provider.

## Hardening notes for operators

- Set `CFBYPASS_KEY`. With no key the service accepts every caller; that is a
  local-development default, not a deployment.
- Terminate TLS in front of the process. The binary speaks plain HTTP.
- Keep `pool.txt` and `.env` out of version control. `.gitignore` already does
  this; check before you commit.
- Run as a non-root user. The container image already does (`65534:65534`).
- Bound the egress. The service only needs outbound 443.
