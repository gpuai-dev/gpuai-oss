# CLI (`gpu`)

`gpu` is the command-line client for a GPU.ai Open Source server (`gpuctl`). It
lists GPU types and live offerings, launches and terminates instances, manages
SSH keys and registry credentials, and opens SSH sessions to running instances.

## Install

There are two ways to get a `gpu` binary.

**Prebuilt.** GPU.ai's released CLI for macOS and Linux (amd64 and arm64). No
Go toolchain is needed.

```sh
brew install gpuai-dev/tap/gpu
# or
curl -fsSL https://gpu.ai/install | bash
```

Point it at your server with two environment variables:

```sh
export GPUAI_API_BASE=http://localhost:8080/v1    # your gpuctl, including /v1
export GPUAI_API_KEY=<key from gpuctl apikey create>
```

The prebuilt CLI is the client for GPU.ai's hosted platform, so it differs
from the one in this repository in a few ways:

| | Prebuilt `gpu` | `gpu` built from `cmd/gpu` |
| --- | --- | --- |
| Where it points by default | GPU.ai's hosted API | `http://localhost:8080/v1` |
| `gpu login` | Signs in to GPU.ai's hosted platform in a browser. Do not use it for your own server. Set `GPUAI_API_BASE` and `GPUAI_API_KEY`. | Stores a `gpuctl apikey create` key and the API base. |
| API base saved by `gpu login` | Not read. Set `GPUAI_API_BASE` or pass `--api-base`. | Read. |
| Catalog, instances, SSH keys, operations, `instances ssh` | Work | Work |
| Ending an instance | `gpu instances delete <id>` | `gpu instances delete <id>`, alias `terminate` |
| `gpu instances update`, `gpu keys get` | Not available | Available |
| `gpu login --cloud` | Not available | Available |
| `gpu star` and the one-line star hint after a launch | Available | Available |
| Asking before a launch on `billed` capacity | Does not ask, and has no `BILLED` column | Asks, or needs `--yes` |
| Hosted-only commands (billing, inference, jobs, clusters and others) | Listed in `gpu --help`. On your server they answer `this server has no such endpoint`. | Not present |

Both are named `gpu` and share `~/.config/gpu/credentials.json`. On a machine
that also uses GPU.ai's hosted platform, run the source build as `./bin/gpu`
and keep it off your `PATH`.

**From source.** The CLI is a single Go binary with no runtime dependencies.

```sh
go build -o bin/gpu ./cmd/gpu
./bin/gpu version
```

Release builds can stamp version metadata with
`-ldflags "-X main.version=0.1.0 -X main.commit=$(git rev-parse --short HEAD) -X main.date=$(date -u +%F)"`.

## Configure

Every command except `login`, `logout`, `version` and `help` needs an API key.
Create one on the server, then store it with `gpu login`.

```sh
# on the server
gpuctl apikey create --name laptop

# on your machine; prompts for the key without echoing it
gpu login --api-base http://localhost:8080/v1

# or non-interactively
echo "$GPUAI_API_KEY" | gpu login --stdin --api-base https://gpu.example.com/v1
```

`gpu login` writes `~/.config/gpu/credentials.json` with mode 0600
(`$XDG_CONFIG_HOME/gpu/credentials.json` when `XDG_CONFIG_HOME` is set). It does
not contact the server. `gpu logout` deletes the file.

### Connect a GPU.ai account

`gpu login --cloud` is a different login. It does not change the credentials
above. It connects a GPU.ai account to your gpuctl as a supplier of real GPUs.

```sh
gpu login --cloud                      # from a gpuai-oss checkout, writes deploy/.env
gpu login --cloud --no-browser --env-file /etc/gpuctl/gpuctl.env
```

It opens the GPU.ai approval page in a browser, where you can sign up, and
prints the URL and a code for a machine without one. After you approve, it
stores the API key as `GPUAI_CLOUD_API_KEY` in the env file your gpuctl reads
(`--env-file`, default `deploy/.env`). The file is left with mode 0600 and the
key is never printed. If the API returns the account balance, the CLI prints
it. Restart gpuctl to load the key. From then on launches on GPU.ai offerings
are billed to your GPU.ai balance. See
[suppliers.md](suppliers.md#the-gpuai-adapter).

The key is restricted. The CLI asks GPU.ai for a key that can create, read and
terminate instances, manage SSH keys and read the balance (`instances: write`,
`ssh_keys: write`, `billing: read`), and nothing else. The approval page shows
that list before you approve, and the CLI prints the access of the key it
stored. If GPU.ai does not confirm the restriction, the CLI stops before it
shows you a code, so nothing is approved and no key is created. To go on
anyway, pass `--allow-full-access`. The CLI then warns before the approval and
again after it that the stored key is unrestricted, meaning it carries the
full API access of your account role. A key whose access differs from what was
requested is never stored.

`GPUAI_CLOUD_API_KEY` is a GPU.ai account key that only gpuctl reads. It is
not `GPUAI_API_KEY`, which is the key of your own gpuctl for this CLI, the
SDKs and the MCP server. Setting one never sets the other.

| Flag | Meaning |
| --- | --- |
| `--cloud` | Run the GPU.ai login instead of storing a gpuctl key. |
| `--env-file` | Env file to write the key to. Default `deploy/.env`. |
| `--allow-full-access` | Store an unrestricted key if GPU.ai cannot issue a restricted one. Without it the login stops. |
| `--no-browser` | Print the URL and code only. `GPU_BROWSER_DISABLED=1` does the same. |
| `--login-base`, `--cloud-api-base` | GPU.ai site and API to use. For testing. |

### Precedence

| Setting | Order, first match wins |
| --- | --- |
| API key | `GPUAI_API_KEY`, then `api_key` in credentials.json |
| API base | `--api-base`, then `GPUAI_API_BASE`, then `api_base` in credentials.json, then `http://localhost:8080/v1` (only with a key stored by `gpu login`) |

The CLI only sends the key where it is safe and meant to go:

- Over plain `http` it talks only to this machine (`localhost` or a loopback
  address). For an `http` server on another machine it stops with an error,
  because the key would cross the network unencrypted. Use `https`, or set
  `GPUAI_ALLOW_INSECURE_HTTP=1` on a network you trust.
- A key from `GPUAI_API_KEY` is not sent to the built-in default address. Other
  GPU.ai tools read the same variable, so say which server the key is for: set
  `GPUAI_API_BASE`, pass `--api-base`, or run `gpu login`.

The API base includes the `/v1` prefix. Commands that change state (create,
update, delete, key and credential changes) print the target host to stderr
before they run, so a command aimed at the wrong server is visible.

### Global flags

| Flag | Meaning |
| --- | --- |
| `--api-base <url>` | API base URL for this invocation. |
| `-o, --output table\|json` | Output format. Defaults to `table` on a terminal and `json` when piped. |
| `--debug` | Log HTTP requests to stderr. |

## Commands

### Catalog

```sh
gpu gpu-types                      # GPU models the configured suppliers offer
gpu pricing                        # live offerings with price and availability
gpu pricing --gpu-type h100_sxm --region us-east --instant-boot
gpu environments                   # values accepted by --environment
```

`gpu pricing` filters: `--gpu-type`, `--region`, `--tier`, `--instant-boot`,
`--community`, `--certified`, `--type vm|container` and `--include-unavailable`.
Prices are per instance per hour and cover every GPU in the instance. They are
passed through from the supplier. The `BILLED` column (`billed` in JSON) says
`yes` for offerings whose launch rents real hardware and charges an account
connected to the server, such as GPU.ai. The mock supplier shows `-`.

### Instances

```sh
gpu instances create -t rtx_4090 --count 1 --ssh-key-id key_123
gpu instances list                 # non-terminated instances
gpu instances list --all           # include terminated ones
gpu instances get <id>
gpu instances update <id> --name trainer
gpu instances ssh <id>
gpu instances ssh <id> -- -L 8888:localhost:8888
gpu instances open <id>            # app URL, when the server runs the tunnel
gpu instances delete <id>          # alias: gpu instances terminate <id>
```

`create` submits the launch and polls the returned operation until it
succeeds or fails (five minutes by default, `--wait-timeout 0` to return the
operation id immediately). Useful flags:

| Flag | Meaning |
| --- | --- |
| `-t, --type` | GPU type id. Required. |
| `--count` | GPUs per instance (default 1). |
| `--region`, `--tier` | Placement filters. `--tier` defaults to `on_demand`. |
| `--ssh-key-id` | SSH key to install. Repeatable. |
| `--offering-id` | Pin the launch to one offering from `gpu pricing -o json`. |
| `--max-price` | Highest whole-instance $/hr to accept. Unpinned launches default to the cheapest matching listed price. `--max-price 0` launches uncapped. |
| `--viewed-price` | Fail instead of launching if the price moved more than a cent above this. |
| `--environment` | `certified`, `certified:<framework>[@<version>]`, `raw-vm[:<os>]` or `provider-template`. See `gpu environments`. |
| `--image` | Launch your own linux/amd64 container image. Combine with `--registry-credential` for a private image, and `--env`, `--entrypoint`, `--cmd`, `--port` and `--app-port` as needed. |
| `--disk` | Filesystem size in GB. |
| `--auto-terminate-hours` | Terminate after N hours of running time. Enforced by the server. |
| `-y, --yes` | Confirm a billed launch without the prompt. |

When a launch can land on a billed offering, `create` prints the hourly price
and asks before it creates anything. Without a terminal it refuses unless
`--yes` is given. Launches that can only land on free capacity, such as the
mock supplier, are not asked.

If the CLI cannot read prices from the server, it cannot tell whether a launch
is billed. It then treats the launch as billed: it asks on a terminal, and a
script must pass `--yes` to launch without seeing the price.

`delete` also polls its operation (60 seconds by default).

`ssh` waits for the instance to reach `running` (ten minutes by default), then
runs your local `ssh` with the host and port the server reports. `--print`
shows the command instead of running it.

The first connection to an instance records its SSH host key without a prompt,
in a file of its own: `~/.config/gpu/known_hosts/<instance-id>`. Later
connections must present the same key, and `ssh` refuses to connect if it
changed. That is expected only when the instance moved to a new machine or its
image was rebuilt. If you know that is why, run
`gpu instances ssh <id> --forget-host-key` to drop the stored key and record
the new one. The `ssh_command` the API returns does the same with your own
`~/.ssh/known_hosts`, filing the key under the instance id.

`open` prints the instance's app URL (or with `--terminal`, its browser
console) and the basic-auth login, then opens a browser. Both URLs come from
the server's optional tunnel. On a server without it, use `gpu instances ssh`.

### SSH keys

```sh
gpu keys create --name laptop --public-key-file ~/.ssh/id_ed25519.pub
gpu keys list
gpu keys get <key-id>
gpu keys delete <key-id>
```

### Starring the repository

```sh
gpu star            # star this repository with your gh login, or open its page
gpu star --browser  # skip gh and open the page
gpu star --print    # only print the URL
```

`gpu star` needs no API key. If the GitHub CLI (`gh`) is installed and signed
in, it runs `gh api -X PUT /user/starred/gpuai-dev/gpuai-oss`, which stars the
repository with your own `gh` login. The CLI never sees your GitHub token. If
`gh` is missing, not signed in, or the call fails, the command opens the
repository page in your browser, says why on stderr, and exits 0. Starring
only happens when you run this command.

After the first launch that succeeds in an interactive terminal, `create`
prints one line on stderr that mentions `gpu star`. It prints it once more on
the tenth, and never again after that or after you run `gpu star`. Scripts,
`-o json`, a piped stderr and CI never see it. Set `GPUAI_NO_STAR_PROMPT=1` to
turn it off. The count is kept in `~/.config/gpu/star_prompt.json`.

### Registry credentials

Stored logins for pulling private images. The password is read from the
`GPUAI_REGISTRY_PASSWORD` environment variable and is never accepted as a flag.

```sh
GPUAI_REGISTRY_PASSWORD=<token> gpu registry-credentials add \
  --name ghcr-acme --registry ghcr.io --username acme-bot
gpu registry-credentials list
gpu registry-credentials remove <id>
gpu instances create -t rtx_4090 --image ghcr.io/acme/trainer:v1 --registry-credential <id>
```

### Operations

Instance create and terminate are asynchronous and return an operation id.

```sh
gpu operations get <operation-id>                     # current state, exits 0
gpu operations get <operation-id> --wait-timeout 10m  # wait; non-zero exit on failure
```

## Endpoints used

| Command | Request |
| --- | --- |
| `gpu-types` | `GET /v1/gpu-types` |
| `pricing` | `GET /v1/pricing` (`gpu_type`, `region`, `tier`, `include_unavailable`, `certified_image`, `deployment_type`, `limit`, `cursor`) |
| `environments` | `GET /v1/environments` |
| `instances list` | `GET /v1/instances` |
| `instances get`, `ssh`, `open` | `GET /v1/instances/{id}` (`get` and `open` add `include=credentials`) |
| `instances create` | `GET /v1/pricing` for the billed check and the default price cap, `POST /v1/instances`, then `GET /v1/operations/{id}` and `GET /v1/instances/{id}` |
| `instances update` | `PATCH /v1/instances/{id}` |
| `instances delete` | `DELETE /v1/instances/{id}`, then `GET /v1/operations/{id}` |
| `keys` | `GET\|POST /v1/ssh-keys`, `GET\|DELETE /v1/ssh-keys/{id}` |
| `registry-credentials` | `GET\|POST /v1/registry-credentials`, `DELETE /v1/registry-credentials/{id}` |
| `operations get` | `GET /v1/operations/{id}` |

## Errors

| Response | What the CLI prints |
| --- | --- |
| 401 | Not authenticated: run `gpu login` or set `GPUAI_API_KEY`. |
| 404 with an empty body | The server does not have that endpoint (a disabled feature, or a CLI newer than the server). |
| Connection failure | Could not reach the API server: check that gpuctl is running, or set `--api-base` / `GPUAI_API_BASE`. |

## Tests

```sh
go test ./cmd/gpu/... ./internal/apiclient/... ./internal/cliauth/... ./internal/cliprint/...
```

The tests run the CLI in-process against `httptest` servers. They refuse to run
when `GPUAI_API_BASE` points at a non-loopback host, and they ignore any stored
credentials. Set `GPUAI_ALLOW_LIVE_API_IN_TESTS=1` to lift both protections for
a deliberate run against a live server.
