# Third-party MCP clients

Gemcp exposes the official MCP Streamable HTTP transport at:

```text
https://<gemcp-host>/mcp
```

Production is HTTPS. Local HTTP loopback is also accepted, for example `http://127.0.0.1:8080/mcp`, when `GEMCP_PUBLIC_URL` is that origin. The server currently registers **35** tools. A Streamable HTTP `initialize` against loopback returns 200 with a valid Agent Token.

Every request requires a project-scoped Agent Token:

```http
Authorization: Bearer gmc_<identifier>_<secret>
```

Create a short-lived **MCP setup link** from the Owner console and let the Agent install its own credential. The same link works for Pi, Codex, OpenCode, Claude Code, and Grok. Enable Gemcp in the research repository directory, not as a global MCP. The advanced **Token** action remains available through the console or the [Agent access API](agent-tokens.md). Gemcp stores only HMAC-SHA-256 digests. Revocation and expiration are checked on every HTTP request, and the authenticated Token identity is bound to the MCP session.

## MCP setup link

The Owner sends one URL from `/agent/setup#code=...`. The Agent reads the public setup instructions at `/agent/setup` and enrolls its own MCP client. The code remains in the URL fragment and is not sent by link previews or ordinary page requests.

Claiming creates a short-lived `read`-only credential. After the Agent discovers all thirty-five tools and verifies guide, options, and cost, completion activates the Owner-selected scopes and lifetime. Claim and complete are retry-safe if the final response is lost.

## Pi with pi-mcp-adapter

Pi can run the fixed installer from the same configured origin when `pi-mcp-adapter` is already installed.

The installer merges a `gemcp-<project>` server into `<Pi agent dir>/mcp.json`, preserves existing servers, writes mode `0600`, exposes all thirty-five bounded Gemcp tools through `directTools`, and verifies tool discovery plus guide, options, and cost calls. A local credential-reading helper supports the current session without printing the Token. One `/reload` activates native `gemcp-<project>_*` tools through the adapter.

Claimed credentials remain `read`-only and expire at the setup deadline until verification completes. Completion activates the Owner-selected scopes and lifetime, clears the setup capability, and leaves only a credential-free local receipt. The complete API and installer are retry-safe if the final response is lost.

## Built-in operating guides

The production service serves two non-secret Markdown documents from its configured `GEMCP_PUBLIC_URL`:

```text
https://<gemcp-host>/docs/owner-mcp.md
https://<gemcp-host>/docs/agent-mcp.md
```

The Owner guide covers client setup, scope selection, approval policy, verification, rotation, and incident response. The Agent guide is the handoff document: download or copy it separately after configuring the MCP client. Do not append the Agent Token to either document or paste the Token into an Agent prompt. The human product overview is the repository [README](../README.md); [AGENTS.md](../AGENTS.md) is only for coding agents working in this tree.

MCP clients can discover the same Agent guide through all three capability levels:

- Tool: `get_usage_guide` for clients that primarily expose Tools.
- Resource: `gemcp://docs/agent-guide` with MIME type `text/markdown`.
- Prompt: `operate_gemcp`, which loads the safe operating workflow as a user message.

The server's initialization instructions also summarize the mandatory preflight and approval boundary. The Markdown files in [`guides/`](../guides/) are the embedded source used by the HTTP routes, Tool, Resource, Prompt, and Owner console download.

## Exported JSON

The one-time download uses the `mcpServers` format accepted by Claude Code and Cursor:

```json
{
  "mcpServers": {
    "gemcp-project": {
      "type": "http",
      "url": "https://gemcp.example.com/mcp",
      "headers": {
        "Authorization": "Bearer gmc_abcd123_<one-time-secret>"
      }
    }
  }
}
```

This file contains a live secret. Do not commit it, attach it to an issue, or send it through chat. Import it into the intended client and then move the Token to that client's secret or environment-variable mechanism.

The Agents page also exposes a non-secret template:

```json
{
  "mcpServers": {
    "gemcp-project": {
      "type": "http",
      "url": "https://gemcp.example.com/mcp",
      "headers": {
        "Authorization": "Bearer ${GEMCP_AGENT_TOKEN}"
      }
    }
  }
}
```

Environment interpolation syntax differs by client. Use the matching configuration below rather than assuming one placeholder syntax is universal.

## Claude Code

Claude Code accepts remote HTTP servers in `.mcp.json`, `~/.claude.json`, or through `claude mcp add-json`. For project configuration, create `.mcp.json`:

```json
{
  "mcpServers": {
    "gemcp-project": {
      "type": "http",
      "url": "https://gemcp.example.com/mcp",
      "headers": {
        "Authorization": "Bearer ${GEMCP_AGENT_TOKEN}"
      }
    }
  }
}
```

Set the secret in the environment that launches Claude Code:

```bash
export GEMCP_AGENT_TOKEN='gmc_abcd123_<secret>'
claude mcp list
```

Start Claude Code, approve the project MCP server when prompted, and open `/mcp`. The server should report connected and expose the Gemcp tools. Claude Code requires `type: "http"` or `type: "streamable-http"` when a remote `url` is present.

For a personal credential that must not enter source control, use Claude's local or user scope instead of committing an inline bearer header.

## Cursor

Cursor reads project configuration from `.cursor/mcp.json` and global configuration from `~/.cursor/mcp.json`. Cursor's environment syntax is `${env:NAME}`:

```json
{
  "mcpServers": {
    "gemcp-project": {
      "type": "http",
      "url": "https://gemcp.example.com/mcp",
      "headers": {
        "Authorization": "Bearer ${env:GEMCP_AGENT_TOKEN}"
      }
    }
  }
}
```

Set `GEMCP_AGENT_TOKEN` before launching Cursor, open **Customize**, select the server, and verify that its tools are available. Use **MCP Logs** in Cursor's Output panel for HTTP or authentication failures.

The downloaded one-time JSON can be opened directly as Cursor `mcp.json`, but it embeds the Token and must not be committed.

## Visual Studio Code

VS Code uses a different top-level key in `.vscode/mcp.json` or the user-profile MCP configuration. Use a password input so the Token is not stored in the workspace file:

```json
{
  "inputs": [
    {
      "type": "promptString",
      "id": "gemcpAgentToken",
      "description": "Gemcp Agent Token",
      "password": true
    }
  ],
  "servers": {
    "gemcp-project": {
      "type": "http",
      "url": "https://gemcp.example.com/mcp",
      "headers": {
        "Authorization": "Bearer ${input:gemcpAgentToken}"
      }
    }
  }
}
```

Run **MCP: List Servers**, start `gemcp-project`, enter the Token, and confirm trust. VS Code then lists Gemcp tools in Chat's tool picker. The generic download cannot be used unchanged because VS Code expects `servers`, not `mcpServers`.

## OpenAI Codex and ChatGPT desktop

Codex CLI, the Codex IDE extension, and the ChatGPT desktop app share Codex host configuration. Put the Token in the environment and add this to `~/.codex/config.toml` or a trusted project's `.codex/config.toml`:

```toml
[mcp_servers.gemcp-project]
url = "https://gemcp.example.com/mcp"
bearer_token_env_var = "GEMCP_AGENT_TOKEN"
```

```bash
export GEMCP_AGENT_TOKEN='gmc_abcd123_<secret>'
codex mcp list
```

In ChatGPT desktop, open **Settings**, select **MCP servers**, and restart after adding the Streamable HTTP server. Use `/mcp` in Codex or ChatGPT to inspect the connection. Codex configuration is TOML, so the exported JSON is a source for the URL and Token rather than a directly importable file. Prefer a trusted project's `.codex/config.toml`.

## OpenCode

OpenCode reads project configuration from `opencode.json` or `opencode.jsonc`. Remote HTTP servers use `type: "remote"` under the top-level `mcp` key:

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "gemcp-project": {
      "type": "remote",
      "url": "https://gemcp.example.com/mcp",
      "enabled": true,
      "headers": {
        "Authorization": "Bearer ${GEMCP_AGENT_TOKEN}"
      }
    }
  }
}
```

Set `GEMCP_AGENT_TOKEN` in the OpenCode process environment and keep the file in the research repository directory. Do not commit a live Token.

## Grok

Grok Build reads project `.grok/config.toml` first, then also loads `.mcp.json`, `.cursor/mcp.json`, and `~/.claude.json`. Prefer a project file so Gemcp is not a global MCP:

```toml
[mcp_servers.gemcp-project]
url = "https://gemcp.example.com/mcp"
headers = { Authorization = "Bearer ${GEMCP_AGENT_TOKEN}" }
```

```bash
export GEMCP_AGENT_TOKEN
grok mcp list
grok mcp doctor gemcp-project
```

If doctor reports the folder as untrusted, grant trust once with top-level `grok --trust` in this directory, then rerun `grok mcp doctor gemcp-project`. `grok mcp doctor` does not accept `--trust`.

`grok mcp add --scope project --transport http gemcp-project https://gemcp.example.com/mcp --header "Authorization: Bearer ${GEMCP_AGENT_TOKEN}"` writes the same project file. For local HTTP, use `http://127.0.0.1:8080/mcp` instead. Grok expands `${GEMCP_AGENT_TOKEN}` at load time. Do not commit a live Token or put Gemcp in `~/.grok/config.toml` unless this machine exists only for this repository.

## Other MCP clients

Any MCP client that supports Streamable HTTP and custom headers can connect with:

```json
{
  "type": "http",
  "url": "https://gemcp.example.com/mcp",
  "headers": {
    "Authorization": "Bearer <Agent Token>"
  }
}
```

The client must preserve the `Authorization` header on initialize, session, Tool, Resource, and Prompt requests. It must not redirect authenticated requests to another origin. A `401` response means the Token is missing, malformed, expired, revoked, or no longer valid for the project.

Gemcp sends a standard SSE comment immediately after a successful authenticated standalone stream opens. This ensures reverse proxies such as Cloudflare forward the stream before any server-initiated message exists. Clients that do not need server-initiated notifications may disable the optional standalone SSE stream and use Streamable HTTP POST responses only.

## Verify a new connection

Start with `get_usage_guide`, or read `gemcp://docs/agent-guide` when the client supports MCP Resources. This confirms authentication, the intended project ID, Token scopes, and the current operating contract without creating paid work.

Then call `get_project_options`. It is read-only and confirms all of the following:

- the configured origin is reachable (HTTPS in production, loopback HTTP locally);
- the bearer header is present;
- the Token maps to the intended project;
- the Token has `read` scope;
- approved repository, environment, and resource-profile IDs are visible.
- authorized Self-hosted Nodes are discovered from current heartbeats even before a runtime is configured; fixed readiness codes explain missing runtime, workspace upgrade, availability, or capacity requirements without exposing Node credentials. An Owner-approved workspace path and successful image history are visible only to that Project Agent.
- experimental Cloud SSH nodes appear in `ssh_cloud_nodes` even before Project authorization. `get_project_options` probes them on the control plane. No SSH host key, password, or private key is ever returned.
- `readiness` summarizes ready vs blocked compute and repeats the heartbeat contract: MCP `last_used_at` updates on every authenticated call; Self-hosted `last_seen_at` is the node heartbeat; Cloud SSH `last_probed_at` updates on this probe or an Owner probe. Monitor runs with `get_experiment`. Agents are Project-scoped and not exclusively bound to one node.

The installer also calls `get_project_cost` as a read-only setup check. Normal work then uses `prepare_experiment`, which resolves UUIDs, a moving ref, immutable commit, preflight, cost, and idempotency on the server. `get_project_options` and `get_project_cost` remain available for inspection and the Advanced direct path.

The production Agent handoff includes a complete initial instruction. Its central approval boundary is:

```text
Use Gemcp only through its MCP tools. Read the Gemcp usage guide when needed.
Use prepare_experiment for normal work. Present the exact immutable proposal and
worst-case reservation, then wait for human approval of its confirmation digest
before calling submit_prepared_experiment. When requires_owner_approval is true,
an Owner must give that approval in the Gemcp console; a chat reply is not enough.
```

## Tools

Study, hypothesis, run, result, highlight observation, and orphan have one definition in [Hypothesis–experiment Graph contract](graph-contract.md). MCP and the Owner console use those words.

- `get_usage_guide`: current Agent operating guide, authenticated project ID, Token scopes, Resource URI, and Prompt name.
- `list_repository_registrations`: active and pending repositories in the authenticated Project, including non-secret deploy public keys.
- `register_repository`: register a GitHub SSH or HTTPS URL in the authenticated Project; public repositories activate immediately; private repositories return a pending Deploy Key; requires `configure`.
- `verify_repository`: activate a pending repository after its read-only Deploy Key is installed, or after a write-only GitHub HTTPS token (`https_token`, PAT or fine-grained token with Contents: Read) is supplied; requires `configure`. Failures return the classified GitHub reason (Deploy Keys disabled, missing key, or invalid HTTPS token) and say Graph/catalog observation writes remain possible while pending. Deploy Keys disabled errors point at `https_token`. The token is never returned.
- `list_workspace_datasets`: declared dataset paths below Owner-approved trusted workspace roots.
- `register_workspace_dataset`: declare one normalized relative dataset path without authorizing a new host root; requires `configure`.
- `remove_workspace_dataset`: disable one declaration without deleting host data; requires `configure`.
- `get_research_workspace`: return Studies (including optional route binding), the selected iteration plan, the research Graph (nodes include `requested_ref` as `branch` when known — never an invented default branch), hypothesis records with `git_identity`, and next actions without starting a workload.
- `update_research_workspace`: create or update a Study (optional `protocol_branch`, `protocol_doc_path`, `code_ref_pattern`), replace the active plan, or record a Graph node; historical nodes should set `occurred_at` from the evidence committer date and optional `commit_sha`. A Study `name` is 1 to 80 letters, numbers, spaces, dots, underscores, or hyphens, and must start with a letter or number (`pattern` and `maxLength` are on the tool schema). Updating a node by `id` keeps omitted fields; bound runs, results, and `close_run` highlights cannot be edited. Requires `submit` and never starts a workload.
- `get_next_actions`: return the next scientific step for the selected Study from its hypotheses, runs, and observations — a decision or Experiment proposal, not only a legal-edge checklist. Asserted observations do not outrank `prepare_experiment` when no Experiment evidence exists. A paused or archived Study suggests review and plan-sync export instead of `prepare_experiment`; a paused Study also offers a human resume. In-flight runs still suggest `wait_run` or `close_run`. Prepare actions carry `allowed_ref_pattern` when the Study has a route. A result or decision may also suggest `export_research_plan_sync`.
- `export_research_plan_sync`: dry-run (default) a docs-only markdown amendment for the protocol branch; `dry_run=false` records an audit receipt. Each hypothesis lists its experiments and its observations, with `supports` / `contradicts` / `leads_to` and numbers labelled `(measured)` or `(asserted)`. Never a training run. Gemcp never pushes git. Requires `read` for dry-run and `submit` to record.
- `close_run`: write a result node on a terminal Experiment that already has a Graph run, and a highlight observation linked to the originating hypothesis; omit `metric_name` to copy the prepared `expected_metric` from the Experiment, or pass only `metric_name` to copy that value; `verdict` is `supports`, `contradicts`, or the default `inconclusive`, and only a succeeded run with a recorded metric may support or contradict; optionally attach the full Git commit containing a durable result manifest as `result_commit_sha`; host-process Cloud SSH runs have no Git checkout and must omit `result_commit_sha`; `study_id` may be omitted when `experiment_id` already identifies the bound run; requires `submit`.
- `get_experiment_catalog`: return registered repository identity plus extracted catalog rows (Setting, method, implementation, metric, result, link, hash, branch) without starting a workload.
- `record_experiment_catalog`: persist raw experiment rows from research branches of a registered GitHub repository; requires `submit` and never starts a workload.
- `prepare_experiment`: resolve a repository/ref, safe argv or a named `workload` plus typed `parameters`, compatible defaults, preflight checks, cost, and a short-lived immutable proposal without reserving budget. A named workload resolves from `gemcp.yaml` at the verified commit when present; otherwise it can use a Project workload saved from a succeeded one-shot. `runtime_preset` may be `smoke` (300s), `probe` (3600s), `train` (up to the Project max runtime), or `provision` (Gemcp-owned AutoDL dataset fetch; omit argv and workload). Optional `install_dependencies` runs `python -m pip install --user` from the verified commit. AutoDL probe/train require a Project dataset binding under `/root/autodl-fs/`. When a Study exists, `from_node_id` must be a connected hypothesis, or a plan that traces back to a hypothesis through `leads_to` parents, and is bound into the confirmation digest. Isolated nodes and plans hanging only off the question cannot prepare. When the Study route names `code_ref_pattern`, pass a matching live `ref`; omitting `ref` would bind the repository default branch. The proposal and submitted Experiment include `git_identity`. `requires_owner_approval` in the proposal says whether an Owner must approve the digest in the console before it can be submitted. For experimental Cloud SSH, omit `image` and optionally omit repository; pass `argv` and optional `cwd`. Do not invent SSH credentials, wrap argv in a shell, or write wget/curl/conda.
- `list_dataset_bindings` / `register_dataset_binding` / `remove_dataset_binding`: Project AutoDL or Cloud SSH dataset roots, optional catalog (`scanobjectnn-objbg` or local CPU `modelnet40-mini`) and HTTPS sources, and `GEMCP_DATASET_*` injection; AutoDL write tools require `configure`. Catalog `modelnet40-mini` also accepts `submit` when `GEMCP_LOCAL_PROCESS_ENABLED` is on so a skip_provider smoke token can register the CPU fixture. Registration never uploads data; `runtime_preset=provision` downloads allowlisted sources.
- `register_environment` / `remove_environment`: register or disable a Provider-visible AutoDL image for the Project, or ensure the Cloud SSH host Environment (`backend=ssh_cloud` or `image_uuid` `host`/`cpu`/`local`). AutoDL writes require `configure`. The local CPU host Environment accepts `submit` when `GEMCP_LOCAL_PROCESS_ENABLED` is on. A finished image bake `image_uuid` is accepted.
- `request_image_bake`: persist a zero-cost `requested` AutoDL Pro bake with a confirmation digest. Requires `configure`. Does not create a Pro instance, Experiment, Graph node, or budget reservation.
- `get_image_bake` / `list_image_bakes`: observe bake status and a finished `image_uuid`. Requires `read`. There is no MCP tool that starts paid Pro.
- `register_ssh_cloud_node`: register a Cloud SSH host for the Token's Project. Remote hosts require `operate_nodes`. The loopback CPU stub (empty host or `127.0.0.1`) accepts `submit` when `GEMCP_LOCAL_PROCESS_ENABLED` is on and is probed immediately. Credentials are write-only. With local process enabled, omitted loopback host/user/password become `127.0.0.1` / `$USER` / `local-process`.
- `rotate_ssh_cloud_node_credential`: replace the encrypted SSH password or private key; requires `operate_nodes`.
- `submit_prepared_experiment`: submit one confirmed proposal by ID and digest after re-validating the Graph origin; identical retries return the same Experiment and bind its Graph run node. A proposal that needs an [Owner approval](graph-contract.md#owner-approval) and has none returns `approval_required` and creates nothing; no MCP tool can approve it. A doomed bind is rejected before budget is reserved, with the Graph's own reason (for example `research graph node limit reached` when the Study is full, or why `from_node_id` can no longer start a run). If the Graph changes in that instant, the response carries the submitted Experiment plus `graph_bind_warning` — fix the Graph and retry this same submit instead of preparing again. Agents do not auto-submit. The Owner console can approve the digest for the Agent, or confirm it and start the Experiment; a refused bind gives the Owner the same reason.
- `get_project_options`: approved repositories, environments, resource profiles, dataset bindings, dataset source catalog, Provider-visible images, `onboarding.public_cloud.next_steps`, `onboarding.local_cpu.next_steps` when Cloud SSH is the only backend, project limits and `approval_mode`, dynamically discovered authorized Self-hosted Node readiness, experimental Cloud SSH node readiness, and a `readiness` summary with the heartbeat contract. With local process enabled, `EnsureForProject` auto-creates the loopback `local-cpu` node and seeds catalog `modelnet40-mini`. Cloud SSH listing does not require prior Project access; the control plane probes registered nodes.
- `submit_experiment`: Advanced compatibility path for a full commit SHA, arbitrary shell command, and caller-managed idempotency key. Rejected on paid backends and in `owner_required` Projects, because it has no proposal for an Owner to approve, and when the Project has an active Study; use `prepare_experiment` with `from_node_id` instead.
- `get_experiment`: current state, immutable specification including Dataset Binding snapshots, normalized `assessment`, all Attempts (failure, exit, log-tail, metrics, timing), bounded `log_tail`, `metrics.json` projection, Runner stage history, backend observation, registered artifact names and manifest, settlement (`reserved_cost_milli`, `estimated_cost_milli`, `budget_finalized_at`), and timeline. This is the monitoring surface; it does not expose SSH or remote files.
- `list_experiments`: compact recent experiments with optional state filters. Use `get_experiment` for Attempts, assessment, timeline, logs, and artifacts.
- `cancel_experiment`: cancel queued work immediately or request cancellation of active work.
- `list_artifacts`: durable output path, registered artifact names, and a manifest with media type, size, checksum, and availability. Not filesystem browsing.
- `read_artifact`: bounded text or JSON read of one registered filename. Rejects paths. Shared-storage-only files such as `gemcp-launch.log` are listed but not downloaded.
- `get_project_cost`: current monthly reservations, estimated charges, adjustments, and available capacity.

Scope mapping:

| Scope | Required for |
| --- | --- |
| `read` | usage guide, options, research workspace, next actions, experiment queries, artifact listing and bounded artifact reads, cost queries, image bake status, and `export_research_plan_sync` dry-run |
| `submit` | research updates, close_run, prepare, prepared submission, Advanced direct submission, recording a plan-sync audit receipt, and the local CPU stub (`register_ssh_cloud_node` loopback, host Environment, catalog `modelnet40-mini`) when `GEMCP_LOCAL_PROCESS_ENABLED` is on. That flag does not add `configure` or `operate_nodes`. Remote Cloud SSH registration and credential rotation still require an explicit `operate_nodes` grant, and `get_usage_guide` reports only the scopes stored on the token |
| `cancel` | `cancel_experiment` |
| `configure` | register and verify Project repositories; register or disable trusted-workspace dataset paths and AutoDL dataset bindings; request a zero-cost image bake |
| `operate_nodes` | register Cloud SSH hosts and rotate their credentials; off by default in production and not included in `configure`. skip_provider local setup tokens include it |

No scope can approve a paid run. That takes an Owner in the console, whatever scopes the Token has.

Issue the minimum scopes needed by the third-party Agent.

## Prepared submission contract

The normal call may omit the repository and ref when the Project has one active repository with a default branch **and the Study has no `code_ref_pattern`**. If the Study route names an allowed live-ref family, `ref` is required and must match:

```json
{
  "argv": ["python", "tools/smoke.py"],
  "runtime_preset": "smoke",
  "from_node_id": "hypothesis-or-plan-node-id"
}
```

Preparation returns the resolved full commit, resources, checks, exact argv, display command, runtime policy, CNY reservation, expiry, proposal ID, and confirmation digest. It creates no Experiment, Attempt, Provider resource, or budget entry. After the human approves the exact proposal, submit only:

```json
{
  "proposal_id": "proposal-id",
  "confirmation_digest": "sha256:exact-confirmed-digest"
}
```

When `requires_owner_approval` is true, the human has to be an Owner approving that digest in the console. Until then the call fails with an error that starts with `approval_required`. Nothing is created and the proposal stays valid, so send the same call again after the approval. [Owner approval](graph-contract.md#owner-approval) lists which backends need it.

Gemcp rechecks drift and budget. A retry with the same proposal returns the original Experiment.

## Advanced submission contract

`submit_experiment` is accepted only where no Owner approval is required and the Project has no active Study. On a paid backend it always fails with `approval_required`; use the prepared path above. It requires:

```json
{
  "repository_id": "repository-uuid",
  "commit_sha": "full-40-or-64-character-commit-sha",
  "command": "python train.py",
  "max_runtime_seconds": 3600,
  "idempotency_key": "agent-run-unique-key"
}
```

`environment_id` and `resource_profile_id` may be omitted to select approved project defaults. IDs must come from `get_project_options`. `secret_names` must remain empty until project Secret storage and low-privilege Runner injection are implemented.

The idempotency key is scoped to the Agent Token. Repeating the same key and request returns the original experiment. Reusing the key with different arguments fails and never creates another reservation.

On a paid backend, a prepared submission reserves conservatively:

```text
ceil(price_to_milli * gpu_count * (max_runtime_seconds + timeout_extension_seconds + termination_grace_seconds + 600 + 30) / 3600)
```

Money values are milli-CNY. Submission fails when the reservation exceeds either the per-experiment cap or remaining monthly capacity.

## Execution boundary

Submission remains durable while dispatch is disabled. With `GEMCP_SCHEDULER_ENABLED=false`, `prepare_experiment` includes a scheduler warning but the proposal remains eligible. After exact-digest confirmation, whether submitted by the Agent or confirmed in the Owner console, both prepared and Advanced paths persist the Experiment as `queued` and create no compute resource. Set `GEMCP_SCHEDULER_ENABLED=true` and restart Gemcp to begin FIFO dispatch, then confirm a current scheduler heartbeat and the selected backend's readiness. Existing Attempts are still reconciled and settled while new dispatch is off.

`cancel_experiment` immediately releases a queued reservation. For provisioning or active work, it records a durable stop request for the scheduler and independent Watchdog. Agents cannot select arbitrary Provider resources, retrieve Runner credentials, or operate raw machines.

## Rotation and incident response

1. Issue a replacement Token with the intended scopes and expiry.
2. Update the client's secret store and verify `get_project_options`.
3. Revoke the old Token from the Agents page.
4. Confirm the old client receives `401 Unauthorized`.
5. Review Agent Token prefixes and `last_used_at` for unexpected use.

Revocation does not abandon already-created experiments. The control plane and Watchdog retain lifecycle ownership.

Read [Execution and shutdown enforcement](execution.md) before enabling scheduling.
