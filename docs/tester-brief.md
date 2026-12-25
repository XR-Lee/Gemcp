# Tester brief (Jiyao)

[English](tester-brief.md) · [中文](tester-brief.zh.md)

Linear [XIN-28](https://linear.app/xinrunli/issue/XIN-28/gemcp-development) asked Jiyao Pu to test Gemcp. This is the checklist. It is not a product spec. Humans who want the product overview should start at [README.md](../README.md) / [README.zh.md](../README.zh.md).

Quick start: test `main` (current `VERSION` is `0.20.0`). Do not use the branch named `Jiyao`. From the repository root run `./scripts/bootstrap-local.sh`, then `./scripts/dev-serve.sh`. In a second terminal run `./scripts/local-http-smoke.sh` and `./scripts/local-cpu-loop.sh` (five CPU flows; no NVIDIA). Do not hand-copy `.env.example` (that file is the production Compose template), and do not treat the Debian/Ubuntu apt Go package as the required compiler version. The sections below are the full checklist.

## Which tree

| Use | Do not use |
| --- | --- |
| `main` (current `VERSION` is `0.20.0`) | Branch `Jiyao` (frozen at v0.15.1; no Research / Graph / Lab split) |
| This repo: `git@github.com:XR-Lee/Gemcp.git` (private; you need GitHub access) | The public Ruby gem `baweaver/gemcp` |
| `./scripts/bootstrap-local.sh` then `./scripts/dev-serve.sh` | Copying `.env.example` and running `./bin/gemcp serve` with only `GEMCP_DATABASE_URL` on the command line |

Confirm after checkout:

```bash
git fetch --tags origin
git checkout main
git pull origin main
git rev-parse HEAD
cat VERSION
```

`VERSION` should match the current release file (`0.20.0` on this tree). The running binary reports that version plus the commit you built. `alpha-0.19` is an older published tag, not the local-HTTP path.

## Local start (HTTP)

Prerequisites the bootstrap script will check or install:

- A Go 1.21+ command so the `go.mod` pin (`1.26.11`) can download the official toolchain. Debian 13 / Ubuntu apt Go is enough as a bootstrap compiler; it is not the required compile version.
- Node.js 22+
- PostgreSQL 16+ on `127.0.0.1:5432` (Debian 13 apt 17 and Ubuntu 24.04 apt 16 both work). Production Compose still uses PostgreSQL 18. No GPU and no NVIDIA Container Toolkit. Without systemd (containers, some VMs) the script starts the cluster with `pg_ctlcluster`, or with `pg_ctl` when `PGDATA` is set.
- GNU `make` and Python 3. The script checks both before anything slow.

```bash
./scripts/bootstrap-local.sh
./scripts/dev-serve.sh
```

`bootstrap-local.sh` writes repo-root `.env` from `deploy/env.local.example`, generates `GEMCP_MASTER_KEY` and `GEMCP_BOOTSTRAP_TOKEN`, creates the `gemcp` role/database, and builds `./bin/gemcp`. `gemcp serve` reads that `.env` (process environment still wins). `GEMCP_AUTO_MIGRATE` is true for development so `/api/v1/setup/status` does not 500 while `/healthz` and `/readyz` return 200. The local template now also turns on `GEMCP_SCHEDULER_ENABLED`, `GEMCP_SSH_CLOUD_ENABLED`, and `GEMCP_LOCAL_PROCESS_ENABLED` so the CPU loop can dispatch a host process on `127.0.0.1` without NVIDIA. Development serve defaults those three on when they are omitted from the environment. If you already have a `.env` that copied the production example (`=false`), re-run bootstrap — it rewrites the three flags to true — and restart serve.

Local HTTP listens on `127.0.0.1` only (`GEMCP_ADDRESS=127.0.0.1:8080`, also the default when it is unset). On any other address (`:8080`, `0.0.0.0:8080`, a LAN IP), `gemcp serve` and `gemcp watchdog` refuse to start while passwordless login (`GEMCP_DEV_SKIP_PASSWORD`) or local execution (`GEMCP_LOCAL_PROCESS_ENABLED`) is on, and development turns both on by default. A `.env` from an earlier checkout still says `GEMCP_ADDRESS=:8080`; re-run bootstrap to move it to loopback. To use the console of a tester VM from your laptop, run `ssh -L 8080:127.0.0.1:8080 <vm>` on the laptop and open `http://127.0.0.1:8080` there.

Do **not** copy `.env.example` for this path. That file is the production Compose template (`GEMCP_ENV=production`, `GEMCP_SECURE_COOKIES=true`, Compose-only `GEMCP_DATABASE_URL`). The old documented command that only exported `GEMCP_DATABASE_URL` never loaded `.env`, so serve died on the master-key placeholder or came up without migrations.

In a second terminal:

```bash
./scripts/local-http-smoke.sh
./scripts/local-cpu-loop.sh
```

`local-http-smoke.sh` checks `/healthz`, `/readyz`, `/api/v1/version`, `/api/v1/setup/status`, runs first-run setup with `skip_provider` when needed, and `POST /mcp` initialize. `local-cpu-loop.sh` then hits the five no-NVIDIA flows: register compute / environment / dataset (Cloud SSH loopback + `modelnet40-mini`), schedule through Gemcp, record the assumption vs sub-assumption graph, wait until `get_experiment` shows a scraped heartbeat, and pull the result back onto the graph with a `CLI_DECISION`. FLOW5 `close_run` must succeed without inventing a Git SHA. Open `http://127.0.0.1:8080` and use the Owner email/password from `.env` (`GEMCP_DEV_OWNER_*`).

Compose (`deploy/`) is for a tunneled HTTPS host. Do not expose port 8080 to the public Internet. Do not require a GPU to finish this HTTP + MCP check.

### A second instance on the same machine

Each instance needs its own checkout, port, and database. In the second checkout, before its first bootstrap:

```bash
GEMCP_LOCAL_PORT=8090 ./scripts/bootstrap-local.sh
```

That writes `.env` with `GEMCP_ADDRESS=127.0.0.1:8090`, `GEMCP_PUBLIC_URL=http://127.0.0.1:8090`, and the database `gemcp_8090` in `POSTGRES_DB` and `GEMCP_DATABASE_URL`. The smoke and CPU-loop scripts follow `GEMCP_PUBLIC_URL`. With an existing `.env`, edit those keys yourself. The instances share the `gemcp` role. Bootstrap does not reset that role's password while it owns another instance's database; if the passwords differ, it stops and asks you to match `POSTGRES_PASSWORD` or to give the instance its own `POSTGRES_USER`. Browsers share cookies between ports on one host, so sign in to the second console from another browser profile.

## First-run and console

The first visit is setup (Owner → Compute → Project), not login. `./scripts/local-http-smoke.sh` can do the same `skip_provider` POST if you have not opened the browser yet.

- Paste the bootstrap token from `.env` (`GEMCP_BOOTSTRAP_TOKEN`).
- In Compute, explicitly skip AutoDL. No GPU or Provider token is required for this path. Add AutoDL later in Lab → Provider when it is needed.
- Copy the one-time Agent Token shown at the end. Gemcp will not show it again. The smoke script stores it in `.gemcp-local-agent-token` (gitignored).

After setup, the home view is **Research** (Study, plan, Graph). **Evidence** lists Experiments. **Lab** is Diagnostics, Finance, Project, Agents, Provider, Alerts. **Nodes** appears when Self-hosted or Cloud SSH is enabled.

Language toggle is on the top bar (Chinese / English).

## What to try first (no GPU required)

These should work on a fresh local control plane:

1. Create a Study from Research. Recording a Graph node must **not** start a workload.
2. Open Evidence. Experiments that never entered the Graph are marked orphaned. That badge is intended.
3. Open Lab → Project, Agents, Finance, Alerts, Provider, Images. If AutoDL was skipped, Provider should show that it is not configured; saving a real token later enables the live views. Images is the Lab bake workspace: a `configure` Agent can request a bake, but Owner digest confirmation is the only start of AutoDL Pro. This tree's control plane is fail-closed for live Pro create, so Confirm records Lab `failed` and invents no `image_uuid`. That is not a Graph or Experiment regression.
4. From Agents, download the non-secret Owner / Agent guides. The live copies are also `/docs/owner-mcp.md` and `/docs/agent-mcp.md`.
5. Connect an MCP client to `http://127.0.0.1:8080/mcp` (loopback HTTP is supported; production remains HTTPS). The server currently registers **35** tools. Call `get_usage_guide`, `get_research_workspace`, `get_experiment_catalog`, `get_next_actions`, and `export_research_plan_sync` (dry-run). For the local CPU path, a token with only `read,submit,cancel` can register the loopback compute stub, host Environment, and catalog `modelnet40-mini`. `./scripts/local-cpu-loop.sh` does that, prepares argv against `examples/local-cpu/train.py`, and has the Owner confirm the digest. Do **not** call `submit_prepared_experiment` yourself unless you have that same Owner-confirmed digest. `configure` can `request_image_bake`; that write is zero-cost and does not start AutoDL Pro.

Grok: `grok mcp list` and `grok mcp doctor gemcp-project`. If doctor says the folder is untrusted, grant trust with top-level `grok --trust` in this directory, then run doctor again. There is no `grok mcp doctor --trust` flag.

Unit / UI checks without a running server:

```bash
make test
make frontend-test
```

## Flags that turn on scheduling and nodes

All three stay off after upgrade on purpose.

| Flag | Effect | Extra requirement |
| --- | --- | --- |
| `GEMCP_SCHEDULER_ENABLED=true` | FIFO dispatch of new Experiments on enabled backends | `GEMCP_PUBLIC_URL` may be credential-free HTTPS or loopback HTTP; AutoDL Runner callbacks still require HTTPS, and paid AutoDL requires a healthy Watchdog |
| `GEMCP_SELF_HOSTED_ENABLED=true` | Node enrollment, Nodes console, `gemcp-node` | A remote node needs a reachable HTTPS `GEMCP_PUBLIC_URL`; Linux x86_64 NVIDIA host; Node Setup clones the **exact commit**, not `v0.19.0` |
| `GEMCP_SSH_CLOUD_ENABLED=true` | Experimental outbound-SSH host process backend | Loopback HTTP is sufficient because the control plane opens SSH and polls the process; no inbound Runner callback is used |
| `GEMCP_LOCAL_PROCESS_ENABLED=true` | Same Cloud SSH observer, but `127.0.0.1` / `localhost` run as a local `sh -c` process | Requires Cloud SSH + scheduler and a loopback `GEMCP_ADDRESS`; dummy password `local-process`; no NVIDIA |

A local loopback HTTP process can enable the scheduler and Cloud SSH. `config.Load` also accepts loopback HTTP with Self-hosted enabled, but a remote `gemcp-node` cannot reach the control plane through that loopback address. AutoDL create remains blocked until `GEMCP_PUBLIC_URL` is HTTPS.

Self-hosted Node Setup: hosted page `/node/setup`. Build `make build-node` on the GPU host from the rendered commit. After claim, the Enrollment row is `claimed` while the Node desired state is `pending_verification`; the Owner approves the claimed Enrollment. Trusted workspace is Owner-only (one host directory). Paid AutoDL diagnostics need an explicit confirmation digest.

## Do not file these as regressions

Known unfinished or out of scope for this test:

- **No tracing / OpenTelemetry.** Not implemented.
- **Node protocol is still `v1`.** There is no protocol v2 in this repo.
- **Public-repository URL onboarding is on this tree.** Paste `https://github.com/owner/repository` or the SSH form. Public repositories activate without a Deploy Key. Private repositories use a read-only Deploy Key + verify, or a write-only GitHub HTTPS token (`access=https_token`) when Deploy Keys are disabled. After that, Research empty state and the repository dialog show a readiness report (access, default branch, `gemcp.yaml` names or none, missing Environment / Resource Profile / Dataset Binding). The primary GitHub Deploy Key link is `/{owner}/{repo}/settings/keys`. The token field is write-only.
- **Graph node-detail shows Branch only for a requested ref.** Double-click a node that is not an Evidence link: the sidebar lists Branch when the record has `requested_ref`, then Commit. A commit-only record still shows Commit. A live experiment that never recorded a requested ref must **not** show the repository default `main`. Do not refile an empty Branch as a missing-branch regression.
- **Study route + plan sync.** Import or update a Study with protocol branch `research-plan` and code ref family `autoresearch/*`. Prepare on an `autoresearch/…` ref; omitting `ref` or passing `main` must fail. After a decision or result, Research → Export plan sync (or MCP `export_research_plan_sync`) returns a dry-run markdown amendment. It is not a training run and does not push git.
- **pending_key honesty.** If verify fails because Deploy Keys are disabled, the dialog shows that GitHub error and still says Graph/catalog observation writes remain possible. Do not refile catalog or Graph observation writes on `pending_key` as a regression.
- **`gemcp.yaml` named workloads are on this tree.** `prepare_experiment` accepts `workload` plus typed `parameters` from a version-1 manifest at the verified commit root. If that file is missing or has no matching name, a Project workload saved from a succeeded one-shot is used. Owners can prepare from Evidence without an Agent Token and can `Save as workload` from a succeeded argv experiment without writing git. Dataset snapshots, build sessions, and cross-node asset placement are still later.
- **Scheduler disabled:** accepted prepared and Advanced submissions stay `queued` and create no compute resource. The current local `.env` template turns the scheduler and Cloud SSH on so `local-cpu-loop.sh` can finish. **Nodes hidden:** expected only while both Self-hosted and Cloud SSH flags are false.
- **Provider / Diagnostics / paid AutoDL / Images live Pro create / two physical GPUs / Watchdog-while-down / SMTP / `/root/autodl-fs` persistence** still need authorized live resources. Failures there without those resources are not product regressions. Live Pro create stays fail-closed on this tree: Confirm must not invent an image UUID.

## What to report

A useful report is: tree (`git rev-parse HEAD` + `./bin/gemcp version`), how you started (local HTTP vs Compose), which flags were on, what you clicked or which MCP tool you called, expected vs actual, and a screenshot or response body. File surprises against that tree, not against branch `Jiyao`. Local HTTP footguns from [issue #6](https://github.com/XR-Lee/Gemcp/issues/6) (`.env` not loaded, apt Go/Postgres vs documented versions, MCP HTTPS/26-tools/`--trust`) should be gone if you followed this brief. Public URL onboarding and Graph node-detail Branch from [issue #13](https://github.com/XR-Lee/Gemcp/issues/13) and [issue #14](https://github.com/XR-Lee/Gemcp/issues/14) are on this tree.
