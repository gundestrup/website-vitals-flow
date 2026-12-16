---
name: website-vitals-flow-mcp
description: Use this repository's WVF MCP to run authorized scans and inspect saved sites, runs, and jobs safely.
triggers:
  - user
  - model
---

# Website Vitals Flow MCP

Use this skill when an agent needs to operate the MCP server shipped by this
repository. For the full transport and REST reference, see
[docs/api.md](../../../docs/api.md); the current tool schemas and behavior are
defined in [internal/mcpserver/mcpserver.go](../../../internal/mcpserver/mcpserver.go).

## Connect and discover

- Discover the live `wvf` tools with `mcp_list_tools` before calling them. Use
  the returned schema if it differs from this local reference.
- Prefer the HTTP transport when `wvf serve` is already running:
  `http://127.0.0.1:8420/mcp`. It shares the daemon's job queue and dashboard.
- The stdio transport is `wvf mcp`; use it when no daemon is running or when a
  client requires stdio. Check whether the HTTP daemon is already running before
  starting another server.
- If tool discovery fails, do not guess the MCP call shape. Use the local
  implementation and docs to diagnose availability, or report that the MCP
  server is unavailable.

## Tool reference

| Tool | Arguments | Purpose |
| --- | --- | --- |
| `scan` | `url` (required); `deep`, `only`, `samples` (optional) | Run a measurement and persist its results |
| `sites` | None | List known sites |
| `history` | `site` (required), `limit` (optional) | List recent runs for a site key |
| `run` | `id` (required) | Read full details for a run, including timings and findings |
| `jobs` | `limit` (optional) | Inspect recent queued, running, completed, or failed scan jobs |
| `prune` | None | Apply retention rules across all sites |

`sites` is read-only; adding and removing sites are CLI/REST operations, not
MCP tools. Do not infer that a tool exists from a different WVF version.

## Run a scan

- Scan only a URL the user supplied or is authorized to test. Do not expand a
  single-site request into scans of unrelated targets or repeated runs.
- Use `only` to narrow measurement groups when appropriate. The current
  implementation accepts `ttfb`, `fcp`, `lcp`, `cls`, `tbt`, `inp`, `vitals`,
  `http`, `h3`, `images`, `js`, `css`, `deep`, and `psi`; combine values such
  as `lcp,cls`. Prefer the live schema if it changes.
- `deep` adds web-vitals attribution and Lighthouse work. Use it when requested
  or needed, not as the default for a simple baseline.
- A scan creates a run and may create/update the site's stored record. Treat
  it as a state-changing operation that makes network requests.
- MCP scans over HTTP use the daemon's single-slot job queue and may wait up to
  300 seconds. A timeout does not cancel the server-side job. If a call times
  out or returns a job ID, inspect `jobs` before submitting another scan; do
  not duplicate a scan that may still be running.
- `samples` is honored by the stdio transport only. The HTTP job queue carries
  `url`, `deep`, and `only`, so HTTP scans use the server's configured sample
  count. Do not promise an HTTP sample override.
- Use `run` for full findings and per-request timing; use `history` to compare
  recent runs for a site.

## Retention

`prune` applies retention rules across every site and may permanently remove
run history. Do not call it as routine cleanup. Explain the scope and get
explicit confirmation for the specific prune action first.
