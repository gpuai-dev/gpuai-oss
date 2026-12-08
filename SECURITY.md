# Security policy

## Reporting a vulnerability

Report security problems privately. Do not open a public issue, discussion or
pull request for one.

- Use **Report a vulnerability** on the
  [Security tab](https://github.com/gpuai-dev/gpuai-oss/security/advisories/new)
  of this repository. This is the preferred route.
- Or email **support@gpu.ai**.

Include a description of the problem, the affected commit or version, and
steps to reproduce it. A small proof of concept against a local deployment
helps. Test only against deployments you run yourself.

## What to expect

- We aim to acknowledge a report within 3 business days and to give a first
  assessment within 10 business days. These are targets, not guarantees.
- We keep you informed while we investigate, and tell you when a fix is
  published.
- We credit you in the fix unless you ask us not to.
- Please give us reasonable time to publish a fix before you disclose the
  problem.

Fixes are published to the `main` branch. This repository is published from
an internal source, so a fix arrives as a regular update to `main`.

## Scope

In scope:

- `gpuctl` and its `/v1` API, including authentication, scopes and the
  handling of API keys, SSH keys and registry credentials.
- The provisioning engine, the bootstrap script it renders, the optional
  tunnel and the supplier adapters in this repository.
- The `gpu` CLI built from this repository, the SDKs and the MCP server.
- The deployment files under `deploy/` and the CI configuration.

Out of scope:

- GPU.ai's hosted platform, website and prebuilt CLI. They are not built from
  this repository alone. Report problems with them to support@gpu.ai and say
  that the report concerns the hosted service.
- `examples/mock-supplier`. It is a test tool for local development: it
  controls the Docker daemon of the machine it runs on and is not meant to be
  reachable from a network. A problem that needs the mock supplier exposed is
  not a vulnerability in this project. A problem that affects a correctly
  isolated quickstart is in scope.
- Problems in a supplier's own API or infrastructure. Report those to the
  supplier.
- Deployments that ignore [docs/self-hosting.md](docs/self-hosting.md), for
  example gpuctl exposed without TLS or with the development passwords.
- Findings that need a stolen full-access API key, or administrator access to
  the gpuctl host, its database or its Redis.
- Vulnerabilities in dependencies with no demonstrated effect on this
  project, missing hardening headers on the JSON API, denial of service by
  sheer request volume, and reports produced by automated tools without a
  working reproduction.

## Supported versions

Security fixes are made on the `main` branch only. There are no maintained
release branches.
