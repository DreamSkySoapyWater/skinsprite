[简体中文](SECURITY.md) | English

# Security policy

## Supported versions

**This repository has not published a versioned release yet.** Only the latest commit on
`main` is maintained.

| Version | Supported |
|---------|-----------|
| latest commit on `main` | yes |
| any earlier commit | no |

Until the first tag exists, include the commit SHA you built from when reporting.

## Reporting a vulnerability

**Do not open a public issue, discussion post or pull request.**

Use GitHub's private security advisory channel:

<https://github.com/DreamSkySoapyWater/skinsprite/security/advisories/new>

(Repository page → Security → Advisories → Report a vulnerability.)

Please include where possible: reproduction steps, the affected commit/version, the input file
(if it is a synthetic probe, attach the generator code; do **not** attach a real user's skin),
and your assessment of the impact.

## Response time

- Acknowledgement within 3 business days.
- Initial assessment (valid or not, severity, rough fix plan) within 10 business days.
- Fix and disclosure timeline is agreed based on severity and how hard the issue is to
  reproduce; details are published only after a fix.

## Scope

Of particular interest:

- **Pre-decode resource exhaustion**: `png.Decode` allocates according to the dimensions the
  IHDR declares, so dimensions, bit depth and interlacing must be allowlisted via
  `png.DecodeConfig` or a hand-rolled IHDR parse before any decode. An input that bypasses that
  allowlist is a valid vulnerability. The decoder additionally caps the number of PNG chunks
  and the cumulative IDAT payload, so a legal-sized body cannot amplify CPU by carrying tens of
  thousands of empty chunks.
- Upload size-limit bypass, out-of-bounds reads/writes in multipart handling.
- **Header-amplification DoS**: `If-None-Match` is scanned in place; a request that turns a
  large header into large allocations is a valid report.
- Path traversal / arbitrary file read (the server should never read or write a user-supplied path).
- Response-header injection, injection into the hand-built JSON response.

Out of scope: output differences against upstream sss.1m3.jp (that is a bug — file a normal
issue or see the parity doc); dependency vulnerabilities (the project has zero third-party
dependencies).
