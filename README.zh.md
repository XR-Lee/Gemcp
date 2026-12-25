# Gemcp

[English](README.md) · [中文](README.zh.md)

编码 Agent 能写出一个像样的实验，也能在你睡觉的时候烧掉你的预算和 GPU 配额。

**Gemcp 就是这笔钱前面的那道闸。** Agent 可以*准备*一次付费运行，但不能自己启动它。你要在控制台里批准一条精确 digest —— 仓库、完整 commit、argv、后端、最坏情况人民币。在你批准之前，服务端会拒绝 Agent 的提交，也不会预留预算。批准之后，Gemcp 负责调度，并把结果写回研究 Graph 作为证据。

> **这份 README 给人读。**
> 在本仓库里改代码的 Agent：看 [AGENTS.md](AGENTS.md)。
> 已经通过 MCP 连上运行中 Gemcp 的 Agent：看 [guides/agent-mcp.md](guides/agent-mcp.md)（或调用 `get_usage_guide`）。

当前版本：**v0.20.0**（[`VERSION`](VERSION)，[更新说明](docs/releases.md)）。请用 `main`。

```text
你在 Graph 上记下一条 hypothesis
        │
Agent 零成本准备提案          (prepare_experiment)
        │
你批准精确 digest             (控制台的 Evidence)
        │
Agent 提交一次                (submit_prepared_experiment)
        │
Gemcp 写入 run，再用 close_run 写回 result
```

在 Graph 上记一个节点 **不会** 启动机器。`submit` 权限只是技术能力，不是空白支票。服务端在各个后端上具体强制什么，见[一次付费运行怎么走](#一次付费运行怎么走)。

<p align="center">
  <img src="docs/images/readme-graph.png" alt="研究 Graph：问题、假设、计划、运行结果和观察，按证据时间排列" width="960" />
</p>
<p align="center"><em>Graph 是科学谱系，不是 git commit 图。付费运行必须从一条连得上的 hypothesis 出发。</em></p>

Provider Token、节点凭据和审计留在单独的 **Lab** 层。Agent 拿不到这些秘密。

## 你能用来做什么

- **先看科学问题** — 控制台从 Study 和 Graph 开始，而不是从 GPU 库存开始。
- **你批准后才花钱** — Agent 可以 *准备* 一次付费运行，但在你从控制台批准那条精确 digest 之前，服务端会拒绝提交，也不会预留预算。
- **在研究仓库里开 MCP** — 支持 Cursor、Claude Code、Codex、OpenCode、Grok、Pi。在那个目录启用 Gemcp，不要开成全局 MCP。
- **四条算力路径** — 本地 CPU（不需要 NVIDIA）、Cloud SSH、自建 Docker GPU、或 AutoDL。它们不会悄悄互相 fallback。
- **一套用词** — Study、hypothesis、run、result。控制台、MCP 和 [Graph 契约](docs/graph-contract.md) 用同一套词。

<p align="center">
  <img src="docs/images/readme-research-zh.png" alt="Gemcp 研究控制台：Study、下一步和 Graph" width="960" />
</p>
<p align="center"><em>首页是研究视图。预算、Provider、节点、告警都在 Lab，点一下就能到。</em></p>

## 五分钟本地跑起来（笔记本，不用 GPU）

需要：Go 1.21+（`go.mod` 钉的是 1.26.11，会自动拉官方工具链）、Node.js 22+、本机 `127.0.0.1:5432` 上的 PostgreSQL 16+、GNU `make` 和 Python 3。Debian/Ubuntu 源里的 Go 和 PostgreSQL 够用来引导。

```bash
./scripts/bootstrap-local.sh
./scripts/dev-serve.sh
```

打开 [http://127.0.0.1:8080](http://127.0.0.1:8080)。第一次访问是初始化（Owner → Compute → Project）。AutoDL 选跳过。把一次性 Agent Token 复制下来，之后不会再显示。Owner 邮箱/密码在 `.env` 的 `GEMCP_DEV_OWNER_*`。

脚本会从 `deploy/env.local.example` 写出仓库根目录的 `.env`，生成 `GEMCP_MASTER_KEY` 和 `GEMCP_BOOTSTRAP_TOKEN`，创建 `gemcp` 角色和数据库，并编译 `./bin/gemcp`。这条路径 **不要** 去抄 `.env.example`（那是生产 Compose 模板）。同一台机器上要再跑一个实例，在另一个 checkout 里运行 `GEMCP_LOCAL_PORT=8090 ./scripts/bootstrap-local.sh`（[说明](docs/tester-brief.zh.md#同一台机器上的第二个实例)）。

第二个终端可以跑自检：

```bash
./scripts/local-http-smoke.sh   # 健康检查、初始化、MCP initialize
./scripts/local-cpu-loop.sh     # 五步 CPU 实验，不需要 NVIDIA
```

顶栏可以切换中文 / English。

## 接上一个 Agent

1. 登录后打开 **Lab → Agent**。
2. 创建一次性 **MCP setup link**（如果还要 Cloud SSH，用 Handshake prompt）。只发给目标 Agent，并且让它在研究仓库目录里启用。
3. 让 Agent 自己完成注册。不要把长期 Token 贴进聊天。
4. 任何付费运行之前，Agent 必须把提案亮给你看（仓库、commit、命令、资源、最坏情况人民币、confirmation digest）。你在 **Evidence（证据）** 里批准这个精确 digest：**确认并启动** 会直接运行，**仅批准，由 Agent 提交** 则让 Agent 去提交。在聊天里说同意，不算批准付费运行。

有 Token 之后，Cursor 项目配置（`.cursor/mcp.json`）：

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

生产环境用 `https://<gemcp-host>/mcp`。各客户端完整片段：[Owner MCP 指南](guides/owner-mcp.md)。工具列表：[MCP 客户端](docs/mcp.md)。

`submit` 权限只是技术能力，不是空白支票。付费提案仍然要你批准它的 digest，而且只有控制台能批准。

## 一次付费运行怎么走

在付费的 AutoDL 后端上，你的批准由服务端强制，不是提示词里的一句请求：

- 在 Owner 从控制台批准该提案的精确 digest 之前，`submit_prepared_experiment` 一律返回 `approval_required`。这时没有 Experiment，也没有预留预算。
- 一次批准只对应一个提案和一条 digest，提案过期（准备好之后两小时）就失效。提案变了，就要重新批准。Gemcp 会记录是谁、在什么时候批准的。
- Agent 不能批准自己的运行。没有任何 MCP 工具能批准，批准接口不接受 Agent Token，聊天里的回复也不算。
- `submit_experiment` 是旧的 Advanced 兼容路径，没有提案可以批准，所以付费后端会拒绝它。有活跃 Study 时它同样会被拒绝。

自建节点、Cloud SSH 和本地 CPU 的运行不计费。默认情况下，服务端允许 Agent 自己提交这些运行，“等你同意”只是写给 Agent 的要求。如果这些运行也要由服务端强制你的批准，把 **Lab → Project → Owner 批准** 设为 **必须由 Owner 批准**。

花钱规则、合法边、`close_run` 能写什么：[Graph 契约](docs/graph-contract.md)。

## 活跑在哪

| 后端 | 典型用途 | GPU |
| --- | --- | --- |
| 本地进程 | 笔记本冒烟 / CPU 夹具 | 不需要 |
| Cloud SSH（实验性） | 在已登记的 Linux 机器上直接跑 argv | 可选 |
| 自建节点 | 你自己的机器上 `gemcp-node` + Docker | NVIDIA |
| AutoDL 私有云 / 公有弹性 | 官方 Job API | 需要 |

付费 AutoDL 需要能从外网访问的 HTTPS `GEMCP_PUBLIC_URL`，并且打开调度器。Cloud SSH 要到 `GEMCP_SSH_CLOUD_ENABLED=true` 才会启用。细节：[自建节点](docs/self-hosted-nodes.md)、[Cloud SSH](docs/ssh-cloud-nodes.md)、[Provider](docs/provider-operations.md)。

```text
你  --HTTPS Web-->  Gemcp  --MCP-->  编码 Agent
                      |
                      +--> PostgreSQL
                      +--> 本地 CPU / SSH 主机 / gemcp-node / AutoDL
```

Vue 控制台嵌在 Go 发布二进制里。不需要 Redis、Kubernetes，也不需要单独跑前端。

## Gemcp 不是什么

- **不是实验追踪**（MLflow、Weights & Biases）—— 追踪工具记录你已经跑过的；Gemcp 决定一次运行能不能开始。
- **不是 Agent 框架、作业队列或集群调度**（LangGraph、Slurm、Ray、ClearML）—— harness 留在外面，MCP 是唯一的门，后端也不会悄悄互相 fallback。
- 五个品类，每条都附仓内依据：**[NON-GOALS.md](NON-GOALS.md#中文)**。

## 文档怎么找

| 你想… | 看这里 |
| --- | --- |
| 当人来用产品（本页） | [README.md](README.md) · [README.zh.md](README.zh.md) |
| 知道 Gemcp 刻意不做什么 | [NON-GOALS.md](NON-GOALS.md#中文) |
| 给 Cursor / Claude / Codex 接线 | [guides/owner-mcp.md](guides/owner-mcp.md) |
| **作为** MCP Agent 操作 Gemcp | [guides/agent-mcp.md](guides/agent-mcp.md) |
| 在本仓库里改代码 | [AGENTS.md](AGENTS.md) |
| 搞清 Study / hypothesis / run / result | [docs/graph-contract.md](docs/graph-contract.md) |
| 看控制面怎么分层 | [docs/architecture.md](docs/architecture.md) · [交互框架图](docs/framework-map.html)（中文） |
| 走一遍控制台 | [docs/web-console.md](docs/web-console.md) · [docs/research-workbench.md](docs/research-workbench.md) |
| 测一个 checkout | [docs/tester-brief.zh.md](docs/tester-brief.zh.md) |
| 衡量 Agent 通过 Gemcp 做研究的质量 | [docs/research-bench.md](docs/research-bench.md)（英文） |
| Compose 部署 | [deploy/README.md](deploy/README.md) |
| 看发了什么 | [docs/releases.md](docs/releases.md) · [docs/roadmap.md](docs/roadmap.md) |

运行中的控制平面也会在 `/docs/owner-mcp.md` 和 `/docs/agent-mcp.md` 提供 Owner / Agent 指南。再往下：[setup API](docs/setup-api.md)、[Agent Token](docs/agent-tokens.md)、[架构](docs/architecture.md)、[交互框架图](docs/framework-map.html)、[执行](docs/execution.md)、[财务](docs/finance.md)、[诊断](docs/diagnostics.md)、[通知](docs/notifications.md)。

## 生产部署

```bash
./bin/gemcp keygen
./bin/gemcp bootstrap-token
cp .env.example deploy/.env
# 填入刚生成的凭据，保持 GEMCP_ENV=production
cd deploy
docker compose up -d --build
```

把源站绑在 localhost，用已配置的 Cloudflare Tunnel 对外。不要把 8080 暴露到公网。已有 Compose 部署在重建数据库容器前，必须先做 [PostgreSQL 18 卷升级](deploy/README.md#postgresql-18-volume-upgrade)。

完整清单：[deploy/README.md](deploy/README.md)。

## 开发

```bash
npm --prefix frontend install
make test
make frontend-test
make build
```

浏览器测试（每台机器做一次）：

```bash
npx --prefix frontend playwright install chromium
make frontend-e2e
```

## 安全

仓库里不要放真实的 AutoDL、SMTP、Git、Runner、Agent setup、Node setup 或实验密钥。Provider、SMTP 和 Git 私钥静态加密。Agent / Node 的 setup code 和长期 Token 只存 HMAC 摘要。AutoDL Runner Token 按 Attempt 作用域发放，不会进用户命令环境。自建作业容器拿不到任何 Gemcp 凭据。

付费运行靠 Owner 的控制台登录来批准。不要让 Agent 接触这个登录，也不要让它接触存有 Owner 密码的 `.env`。

## 许可证

[MIT](LICENSE)。版权所有 © 2026 Xinrun Li。提交的贡献按同一许可证授权。
