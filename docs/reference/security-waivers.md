# Security waivers and overrides

## Active advisory waivers

There are none. `js-audit`, `vuln-scan`, and `pip-audit` passed without a waiver on 2026-12-27. A new waiver must record
the finding, the reason, where it applies, and a revisit date here.

## Dependency overrides

An override moves a transitive dependency to a patched release. It removes a finding and waives nothing. Revisit each
one on 2027-03-27, or earlier when the parent dependency moves past the affected range.

### pnpm (`pnpm-workspace.yaml`)

| Override               | Advisories it answers                                                    |
| ---------------------- | ------------------------------------------------------------------------ |
| `katex` 0.18.10        | GHSA-238p-pmpm-9mq7                                                      |
| `markdown-it` 15.0.3   | GHSA-r7fv-28h4-cvq7, GHSA-vfgh-jcmw-g37q, GHSA-gfr2-rv44-r23c            |
| `smol-toml` 1.9.1      | GHSA-r4xh-jqrq-34v2                                                      |
| `js-yaml@<4.3.3` 4.3.3 | GHSA-2xrw-5p2q-h55j                                                      |
| `es-toolkit` 1.54.0    | No finding when removed on 2026-12-27; kept to hold the patched release. |
| `fast-uri` 3.1.9       | No finding when removed on 2026-12-27; kept to hold the patched release. |
| `semver` 7.8.6         | No finding when removed on 2026-12-27; kept to hold the patched release. |

### uv (`pyproject.toml`)

Semgrep 1.189.0 pins `mcp` to 1.29.0 and requires `wcmatch` below 9, so uv needs an override for each.

| Override         | Advisories it answers                                                              |
| ---------------- | ---------------------------------------------------------------------------------- |
| `mcp` 1.30.0     | CVE-2026-59951, CVE-2026-116684, CVE-2026-116685, CVE-2026-116686, CVE-2026-115563 |
| `wcmatch` 13.0.0 | CVE-2026-132276, CVE-2026-141598                                                   |

## Lint suppressions

Each suppression keeps its reason where it is written:

- `.golangci.yml` comments each disabled linter and exclusion rule.
- Each Go `//nolint` comment names one linter and a reason; `nolintlint` enforces both.
- Each `shellcheck disable` comment sits beside its reason in the script.
- `.oxlintrc.json`, `tsconfig.json`, and `.semgrepignore` exclude the Semgrep rule test inputs.
