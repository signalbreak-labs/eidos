# Security Policy

## Reporting a vulnerability

Please **do not** open a public issue for security vulnerabilities. Report them
privately through GitHub's
[private vulnerability reporting](https://docs.github.com/en/code-security/security-advisories/working-with-security-advisories/configuring-private-vulnerability-reporting-for-a-repository)
for this repository.

When reporting, include:

- A description of the vulnerability and its impact
- The affected version(s) and, if known, the commit(s) that introduced it
- Steps to reproduce, or a minimal proof of concept
- Any suggested fix, if you have one

You should receive a response acknowledging the report within a few business
days. We will work with you to understand and address the issue, and will
coordinate disclosure once a fix is available.

## Scope

This policy covers the `eidos` CLI, its HTTP API and MCP servers, and the
generated output. Note that eidos **generates** Terraform provider code from
OpenAPI specs — a spec is untrusted input:

- Text of a spec must never become code in the generated provider.
- Malformed or hostile specs must not crash eidos or make it use unlimited time
  or memory. They are reported as diagnostics.
- Fetching a spec from a URL applies an SSRF guard, size and time limits, and a
  list of allowed schemes. Credentials are only sent to the origin they are for.
- A local spec can only refer to files in its own directory tree, and specs from
  URLs, API requests or inline MCP arguments cannot refer to files at all.
- `eidos generate` only writes and deletes provider files below `--output`.

If you find a way to bypass those protections, please report it. The HTTP API
(`eidos api`) has no authentication or encryption and listens on the loopback
address by default; exposing it to a network is not supported without a proxy
that controls access.

## Supported versions

Security fixes are applied to the latest release. We do not maintain a
long-term-support branch; please upgrade to the newest release to receive fixes.
