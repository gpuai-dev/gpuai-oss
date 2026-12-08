# Mock supplier

A reference implementation of the Generic Supplier API described in
[docs/suppliers.md](../../docs/suppliers.md). It advertises a few fake GPU
offerings and runs each "instance" as a small sshd container on the local
Docker daemon, so the whole flow of provision, SSH and terminate can be tried
on a laptop. There are no GPUs behind it.

It is a test tool. Do not run it on a machine you care about with its port
open to a network.

## Security

The mock needs the Docker socket to start instance containers. Anyone who can
call its API can therefore start and remove containers on that machine. Two
rules keep that from being exposed by accident:

- **Without `MOCK_API_KEY` it only listens on a loopback address.** With no
  key and no `MOCK_LISTEN`, it listens on `127.0.0.1:8080`. With no key and a
  `MOCK_LISTEN` that is not a loopback address, it refuses to start.
- **With `MOCK_API_KEY` set, every route except `GET /healthz` needs
  `Authorization: Bearer <MOCK_API_KEY>`**, including the debug listing at
  `GET /mock/instances`.

The compose profile `mock` sets a fixed development key and publishes the
mock on `127.0.0.1` only. That key is in this repository, so it protects
nothing: keep the port on loopback, or set your own key if you publish it
anywhere else.

Instance containers are given the SSH keys from the launch request and
publish port 22 on `MOCK_PUBLISH_IP` (`127.0.0.1` by default).

## Run it

```sh
# On its own, from the repository root. Listens on 127.0.0.1:8080.
go run ./examples/mock-supplier

# With gpuctl, Postgres and Redis.
docker compose -f deploy/docker-compose.yml --profile mock up -d --build
```

Without Docker, set `MOCK_RUNTIME=simulated`: instances move through the same
states but nothing listens for SSH.

## Configuration

The environment variables are listed in
[docs/configuration.md](../../docs/configuration.md#mock-supplier).
