# hologramctl

A CLI and MCP server for the [Hologram](https://www.hologram.io) REST API: SIMs, usage, plans, tags, events, organizations and billing.

Every operation in Hologram's [published OpenAPI document](https://dashboard.hologram.io/api/1/docs/openapi.json) is reachable from both surfaces. The operation list, parameters, types and required fields are generated from that document into an embedded catalogue, so the CLI commands and the MCP tools never drift from each other. Hologram changes its API in place under `/api/1` without bumping the version, so a scheduled workflow watches the spec and opens a PR when it changes. See [Keeping up with the API](#keeping-up-with-the-api).

This is an independent project, not affiliated with Hologram.

## Install

```
go install github.com/maxdubrinsky/hologramctl@latest
```

## Setup

Get your API key from the Hologram dashboard under **Settings > API** (<https://dashboard.hologram.io/settings/api>). Then:

```
hologramctl auth init
hologramctl auth check
```

`auth check` shows the user the key belongs to and every organization it can reach.

The key lives in `~/.config/hologramctl/config.toml` (mode 0600). `HOLOGRAM_API_KEY` overrides the file, which is what MCP client configs and CI should use.

A key reaches every organization you belong to, and calls without an `orgid` act on your personal organization. To work in a team organization by default, set `org_id` in the config or `HOLOGRAM_ORGID`. It fills the `orgid` filter on operations that take one. It never fills an `orgid` in a request body, because there it names a destination (transferring SIMs, changing plans) and must be chosen on purpose.

## CLI

Operations are grouped by area, and each takes its API parameters as flags:

```
hologramctl sims get-devices --limit 10 --output table --fields id,name,state
hologramctl sims get-device --device-id 1234
hologramctl sims change-device-state-single --device-id 1234 --state pause
hologramctl sims change-device-usage-limit-bulk --deviceids 1234,5678 --smslimit 50
hologramctl usage get-daily-usage --deviceid 1234
hologramctl billing get-balance-data-for-org --org-id 5678
```

Flags are kebab-case. The spellings from the API docs (`--deviceId`, `--configuration_id`) work too. List parameters take comma-separated values or a JSON array, and any body can be given whole with `--json`.

Finding your way around:

```
hologramctl operations                    # every operation
hologramctl operations --group usage      # one group
hologramctl operations --search tag       # search names, paths and summaries
hologramctl describe getDevices           # parameters, where each goes, what it does
```

`hologramctl call` runs an operation by its operationId, and `hologramctl api` sends a raw request to any path, for an endpoint Hologram has added since the catalogue was generated:

```
hologramctl call getDevices -p limit=5 -p states=LIVE
hologramctl api /devices -q limit=1
```

Output is JSON by default. `--output table` renders lists as a table, and `--fields` narrows wide records (dotted names reach into nested objects, such as `lastsession.active`). List endpoints return one page; `--all` follows pagination to the end. `--envelope` shows the pagination fields alongside the data. `--dry-run` prints the request without sending it.

## MCP

```
hologramctl mcp
```

The server exposes three tools rather than 74, so the whole API is reachable without every operation costing space in the model's context:

| Tool | Purpose |
| --- | --- |
| `hologram_list_operations` | Group index, or the operations in a group, or a search |
| `hologram_describe_operation` | An operation's parameters, and whether it changes anything or costs money |
| `hologram_call` | Invoke an operation |

Client configuration:

```json
{
  "mcpServers": {
    "hologram": {
      "command": "hologramctl",
      "args": ["mcp"],
      "env": { "HOLOGRAM_API_KEY": "your-api-key" }
    }
  }
}
```

### What the server will and will not do

It is read-only unless told otherwise. A model can read the whole account by default but cannot change or spend anything by accident.

| Flag | Reads | Changes | Costs money |
| --- | --- | --- | --- |
| *(none)* | yes | refused | refused |
| `--allow-writes` | yes | yes | refused |
| `--allow-writes --allow-billable` | yes | yes | yes |

Every operation is classified as `read`, `write` or `destructive`, and separately flagged if it can cost money: activating SIMs, changing plans, resuming SIMs (which restarts their monthly charge), and sending SMS or cloud messages.

Some operations are only as risky as the values passed to them. Changing a SIM's state is a plain write with `state=pause`, billable with `state=live`, and destructive and billable with `state=deactivate`, which cannot be undone. So `--allow-writes` lets a model pause a runaway SIM but not resume or deactivate one. Only the values the classification names are trusted. Any other value, including one Hologram adds later, is treated as the most severe.

Reading or regenerating the API key is never available over MCP, whatever the flags. Reading it would put the key in the model's context, and regenerating it revokes the key the server is running on.

Refused calls never reach Hologram, and parameters are validated against the documented signature before any call goes out. Each refusal names the CLI command to run instead, so the model can hand the action back to you.

## Keeping up with the API

Three things keep this tool honest about an API that changes without notice:

- **Spec drift** (`.github/workflows/spec-drift.yml`, daily). Fetches Hologram's OpenAPI document. If it changed, it opens a PR with the new spec and regenerated catalogue, and a report of what changed for callers (operations removed or moved, parameters removed, retyped or newly required) plus [oasdiff](https://github.com/oasdiff/oasdiff)'s breaking-change check, which also covers response schemas. Breaking changes get a `breaking` label.
- **Reviewed classification** (`cmd/gen-catalog/policy.go`). Every operation has a person's decision about whether it is safe to hand to a model. The spec cannot say that, so a new operation fails CI until someone classifies it, and the MCP server's gates never rest on a guess.
- **Live contract check** (`.github/workflows/contract.yml`, daily). Calls read-only endpoints with a real key and validates the responses against the documented schemas. This catches the API drifting from its own docs, like a field turning `null` or changing type. It needs a `HOLOGRAM_API_KEY` repository secret and skips without one. Set a `HOLOGRAM_ORGID` repository variable to check an organization that has SIMs; without it the API answers for the key owner's personal organization, which may have none, and the per-SIM probes skip. Confirmed mismatches are listed in `internal/contract/known.go` and logged rather than failed, so a failure always means something new. A failure opens a `contract-break` issue.

PRs opened with the default `GITHUB_TOKEN` do not trigger other workflows, so the drift workflow runs the test suite itself and puts the result in the PR. Add a `DRIFT_TOKEN` secret (a fine-grained token with contents and pull request write access on the repo) to have CI run on drift PRs as well.

Hologram's published document currently has one defect that stops strict OpenAPI 3.0 parsers from loading it (a JSON Schema tuple where a schema belongs). The generator repairs it in memory and says so. The committed spec keeps it as published, so the fix disappears from the log when Hologram fixes it upstream.

To regenerate by hand:

```
go run ./cmd/gen-catalog -fetch          # download the live spec, regenerate
go run ./cmd/gen-catalog -check          # verify the catalogue is current and reviewed
go run ./cmd/gen-catalog -diff old.json  # report changes against an older spec
HOLOGRAM_API_KEY=... HOLOGRAM_ORGID=... go test ./internal/contract -run TestLive -v
```

## Licence

MIT. See [LICENSE](LICENSE) and [NOTICE](NOTICE). The spec and the descriptions in the catalogue are Hologram's.
