# Contributing

Thanks for helping with GPU.ai Open Source. This file covers how
contributions are accepted, and how to build, test and send changes.

## How contributions are accepted

This repository is published from an internal source. The `main` branch here
is updated by GPU.ai, and pull requests are not merged on GitHub. In practice:

1. You open an issue or a pull request here, and it is reviewed here.
2. When a pull request is accepted, the maintainers port the change to the
   internal source.
3. The change appears on `main` in the next published update, with you
   credited through a `Co-authored-by` line on the commit.
4. Your pull request may then be closed, not merged. A closed pull request
   that was accepted is not a rejection. We say so on the pull request and
   link the published commit.

"Accepted" means published on `main`. A change can be adjusted while it is
ported, for example to fit code that is not part of this repository. If the
adjustment is more than cosmetic we tell you on the pull request first.

Bug reports follow the same path: a fix for a confirmed report is published
in a later update and the issue is closed with a link to it.

## Before you start

Open an issue before a large change, such as a new adapter or a new API
field, so the approach can be agreed first. Small fixes can go straight to a
pull request.

The `/v1` API keeps the same paths and JSON shapes as GPU.ai's hosted API.
Changes to `openapi/v1.yaml` must stay compatible with existing clients:
add fields, do not rename or remove them.

Do not report a security problem in an issue or a pull request. See
[SECURITY.md](SECURITY.md).

## Setup

You need Go 1.26 or newer, Docker with Compose, Node 22, Python 3.10 or newer,
and (only to regenerate the SDKs) Java 11 or newer. The Go command downloads
the exact toolchain named in `go.mod` when yours is older.

```sh
make build    # bin/gpuctl, bin/gpu, bin/mock-supplier
make test     # Go, SDK and MCP tests
make lint     # gofmt, go vet, forbidden-strings check
make e2e      # quickstart end to end with docker compose
```

## Running the tests

`make test` runs everything. The parts can be run on their own:

```sh
make test-go    # go test ./...
make test-sdk   # Python and TypeScript SDK tests
make test-mcp   # MCP server tests, typecheck and build
```

The Go database and Redis tests skip unless you point them at disposable
instances. Migrate the database first:

```sh
docker run -d --name gpuai-test-pg -e POSTGRES_USER=gpuai -e POSTGRES_PASSWORD=test \
  -e POSTGRES_DB=gpuai_test -p 127.0.0.1:55432:5432 postgres:16-alpine
docker run -d --name gpuai-test-redis -p 127.0.0.1:56379:6379 redis:7-alpine

export DATABASE_TEST_URL='postgres://gpuai:test@127.0.0.1:55432/gpuai_test?sslmode=disable'
export REDIS_TEST_URL='redis://127.0.0.1:56379/0'
DATABASE_URL=$DATABASE_TEST_URL REDIS_URL=$REDIS_TEST_URL go run ./cmd/gpuctl migrate
go test -race ./...
```

Never point these variables at a database you care about. The tests write
to it.

`make e2e` (or `scripts/e2e.sh`) starts the docker compose stack with the mock
supplier and provisions, reaches and terminates an instance. It needs ports
8080, 8081 and 5432 free on localhost.

## The forbidden-strings check

```sh
scripts/check-forbidden.sh            # every tracked file
scripts/check-forbidden.sh FILE...    # only these files
```

The check fails if a tracked file contains something that must not ship
here: anything shaped like a live credential, internal hostnames and
identifiers, tracker and planning references, and certain restricted terms.
The restricted terms are matched by hash and are not listed anywhere in this
repository, on purpose. If the check reports `restricted term NN` on a line
you wrote, reword the line. If you think the hit is a mistake, say so in your
pull request and a maintainer will look at it.

CI runs this check and gitleaks on every push and pull request.

## Changing the API spec

`openapi/v1.yaml` is the single source. The server embeds it, and the SDKs
are generated from it. After editing it:

```sh
make sdk-generate   # regenerates sdk/python and sdk/typescript
make test
```

Commit the regenerated SDKs with the spec change.

## Writing an adapter

See [docs/suppliers.md](docs/suppliers.md#writing-a-new-adapter). Prefer
implementing the Generic Supplier API on the supplier side when you can, so
no Go code is needed.

## Rules for every change

- No secrets, credentials or real customer data, including in tests. Use
  fake values, `example.com` hosts and documentation IP ranges such as
  `203.0.113.0/24`.
- Supplier identity never reaches API responses or customer-facing error
  text. Log it for operators instead.
- `scripts/check-forbidden.sh` must pass.
- Run `gofmt`. Keep tests offline: anything that calls a real supplier API
  must be opt-in through an environment variable or build tag.
- Add or update tests for behaviour you change, and update the docs under
  `docs/` when configuration or behaviour changes.
- Do not add a dependency for something small. New dependencies are reviewed
  for licence and maintenance.

## Pull requests

- Keep each pull request to one change, with a description of what changed
  and how you tested it. The pull request template asks for both.
- CI (`.github/workflows/ci.yml`) must pass: Go build, vet and tests with
  Postgres and Redis, SDK tests, MCP tests and build, the secret scan and the
  end-to-end quickstart. CI runs on pull requests from forks with read-only
  permissions and no secrets. A maintainer may need to approve the first run
  for a new contributor.
- Use the name and email you want credit under on your commits. That is what
  goes on the `Co-authored-by` line.
- By contributing you agree that your contribution is licensed under the
  Apache License 2.0, the license of this repository.

## Bounties

GPU.ai may, at its sole discretion, award up to $100 in GPU.ai credits for a
contribution it judges to be a significant improvement to the project.
Examples of what may be considered:

- a pull request we accept and publish,
- a bug report we can reproduce and confirm, or
- a benchmark contribution we accept.

How it works:

- This is a discretionary thank you. It is not a contest, an offer, or a
  contract, and nobody is entitled to an award for any contribution.
- Whether to make an award, and for how much, is decided solely by GPU.ai.
  That decision is final.
- Awards are GPU.ai credits only, added to a GPU.ai account. Credits have no
  cash value and can't be exchanged for cash, refunded, or transferred.
- Small changes such as typo fixes and formatting, and automated or AI
  generated reports, generally will not be considered.
- We can't make awards where sanctions or other laws prohibit it.
- We can change or end this at any time without notice.

Send pull requests, bug reports, and benchmarks through this repo as usual.
To report a security issue, use "Report a vulnerability" on this repo or
email support@gpu.ai. Please do not open a public issue for it.

## Conduct

This project follows the [Code of Conduct](CODE_OF_CONDUCT.md).
