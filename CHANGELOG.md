# Changelog

All notable changes to this project are documented here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

First version. A CLI and MCP server covering all 74 operations in Hologram's published OpenAPI document, generated into an embedded catalogue so both surfaces expose the same operations, parameters, types and required fields.

### Added

- `hologramctl` CLI with one command per operation, grouped by area, taking documented parameters as flags. List parameters accept comma-separated values or JSON arrays, and request bodies can be given whole with `--json`.
- `hologramctl call` to run an operation by operationId, and `hologramctl api` for a raw request to any path.
- `hologramctl operations` and `hologramctl describe` for discovery.
- `hologramctl auth init` and `hologramctl auth check`, the second showing the key's user and every organization it reaches.
- A default organization (`org_id` or `HOLOGRAM_ORGID`) applied to the `orgid` query filter, never to a body `orgid`, which names a destination.
- `--all` to follow pagination, `--envelope` to see pagination fields, `--fields` with dotted paths, table output, and `--dry-run`.
- Retries with backoff on HTTP 429, as Hologram's docs ask.
- `hologramctl mcp`, an MCP server exposing the whole API through three tools, each declaring all four annotation hints explicitly. `hologram_call`'s follow the server's mode.
- `cmd/gen-catalog` to fetch the spec, regenerate the catalogue, verify it, and report changes between two specs.
- Scheduled workflows: spec drift PRs with a caller-facing change report and oasdiff's breaking-change check, and a live contract check that validates real responses against the documented schemas.

### Contract check

- Confirmed spec deviations are tracked in `internal/contract/known.go`: logged as known, failed only if new, and flagged as stale once they stop occurring. First live run found `registered` returned as `YYYY-MM-DD HH:MM:SS` where the spec documents RFC 3339, and an undocumented 400 from `/devices/locations` on an account with no SIMs.
- `HOLOGRAM_ORGID` scopes the live sweep to one organization, so per-SIM endpoints are checked against a real SIM.

### Security

- The MCP server is read-only by default. Changes need `--allow-writes`, and anything that can cost money needs `--allow-billable`. Refused calls never reach Hologram, and each refusal names the CLI command to run instead.
- Classification can depend on parameter values: changing SIM state is a plain write for `pause`, billable for `live`, and destructive for `deactivate`. Only values the classification names are trusted; anything else is treated as the most severe.
- Reading or regenerating the API key is never available over MCP.
- Every operation needs a reviewed classification before the catalogue will generate, so a new endpoint cannot reach the MCP server on a guess.
- Pagination links pointing at any host other than the configured endpoint are refused, so the API key cannot be sent elsewhere.
- The config file is forced to owner-only permissions on every write, and a world-readable config is reported on load.

[Unreleased]: https://github.com/maxdubrinsky/hologramctl/commits/main
