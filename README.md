<p align="center">
  <a href="https://gpu.ai">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="docs/assets/gpuai-logo-dark.png">
      <img src="docs/assets/gpuai-logo-light.png" alt="GPU.ai" width="300">
    </picture>
  </a>
</p>

# GPU.ai Open Source

GPU.ai Open Source is a self-hostable server for provisioning GPU instances
across suppliers. You run one API, connect it to the GPU suppliers you have
accounts with, and launch, list, reach and terminate instances through that
API, a CLI, SDKs or an MCP server. It is the provisioning engine that GPU.ai
runs, released with the hosted platform's billing, accounts and other
services removed.

## What is included

| Component | Path | Description |
| --- | --- | --- |
| `gpuctl` | `cmd/gpuctl` | The server. Serves the `/v1` API and runs the background workers that poll supplier availability, drive provisioning, check instance health and reconcile drift. Needs PostgreSQL and Redis. |
| Supplier framework | `internal/provider` | The adapter interface plus three adapters. `generic` talks to any supplier that implements the Generic Supplier API. `gpuai` rents real GPUs from GPU.ai and stays off until you connect an account. `vultr` is an example adapter for a real cloud. |
| Mock supplier | `examples/mock-supplier` | A reference implementation of the Generic Supplier API that runs each instance as a small SSH container on your Docker host. The quickstart uses it. |
| `gpu` CLI | `cmd/gpu` | Command-line client. |
| SDKs | `sdk/python`, `sdk/typescript` | Clients generated from `openapi/v1.yaml`. |
| MCP server | `mcp` | Exposes the API as tools to MCP clients such as Claude Code. |
| API spec | `openapi/v1.yaml` | OpenAPI 3.1 description of the API. The server embeds it and serves it at `/v1/openapi.json`. |
| Deployment | `deploy` | Dockerfile and docker-compose file for Postgres, Redis, gpuctl and the mock supplier. |

The API covers GPU types, the live offerings catalog, environments, instances,
asynchronous operations, SSH keys and private-registry credentials. The
endpoints, paths and JSON shapes match GPU.ai's hosted API.

## Quickstart

This brings up a complete deployment on one machine and launches an instance
on the mock supplier. You need git, Docker with the Compose plugin (2.24 or
newer) and an SSH client. Go is only needed to build from source.

**1. Start the stack.**

```sh
git clone https://github.com/gpuai-dev/gpuai-oss.git
cd gpuai-oss
docker compose -f deploy/docker-compose.yml --profile mock up -d --build
curl -fsS --retry 30 --retry-delay 1 --retry-all-errors http://localhost:8080/v1/health
```

The health check prints `{"status":"ok"}`. The server takes a few seconds to
start after `up` returns, so the check retries until it answers. The first
build takes a few minutes. The mock supplier needs the Docker socket to start instance
containers, so only run this profile on a machine you control.

**2. Create an API key.** The key is printed once and only its hash is stored.

```sh
KEY=$(docker compose -f deploy/docker-compose.yml exec -T gpuctl gpuctl apikey create --name admin)
```

**3. Install the CLI and point it at your server.**

```sh
brew install gpuai-dev/tap/gpu          # or: curl -fsSL https://gpu.ai/install | bash
export GPUAI_API_BASE=http://localhost:8080/v1
export GPUAI_API_KEY="$KEY"
```

This is GPU.ai's prebuilt `gpu` CLI. `GPUAI_API_BASE` sends it to your server
instead of GPU.ai's hosted API, and `GPUAI_API_KEY` is the key from step 2.
To build the CLI from this repository instead, see
[Install the CLI](#install-the-cli).

**4. Look at the catalog.** The mock supplier advertises three offerings.

```sh
gpu pricing -o table
```

If the list is empty, wait a few seconds. The server polls suppliers every 30
seconds and right after it starts.

**5. Register an SSH key.** This makes a dedicated key in `bin/`, which git
ignores.

```sh
mkdir -p bin
ssh-keygen -t ed25519 -N '' -f bin/quickstart_key
gpu keys create --name quickstart --public-key-file bin/quickstart_key.pub
```

**6. Launch an instance.**

```sh
gpu instances create -t rtx_4090 -o table
gpu instances list -o table
```

`create` waits until the launch operation succeeds and prints the instance,
including its ID (for example `gpu-1a2b3c4d`). The instance is `running` a few
seconds later.

**7. Connect to it.** Replace `<id>` with the instance ID. Arguments after `--`
go to `ssh`.

```sh
gpu instances ssh <id> -- -i bin/quickstart_key uname -a
```

Leave out `uname -a` for an interactive shell.

**8. Terminate it.**

```sh
gpu instances delete <id>
gpu instances list --all -o table
```

The instance shows as `terminated`, and the mock supplier has removed its
container. Stop the stack with
`docker compose -f deploy/docker-compose.yml --profile mock down -v`.

**9. Use real GPUs (optional).** Everything above ran on the mock supplier and
cost nothing. GPU.ai is built in as a supplier and stays off until it has an
API key. This step connects a GPU.ai account. After it, launches on GPU.ai
offerings rent real machines and are billed to your GPU.ai balance.

```sh
make build                 # ./bin/gpu, needs Go 1.26 or newer
./bin/gpu login --cloud
docker compose -f deploy/docker-compose.yml --profile mock up -d
./bin/gpu pricing -o table
```

This step uses the CLI built from this repository, because it has
`login --cloud` and asks before a billed launch. It reads the same
`GPUAI_API_BASE` and `GPUAI_API_KEY` you exported in step 3. `login --cloud`
opens the GPU.ai approval page in your browser, where you can sign up if you have no account. It also prints the
URL and a code, for a machine without a browser. The approval page lists what
the key can do: launch, read and terminate instances, manage SSH keys and read
the balance. It can do nothing else on your account. The key is written to
`deploy/.env` as `GPUAI_CLOUD_API_KEY` with file mode 0600 and is never
printed. The second command restarts gpuctl so it reads the key. GPU.ai
offerings then appear in the catalog next to the mock ones, with `yes` in the
`BILLED` column.

```sh
./bin/gpu instances create -t <gpu_type> --region <region> -o table
./bin/gpu instances delete <id>
```

Before a billed launch `./bin/gpu` shows the hourly price and asks you to
confirm. Scripts pass `--yes`. The prebuilt `gpu` does not know about `billed`
and launches without asking, so use `./bin/gpu` while GPU.ai is connected.
Billing runs until you terminate the instance, so terminate what you no longer
use, and consider `GPUAI_CLOUD_AUTO_TERMINATE_HOURS` so GPU.ai ends a machine
even if your server cannot. To go back to the mock supplier only, remove the
`GPUAI_CLOUD_API_KEY` line from `deploy/.env` and restart gpuctl. See
[docs/suppliers.md](docs/suppliers.md#the-gpuai-adapter) for what the adapter
does and its limits.

`scripts/e2e.sh` (or `make e2e`) runs the same flow against the API with curl.
CI runs it on every push.

## Install the CLI

**Prebuilt (no Go, under a minute).** GPU.ai publishes one `gpu` binary for
macOS and Linux, on amd64 and arm64. It talks to a self-hosted server when
`GPUAI_API_BASE` points at it.

```sh
brew install gpuai-dev/tap/gpu
# or
curl -fsSL https://gpu.ai/install | bash

export GPUAI_API_BASE=http://localhost:8080/v1    # your gpuctl, including /v1
export GPUAI_API_KEY=<key from gpuctl apikey create>
```

The install script puts `gpu` in `/usr/local/bin` and may ask for sudo. Set
`INSTALL_DIR` to install elsewhere, for example
`curl -fsSL https://gpu.ai/install | INSTALL_DIR=$HOME/.local/bin bash`.

Three things to know about the prebuilt CLI on a self-hosted server:

- Use the two environment variables above. Its `gpu login` signs in to
  GPU.ai's hosted platform, not to your server.
- It also carries commands for hosted services that this repository does not
  include (billing, inference, jobs and others). Against your server they
  answer `this server has no such endpoint`. Catalog, instances, SSH keys,
  operations and `gpu instances ssh` work.
- It ends an instance with `gpu instances delete <id>`.

**From source.** The CLI in `cmd/gpu` has only the commands this server
supports, and `gpu login` stores a key for your own server. It needs Go 1.26
or newer.

```sh
make build                # ./bin/gpu, next to ./bin/gpuctl and ./bin/mock-supplier
# or
go install ./cmd/gpu      # into $(go env GOPATH)/bin
echo "$KEY" | ./bin/gpu login --stdin --api-base http://localhost:8080/v1
```

Both builds are named `gpu` and read the same `~/.config/gpu/credentials.json`.
If you use GPU.ai's hosted platform from the same machine, keep the source
build at `./bin/gpu` instead of installing it on your `PATH`, and prefer the
environment variables over `gpu login` for your own server.

The server itself is not shipped as a prebuilt binary. It needs PostgreSQL and
Redis beside it, so Docker Compose stays the supported way to run it.

See [docs/cli.md](docs/cli.md) for every command.

## Use your own suppliers

Point `GENERIC_SUPPLIERS` at suppliers that implement the Generic Supplier
API, or set `VULTR_API_KEY` to enable the Vultr adapter, whose results vary by
plan and region (see [docs/suppliers.md](docs/suppliers.md)). GPU.ai itself is
a built-in supplier, connected with `gpu login --cloud` as in step 9 of the
quickstart. Put the values in a
`deploy/.env` file (start with `cp .env.example deploy/.env`) and restart
with `docker compose -f deploy/docker-compose.yml up -d`. Leave out
`--profile mock` once you no longer need the mock supplier.

```sh
GENERIC_SUPPLIERS=[{"slug":"acme-gpu","name":"Acme GPU","base_url":"https://gpu-api.example.com","api_key":"replace-me"}]
```

Supplier names are kept out of API responses. Operators see them in the
server logs. The catalog does say whether an offering is `billed`, which
means launching it spends real money on an account you connected. It does not
say which supplier is paid.

## Documentation

| Document | Contents |
| --- | --- |
| [docs/architecture.md](docs/architecture.md) | Components, the path of a launch, background loops and the data model. |
| [docs/configuration.md](docs/configuration.md) | Every environment variable. |
| [docs/suppliers.md](docs/suppliers.md) | The Generic Supplier API, the built-in GPU.ai adapter and how to write an adapter. |
| [docs/self-hosting.md](docs/self-hosting.md) | TLS, backups, scaling and upgrades for a real deployment. |
| [docs/cli.md](docs/cli.md) | The `gpu` CLI. |
| [docs/sdk.md](docs/sdk.md) | The Python and TypeScript SDKs. |
| [docs/mcp.md](docs/mcp.md) | The MCP server. |
| [docs/REMOVED.md](docs/REMOVED.md) | What was removed or replaced from GPU.ai's hosted platform. |

## Development

```sh
make test     # Go, SDK and MCP tests
make lint     # gofmt, go vet and scripts/check-forbidden.sh
make e2e      # the quickstart, end to end
```

See [CONTRIBUTING.md](CONTRIBUTING.md). Report security issues as described in
[SECURITY.md](SECURITY.md).

Significant contributions may earn GPU.ai credits. See [Bounties](CONTRIBUTING.md#bounties).

## License

Apache License 2.0. See [LICENSE](LICENSE).
