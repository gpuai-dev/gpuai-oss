# What was removed or replaced

GPU.ai Open Source is built from GPU.ai's provisioning code. This file lists
what was taken out of that code base, or replaced, to make a self-hostable
release. It is kept at the level of components and categories.

Nothing listed here ships in this repository, in its history, or in its
tests and fixtures.

## Secrets, data and internal identifiers

| Removed | Replaced with |
| --- | --- |
| Every secret, credential, token and supplier API key, including CI and deployment secrets. | Nothing. Configuration comes from environment variables you set. Test fixtures use clearly fake values (`gpuai_test_...`, `tok_frp_test_...`, `mock-supplier-dev-key`). |
| Customer data of any kind: database rows, exports, logs, instance records, customer names and support-ticket details in comments. | A schema-only migration (`internal/db/migrations/0001_init.sql`). Test data is synthetic. |
| Hostnames, storage names and IP addresses of GPU.ai's hosted deployment. | `example.com` names and documentation IP ranges such as `203.0.113.0/24`. |
| Cloud account identifiers, resource names and infrastructure-as-code. | `deploy/docker-compose.yml` and `deploy/Dockerfile.gpuctl`. See [self-hosting.md](self-hosting.md). |
| Database dumps and data migrations. | One consolidated schema migration. |

## Hosted-platform services

| Removed | Notes |
| --- | --- |
| Billing: payments, invoices, credits, balances, spending limits and usage metering. | Prices pass through from suppliers. `GPUCTL_MARKUP_PCT` (default 0) is kept from the pricing path. There are no balance checks. |
| User accounts, sign-up, sessions, organizations and the device-login flow. | API keys stored as SHA-256 hashes in Postgres, created with `gpuctl apikey create` or `GPUCTL_BOOTSTRAP_API_KEY`. One default organization. |
| Account tiers, abuse screening and identity verification. | None. A self-hosted deployment trusts its own key holders. |
| Cloud-provider integrations: object storage, a secret store, managed database authentication and log shipping. | Postgres and Redis only. Bootstraps download tools from their public release URLs. |
| Error reporting to an external service. | Structured logs on stdout. |
| Operator alerting, email and all customer notifications. | Logs. |
| Webhooks and the instance-event publisher. | None. |
| Analytics. | None. |
| The web dashboard (frontend), its documentation site generator and every dashboard-only API route. | The `/v1` API, CLI, SDKs and MCP server. |
| Every admin and staff route and tool. | `gpuctl` subcommands (`migrate`, `apikey create`). |

## Product features outside provisioning

| Removed | Notes |
| --- | --- |
| Inference: chat completions, embeddings, image and video generation, model catalog, model VRAM sizing and media jobs. | Out of scope. |
| Fine-tuning jobs and training files. | Out of scope. |
| Templates and template deploys. | The template catalog ships empty, so a request with `template_id` is rejected. `template_id` was dropped from the OpenAPI spec. |
| Community features and the marketplace for community-supplied machines. | Out of scope. |
| Autolaunch, watch rules, market price history and reservations (the reserved tier). | Reserved-tier launches return an error. |
| Reliability scoring and scheduled probe launches. | The engine keeps its placement memory, host quarantine and circuit breakers. |
| Inbound authentication for suppliers. | Outbound OAuth client credentials to suppliers are kept (`SUPPLIER_OAUTH_*`). |
| `PATCH /v1/ssh-keys/{id}`. | Not part of the open-source API surface. |

## Supplier adapters

| Removed | Replaced with |
| --- | --- |
| The other supplier adapters, and every supplier-specific mapping, region label, trait entry, image table and test fixture. | The `generic` adapter for the Generic Supplier API, the `vultr` adapter as an example of a native adapter, and `examples/mock-supplier`. See [suppliers.md](suppliers.md). |
| Brand-keyed adapter trait tables. | `provider.RegisterTraits`, so any adapter can declare its own traits. |
| VM OS image tables that only mapped removed adapters. | None. `raw_vm` OS choices are empty. Vultr boots its default GPU image. |

## Changed behaviour

These were adapted, not removed, so the code runs on its own. The table
describes this repository. It is not a description of how the hosted platform
is built or operated.

| Area | GPU.ai Open Source |
| --- | --- |
| Reaching instances | Direct connect by default. An instance is `running` when the supplier reports it running with an IP, and callers connect to the supplier's IP and port. The FRP tunnel is optional (`FRP_TOKEN`). |
| Generic Supplier API | Optional `ssh_port` field on `GET /v1/instances/{id}`. Additive. |
| Stuck-provision reaper and auto-terminate | Run in a lifecycle sweeper, leader-elected through a Postgres advisory lock. They no longer depend on billing code. |
| Health dead-window credit | No-op hooks, because there are no balances to credit. |
| Supplier names in errors | The configured supplier slugs and names are scrubbed (`internal/privacy`), in place of a fixed list. |
| Default port | 8080, matching the OpenAPI `servers` URL. |
| Configuration | Environment variables only, documented in [configuration.md](configuration.md). |
| CLI login | `gpu login` stores an API key in `~/.config/gpu/credentials.json` and makes no network call. The hosted CLI signs in through a browser. |
| SDK and MCP packaging | Built from the checkout, marked private, never published. Release and publishing scripts were removed. |
| MCP tools | The 15 tools that map to the open-source API. Tools for hosted-only services were removed. |
| OpenAPI spec | The 12 paths in `openapi/v1.yaml`, with descriptions that referred to billing, templates, dashboards or hosted URLs rewritten. |
