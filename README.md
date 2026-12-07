# Gemcp

[English](README.md) · [中文](README.zh.md)

A coding agent can write a good experiment. It can also burn your budget and your GPU quota while you sleep.

**Gemcp is the gate in front of that spend.** An agent may only *prepare* a run. You confirm one exact digest — repository, full commit, argv, backend, worst-case CNY — and only then is budget reserved. Gemcp schedules the work and writes the result back onto a research Graph as evidence.

> **Work in progress (WIP).** Gemcp is an early alpha. APIs, the UI, and the docs may change.

> **This README is for people.**
> Coding agents working in this repository: [AGENTS.md](AGENTS.md).
> Agents connected to a running Gemcp over MCP: [guides/agent-mcp.md](guides/agent-mcp.md) (or call `get_usage_guide`).

Current release: **v0.20.0** ([`VERSION`](VERSION), [notes](docs/releases.md)). Use `main`.

```text
You record a hypothesis on the Graph
        │
Agent prepares a zero-cost proposal  (prepare_experiment)
        │
You confirm the exact digest
        │
Agent submits once                   (submit_prepared_experiment)
        │
Gemcp writes the run, then the result (close_run)
```

Recording a Graph node never starts a machine. A `submit` scope is technical capability, not a blank check.

<p align="center">
  <img src="docs/images/readme-graph.png" alt="Research Graph: question, hypothesis, plan, run result, and observations on a time axis" width="960" />
</p>
<p align="center"><em>The Graph is a scientific lineage, not a git commit graph. A paid run starts from a connected hypothesis.</em></p>

Provider tokens, node credentials, and audit stay in a separate **Lab** layer. Agents never receive those secrets.

## What you get

- **Owner-first console** — start from the research question, not from GPU inventory.
- **Human-confirmed spend** — an agent can only *prepare* a run. You approve the exact digest before budget is reserved.
- **MCP in the research repo** — Cursor, Claude Code, Codex, OpenCode, Grok, and Pi. Enable Gemcp in that directory, not as a global server.
- **Four compute backends** — local CPU (no NVIDIA), Cloud SSH, Self-hosted Docker GPUs, or AutoDL. They do not silently fall back to one another.
- **One vocabulary** — Study, hypothesis, run, result. The same words appear in the console, MCP, and [Graph contract](docs/graph-contract.md).

<p align="center">
  <img src="docs/images/readme-research.png" alt="Gemcp Research console: Study, next action, and Graph" width="960" />
</p>
<p align="center"><em>Research is the home view. Lab (budget, Provider, nodes, alerts) stays one click away.</em></p>

## Quick start (laptop, no GPU)

You need a Go 1.21+ command (the `go.mod` pin is 1.26.11 and will download that toolchain), Node.js 22+, PostgreSQL 16+ on `127.0.0.1:5432`, GNU `make`, and Python 3. Debian/Ubuntu apt Go and PostgreSQL are enough to bootstrap.

```bash
./scripts/bootstrap-local.sh
./scripts/dev-serve.sh
```

Open [http://127.0.0.1:8080](http://127.0.0.1:8080). The first visit is setup (Owner → Compute → Project). Skip AutoDL. Copy the Agent Token once — Gemcp will not show it again. Owner email/password come from `.env` (`GEMCP_DEV_OWNER_*`).

That script writes repo-root `.env` from `deploy/env.local.example`, generates `GEMCP_MASTER_KEY` and `GEMCP_BOOTSTRAP_TOKEN`, creates the `gemcp` role/database, and builds `./bin/gemcp`. Do **not** copy `.env.example` for this path (that file is the production Compose template). For a second instance on the same machine, run `GEMCP_LOCAL_PORT=8090 ./scripts/bootstrap-local.sh` in another checkout ([details](docs/tester-brief.md#a-second-instance-on-the-same-machine)).

In a second terminal, optional checks:

```bash
./scripts/local-http-smoke.sh   # health, setup, MCP initialize
./scripts/local-cpu-loop.sh     # five-step CPU experiment, no NVIDIA
```

The console language toggle is on the top bar (Chinese / English).

## Roadmap

The index of shipped and planned work is [docs/roadmap.md](docs/roadmap.md). Notes for each release are in [docs/releases.md](docs/releases.md).

**Released:** register a GitHub repository over HTTPS or SSH. Public repositories activate with anonymous HTTPS; private repositories keep the read-only Deploy Key, or a write-only HTTPS token when Deploy Keys are disabled. From Evidence, an Owner can prepare a proposal without an Agent Token: a reviewed `gemcp.yaml` workload, or a named Project workload saved from a succeeded one-shot.

**Later:** standing approvals, dataset snapshots, and build sessions. Checks that still need a target machine or newly authorized paid resources are under [Further validation](docs/roadmap.md#further-validation).

## Connect an agent

1. Sign in and open **Lab → Agent**.
2. Create a short-lived **MCP setup link** (Handshake prompt if you also want Cloud SSH). Send it only to the intended agent, in the research repository directory.
3. Let the agent enroll itself. Do not paste a long-lived Token into chat.
4. Before any paid run, the agent must show you the proposal (repo, commit, command, resource, worst-case CNY, confirmation digest). Approve that exact digest — in Evidence, or by telling the agent to submit it.

Cursor project config (`.cursor/mcp.json`), after you have a Token in the environment:

```json
{
  "mcpServers": {
    "gemcp-project": {
      "type": "http",
      "url": "http://127.0.0.1:8080/mcp",
      "headers": {
        "Authorization": "Bearer ${env:GEMCP_AGENT_TOKEN}"
      }
    }
  }
}
```

Production uses `https://<gemcp-host>/mcp`. Client-by-client snippets: [Owner MCP guide](guides/owner-mcp.md). Full tool list: [MCP clients](docs/mcp.md).

A `submit` scope is technical capability, not a blank check. Every prepared proposal still needs your confirmation of that digest.

## How a paid run starts

The flow at the top of this page is enforced on the server, not in a prompt. `submit_experiment` is an Advanced compatibility path and is rejected while a Study is active. Spend rules, legal edges, and what `close_run` may write: [Graph contract](docs/graph-contract.md).

## Where work runs

| Backend | Typical use | GPU |
| --- | --- | --- |
| Local process | Laptop smoke / CPU fixture | No |
| Cloud SSH (experimental) | argv as a host process on a registered Linux box | Optional |
| Self-hosted node | `gemcp-node` + Docker on a machine you own | NVIDIA |
| AutoDL Private Cloud / Public Elastic | Official Job APIs | Yes |

Paid AutoDL needs a reachable HTTPS `GEMCP_PUBLIC_URL` and the scheduler on. Cloud SSH stays off until `GEMCP_SSH_CLOUD_ENABLED=true`. Details: [Self-hosted](docs/self-hosted-nodes.md), [Cloud SSH](docs/ssh-cloud-nodes.md), [Provider](docs/provider-operations.md).

## AutoDL training edition

`GEMCP_EDITION=autodl-train` keeps this binary and shelves the research Graph plus local CPU, Cloud SSH, and self-hosted nodes. What remains is AutoDL Private Cloud / Public Elastic: prepare, confirm the exact digest, submit, status, logs, artifacts, and stop. `GEMCP_AUTODL_FLEX=true` on that edition lets an Agent Token submit from a GitHub URL, argv, image, and GPU profile; runs inside an Owner lease on that token are auto-confirmed, and the Project budget cap still applies. Unset or `full` is the control plane described above. See [AutoDL training edition](docs/autodl-train.md).

```text
You  --HTTPS Web-->  Gemcp  --MCP-->  coding agent
                       |
                       +--> PostgreSQL
                       +--> local CPU / SSH host / gemcp-node / AutoDL
```

The Vue console is embedded in the Go binary. Redis, Kubernetes, and a separate frontend runtime are not required.

## What this is not

- **Not an experiment tracker** (MLflow, Weights & Biases) — a tracker records runs you already started; Gemcp decides whether one may start.
- **Not an agent framework, job queue, or cluster scheduler** (LangGraph, Slurm, Ray, ClearML) — harnesses stay outside, MCP is the only door, and the backends never silently fall back to one another.
- Five categories, each with the in-repo evidence behind it: **[NON-GOALS.md](NON-GOALS.md)**.

## Documentation

| If you want to… | Read |
| --- | --- |
| Use the product (this page) | [README.md](README.md) · [README.zh.md](README.zh.md) |
| Know what Gemcp deliberately does not do | [NON-GOALS.md](NON-GOALS.md) |
| Connect Cursor / Claude / Codex / … | [guides/owner-mcp.md](guides/owner-mcp.md) |
| Operate Gemcp *as* an MCP agent | [guides/agent-mcp.md](guides/agent-mcp.md) |
| Work on this repository | [AGENTS.md](AGENTS.md) |
| Understand Study / hypothesis / run / result | [docs/graph-contract.md](docs/graph-contract.md) |
| See how the control plane is put together | [docs/architecture.md](docs/architecture.md) · [docs/framework-map.md](docs/framework-map.md) |
| Walk through the console | [docs/web-console.md](docs/web-console.md) · [docs/research-workbench.md](docs/research-workbench.md) |
| Test a checkout | [docs/tester-brief.md](docs/tester-brief.md) |
| Measure how well an Agent researches through Gemcp | [docs/research-bench.md](docs/research-bench.md) |
| Run only AutoDL training jobs | [docs/autodl-train.md](docs/autodl-train.md) |
| Deploy with Compose | [deploy/README.md](deploy/README.md) |
| See what shipped | [docs/releases.md](docs/releases.md) · [docs/roadmap.md](docs/roadmap.md) |
| Offer an idea or a pull request | [Contributing](#contributing) · [Issues](https://github.com/XR-Lee/Gemcp/issues) |

Hosted copies of the Owner and Agent guides are `/docs/owner-mcp.md` and `/docs/agent-mcp.md` on a running control plane. Deeper topics: [setup API](docs/setup-api.md), [Agent Tokens](docs/agent-tokens.md), [architecture](docs/architecture.md), [framework map](docs/framework-map.md), [execution](docs/execution.md), [finance](docs/finance.md), [diagnostics](docs/diagnostics.md), [notifications](docs/notifications.md).

## Production deploy

```bash
./bin/gemcp keygen
./bin/gemcp bootstrap-token
cp .env.example deploy/.env
# write the generated credentials, keep GEMCP_ENV=production
cd deploy
docker compose up -d --build
```

Bind the origin to localhost and publish it through the configured Cloudflare Tunnel. Do not expose port 8080 to the public Internet. Existing Compose deployments must follow the [PostgreSQL 18 volume upgrade](deploy/README.md#postgresql-18-volume-upgrade) before recreating the database container.

Full checklist: [deploy/README.md](deploy/README.md).

## Develop

```bash
npm --prefix frontend install
make test
make frontend-test
make build
```

Browser tests, once per machine:

```bash
npx --prefix frontend playwright install chromium
make frontend-e2e
```

## Security

No real AutoDL, SMTP, Git, Runner, Agent setup, Node setup, or experiment secret belongs in this repository. Provider, SMTP, and Git private credentials are encrypted at rest. Agent and Node setup codes and their long-lived Tokens are stored only as HMAC digests. AutoDL Runner Tokens are Attempt-scoped and never passed to the user command environment. Self-hosted workload containers receive no Gemcp credential.

## Non-goals

- Recording a Graph node never starts a machine. A paid run still needs the confirmed digest in [How a paid run starts](#how-a-paid-run-starts).
- Provider tokens, node credentials, and SSH material stay in Lab. Agents do not receive them.
- AutoDL, Self-hosted, and Cloud SSH do not silently fall back to one another.
- Redis and Kubernetes are not required. The Vue console is embedded in the Go binary.

## Contributing

Ideas, feedback, issues, and pull requests are very welcome.

**Propose an idea.** Open an [issue](https://github.com/XR-Lee/Gemcp/issues). Use it for a bug, a question, or a suggestion: say what you want and why. This repository has no Discussions board, so Issues is the place.

**Send a pull request.** Branch from `main` and open a pull request against `main`. Keep the change focused. Note what you changed and how you checked it. Usual commands are in [Develop](#develop). Coding agents working in this tree should read [AGENTS.md](AGENTS.md) first.

Leave real credentials out of the issue and the diff. See [Security](#security). Submitted contributions are licensed under the [MIT License](LICENSE).

## License

[MIT](LICENSE). Copyright (c) 2026 Xinrun Li.
