# AutoDL training edition

[English](#english) · [中文](#中文)

## English

Gemcp's default process is the full research control plane: Study, hypothesis, run, result, four compute backends, and the human-confirmed spend gate. `GEMCP_EDITION=autodl-train` is the same binary with a smaller door. It schedules AutoDL Private Cloud and Public Elastic training jobs and shelves the research layer and the other backends. Unset, or `GEMCP_EDITION=full`, is unchanged.

There is no separate lite binary, build tag, or compile-time subset. The only build tag in the tree is `webembed`, which embeds the Vue console. `research-lite` in [auto-research-bot-proposal.zh.md](auto-research-bot-proposal.zh.md) is an unshipped idea for a smaller research tool list. It is not this edition.

```bash
GEMCP_EDITION=autodl-train ./bin/gemcp serve
GEMCP_EDITION=autodl-train ./bin/gemcp watchdog
```

Restart both processes after changing the variable. `GET /api/v1/version` returns `"edition":"autodl-train"`. The Owner console opens on Training jobs. `/docs/agent-mcp.md` and `get_usage_guide` serve the training guide instead of the research Graph guide.

### Flex mode

`submit_experiment` is not a flex path. It still requires a registered repository, an approved environment, and a resource profile, and it still waits on a Study when one is active. Named workloads and one-shot saves also start from a repository that is already registered. There is no standing approval on the full edition.

`GEMCP_AUTODL_FLEX=true` is accepted only together with `GEMCP_EDITION=autodl-train`. Restart `serve` and `watchdog`. The new MCP tool is `run_flex_training`. It is absent when flex is off.

An Agent Token with `submit` can pass a GitHub URL, a ref, argv, an image UUID, a GPU name and count, a Public Elastic region (or Private Cloud), and an optional `/root/autodl-fs/` dataset path. Gemcp records the repository, environment, GPU profile, and dataset binding itself. The token's Project, created at first-run, is still the budget boundary. Flex does not create a Project, a Provider account, or a Study.

A public GitHub repository is activated immediately. A private one returns its deploy public key and does not spend until that key or a write-only HTTPS token is installed.

Auto-confirm is a lease on the Agent Token, not a property of the tool:

```http
PUT /api/v1/projects/{project}/agent-tokens/{token}/flex-lease
```

```json
{
  "per_run_milli": 5000,
  "period_milli": 100000,
  "price_to_milli": 3600,
  "max_gpu_num": 1,
  "gpu_names": ["RTX 4090"],
  "image_uuids": ["image-0123abcd"],
  "regions": ["westDC2", "westDC3"],
  "expires_at": "2026-12-31T00:00:00Z"
}
```

`per_run_milli` cannot exceed the Project per-run cap. `period_milli` cannot exceed the monthly budget. `price_to_milli` is the Owner's worst-case milli-CNY per GPU-hour; the Agent cannot lower it to shrink the reservation and cannot set the lease. Optional `regions` lists Public Elastic region codes the lease may use. Private Cloud, Cloud SSH, and self-hosted codes are rejected. The Owner console **Lease** button calls this same PUT and DELETE. It does not add another authorization model.

A run inside the lease, the image list, the GPU list, the region list, and both caps is submitted by the server. The budget reservation, audit event `flex.auto_confirmed`, emergency stop, and secret box stay on the existing path. A run outside the lease comes back as a proposal and a reason and still needs the exact digest. `DELETE` the same path to clear the lease. With no lease, flex still records the rows and never spends. `get_project_options.flex_lease.present` is `false` in that case; the field is not omitted.

`get_project_options.elastic_stock` is a read-only Public Elastic inventory: region, GPU name, idle count, and price. It does not spend and does not create a deployment. Tests use a fixture reader when no AutoDL credential is configured. The documented stock endpoint does not return a unit price; `price_quoted` is false unless the response includes one, and `price_milli` is then the ceiling sent as `price_to`.

If the lease lists regions and the named region has no stock, the server may place another allowlisted region that has stock. The actual region is written into `confirmation_summary` and the `flex.auto_confirmed` audit, and the confirmation digest binds that region. This is not a silent switch, and it does not fall back to Private Cloud, Cloud SSH, or a self-hosted node. If no allowlisted region has stock, the result is `no_stock` plus the stock snapshot. Nothing is submitted.

`replace_flex_training` replaces a failed, preempted, or out-of-stock Public Elastic job inside the same lease: same repository, commit, argv, and image. `gpu_num` cannot exceed the lease `max_gpu_num` or the original count. `replica_num` stays 1. It is the same digest and lease path, not a new spend path. MCP is pull-only. `get_experiment` carries preemption, no-stock, and the stop reason. `list_experiments` stays compact and sets `needs_detail` when that detail should be read. Owner SMTP is unchanged; the Agent is not pushed.

An inline or uploaded entrypoint is not part of this switch. The Runner still fetches a Git archive.

### What stays

- AutoDL Provider configuration for Private Cloud (`https://private.autodl.com`) and Public Elastic (`https://api.autodl.com`).
- Repository registration, dataset bindings under `/root/autodl-fs/`, and Provider-visible image environments.
- `prepare_experiment` → Owner confirms the exact digest → `submit_prepared_experiment`. The digest still binds repository, commit, argv or workload, backend, and the worst-case reservation. Budget, finance, and audit are the same ledger.
- Job status, bounded logs, `metrics.json`, `list_artifacts` / `read_artifact`, and `cancel_experiment`. Owner stop and emergency stop stay.
- Agent Tokens, Projects, diagnostics for AutoDL, and notifications.
- The master key and secret box. Agents still never receive Provider tokens.

AutoDL create still needs `GEMCP_SCHEDULER_ENABLED=true` and a credential-free HTTPS `GEMCP_PUBLIC_URL`. This edition does not call AutoDL by itself.

### What is shelved

MCP tools and Owner routes for the research Graph return as absent: `get_research_workspace`, `update_research_workspace`, `get_next_actions`, `export_research_plan_sync`, `close_run`, and the experiment catalog. A training result stays on the Experiment. It is not written back as Graph evidence.

Local CPU, Cloud SSH, and self-hosted `gemcp-node` are forced off, including when `GEMCP_SSH_CLOUD_ENABLED`, `GEMCP_LOCAL_PROCESS_ENABLED`, or `GEMCP_SELF_HOSTED_ENABLED` is set in a copied environment file. Their MCP tools and HTTP routes are rejected. They do not fall back to AutoDL.

Public Pro image bake is not part of this edition. `register_environment` still records a Provider-visible AutoDL image.

Studies already stored in PostgreSQL are not deleted. While this edition is on, `prepare_experiment` does not require `from_node_id` even if a Study remains. Set `GEMCP_EDITION=full` and restart to use them again.

`internal/researchbench` and `examples/research-bench` stay in the repository for the full edition. They are not a route on this process. The benchmark's Agents call the shelved Graph tools, so run it against a full-edition process.

### What this edition does not add

Multi-GPU is the confirmed resource profile `gpu_num` on one container. Public Elastic still sends that container to the confirmed region (`dc_list`). `internal/execution/provider.go` creates every deployment with `replica_num=1` and `parallelism_num=1`. Failed infrastructure attempts retry inside `GEMCP_MAX_ATTEMPTS`. There is no tool to scale a running deployment or to replace a live machine. `replace_flex_training` only replaces a failed, preempted, or out-of-stock job, still inside the lease and the digest. It must not reopen the research Graph.

The research packages and tables stay compiled in. A later change can split them behind a build tag if a smaller binary is worth the extra test matrix. This switch is the safe cut: the default test suite runs the full edition, and the slim tests cover what is exposed and what is rejected.

---

## 中文

Gemcp 默认进程是完整研究控制面：Study、hypothesis、run、result、四条算力后端，以及人确认后的花钱闸门。`GEMCP_EDITION=autodl-train` 是同一个二进制上的一扇更小的门。它只调度 AutoDL 私有云和公有弹性训练作业，并把研究层和其他后端收起来。不设置，或 `GEMCP_EDITION=full`，行为与原来一致。

没有单独的精简二进制、构建标签或编译期子集。仓库里唯一的构建标签是 `webembed`，用来嵌入 Vue 控制台。[auto-research-bot-proposal.zh.md](auto-research-bot-proposal.zh.md) 里的 `research-lite` 是一份未落地的研究工具精简设想，不是这个版本。

```bash
GEMCP_EDITION=autodl-train ./bin/gemcp serve
GEMCP_EDITION=autodl-train ./bin/gemcp watchdog
```

改完变量后重启这两个进程。`GET /api/v1/version` 返回 `"edition":"autodl-train"`。Owner 控制台打开就是训练作业。`/docs/agent-mcp.md` 和 `get_usage_guide` 提供训练指南，而不是研究 Graph 指南。

### 弹性提交

`submit_experiment` 不是弹性路径。它仍然要求仓库、环境和资源档案已经存在。完整版本没有长期授权。

只有 `GEMCP_EDITION=autodl-train` 时才能再设 `GEMCP_AUTODL_FLEX=true`。重启后才会出现 MCP 工具 `run_flex_training`。Agent 传入 GitHub URL、ref、argv、镜像 UUID、GPU 名称和数量、公有弹性区域，以及可选的 `/root/autodl-fs/` 数据集路径。Gemcp 自己写下仓库、环境、GPU 档案和数据集绑定。Token 所属的 Project 仍是预算边界。公开仓库会立即激活；私有仓库只返回 Deploy Key 公钥，装上之前不会花钱。

自动确认是 Agent Token 上的租约，用 `PUT /api/v1/projects/{project}/agent-tokens/{token}/flex-lease` 写入。控制台的「租约」按钮走同一条 PUT 和 DELETE，不另造授权模型。单次上限不能超过 Project 的单次上限，周期上限不能超过月度预算。`price_to_milli` 是 Owner 认定的每 GPU 小时最坏毫元，Agent 不能设置租约，也不能把它改小来缩小预留。可选的 `regions` 只接受公有弹性区域代码，不接受私有云、Cloud SSH 或自建节点。

租约覆盖的运行由服务端提交，预算预留、审计 `flex.auto_confirmed`、紧急停止和秘密盒都还在。超出租约的运行退回提案和原因，仍要确认精确 digest。没有租约时，flex 只登记记录，不会花钱。`get_project_options.flex_lease.present` 此时为 `false`，不会省略这个字段。

`get_project_options.elastic_stock` 是只读的公有弹性库存：区域、卡型、空闲数量和标价。不花钱，不创建 deployment。没有 AutoDL 凭据时用 fixture 测完。文档里的库存接口不返回单价；响应里没有单价时 `price_quoted` 为 false，`price_milli` 是查询时带上的上限，不是行情价。

租约列了允许区域，且 Agent 点名的区域没货时，服务端可以改放到另一个允许且有货的区域。实际区域写进 `confirmation_summary` 和 `flex.auto_confirmed` 审计，确认 digest 绑的也是这个实际区域。这不是静默换区，也不会落到私有云、Cloud SSH 或自建节点。允许区域都没货时返回 `no_stock` 和库存快照，不提交。

`replace_flex_training` 在同一条租约里替换失败、被抢占或没货的公有弹性作业：同一仓库、同一 commit、同一 argv、同一镜像。`gpu_num` 不能超过租约上限，也不能超过原来的数量。`replica_num` 保持 1。它不是绕过摘要和租约的新花钱路径。MCP 是拉模式。抢占、没货和停止原因在 `get_experiment` 里。`list_experiments` 保持紧凑，需要看详情时带 `needs_detail`。Owner 的 SMTP 通知不变，不给 Agent 推送。

内联或上传的入口程序不在这次改动里，Runner 仍然拉取 Git 归档。

### 还在

- AutoDL Provider 配置：私有云（`https://private.autodl.com`）和公有弹性（`https://api.autodl.com`）。
- 仓库登记、`/root/autodl-fs/` 下的数据集绑定，以及 Provider 可见的镜像环境。
- `prepare_experiment` → Owner 确认精确 digest → `submit_prepared_experiment`。digest 仍然绑住仓库、commit、argv 或 workload、后端，以及最坏情况预留。预算、财务和审计还是同一本账。
- 作业状态、有界日志、`metrics.json`、`list_artifacts` / `read_artifact`，以及 `cancel_experiment`。Owner 停止和紧急停止还在。
- Agent Token、Project、面向 AutoDL 的诊断，以及通知。
- 主密钥和秘密盒。Agent 仍然拿不到 Provider Token。

真正创建 AutoDL 部署仍然需要 `GEMCP_SCHEDULER_ENABLED=true`，以及一个不含凭据的 HTTPS `GEMCP_PUBLIC_URL`。这个版本不会自己去调用 AutoDL。

### 收起来的部分

研究 Graph 的 MCP 工具和 Owner 路由会表现为不存在：`get_research_workspace`、`update_research_workspace`、`get_next_actions`、`export_research_plan_sync`、`close_run`，以及实验目录。训练结果留在 Experiment 上，不会写回 Graph 证据。

本地 CPU、Cloud SSH 和自建 `gemcp-node` 被强制关闭。即使从别的环境文件里拷来了 `GEMCP_SSH_CLOUD_ENABLED`、`GEMCP_LOCAL_PROCESS_ENABLED` 或 `GEMCP_SELF_HOSTED_ENABLED`，也一样。对应的 MCP 工具和 HTTP 路由会被拒绝。它们不会改道到 AutoDL。

公有云 Pro 镜像烘焙不属于这个版本。`register_environment` 仍然可以登记 Provider 可见的 AutoDL 镜像。

PostgreSQL 里已经有的 Study 不会被删除。这个版本开启时，即使 Study 还在，`prepare_experiment` 也不再要求 `from_node_id`。改回 `GEMCP_EDITION=full` 并重启，就可以继续用它们。

`internal/researchbench` 和 `examples/research-bench` 留在仓库里，给完整版本用。它们不是这个进程上的路由。基准里的 Agent 会调用被收起来的 Graph 工具，所以要对着完整版本的进程跑。

### 这个版本没有新加的能力

多 GPU 是确认过的资源档案里的 `gpu_num`，作用在一个容器上。公有弹性仍把这个容器发到确认过的区域（`dc_list`）。`internal/execution/provider.go` 创建每个部署时 `replica_num=1`、`parallelism_num=1`。基础设施失败后的重试仍在 `GEMCP_MAX_ATTEMPTS` 之内。没有工具可以扩大正在运行的部署，也没有工具可以替换一台活着的机器。`replace_flex_training` 只替换失败、被抢占或没货的作业，仍然走租约和 digest，不应该把研究 Graph 再打开。

研究相关的包和表仍然编译在二进制里。如果以后值得为更小的二进制增加一套测试矩阵，可以再拆成构建标签。这次开关是风险更小的一刀：默认测试跑完整版本，精简测试只覆盖暴露了什么、拒绝了什么。
