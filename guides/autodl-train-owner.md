# Gemcp AutoDL training edition — Owner guide

Set `GEMCP_EDITION=autodl-train` and restart `gemcp serve` and `gemcp watchdog`. Unset, or `GEMCP_EDITION=full`, is the research control plane. The same binary serves either edition. Secrets, the master key, and the audit log are unchanged.

## Owner onboarding checklist

- Create the Owner, then the AutoDL Provider account (Private Cloud at `https://private.autodl.com`, or Public Elastic at `https://api.autodl.com`). The token stays encrypted in PostgreSQL.
- Create a Project budget. The monthly budget is also the per-run ceiling. `get_project_cost` is what an Agent sees. An internal credit changes Gemcp scheduling capacity; it is not an AutoDL payment.
- Issue an Agent Token or a one-time setup link. The Agent prepares a job. You confirm the exact digest before any budget is reserved.
- AutoDL dispatch still needs `GEMCP_SCHEDULER_ENABLED=true` and a credential-free HTTPS `GEMCP_PUBLIC_URL` so the Runner can call back. Loopback HTTP can boot the process; it cannot create an AutoDL deployment.
- Leave `GEMCP_SELF_HOSTED_ENABLED`, `GEMCP_SSH_CLOUD_ENABLED`, and `GEMCP_LOCAL_PROCESS_ENABLED` unset. This edition forces those backends off even if a copied environment file turns them on.

## What you confirm

The spend gate is unchanged: every prepared proposal requires per-experiment Owner confirmation of the exact digest, covering repository, full commit, command, AutoDL backend, GPU count, and worst-case milli-CNY reservation.

Optional flex mode is the one standing authorization. Set `GEMCP_AUTODL_FLEX=true` as well as `GEMCP_EDITION=autodl-train`, then restart. On an Agent Token, the Agents page **Lease** button calls the existing `PUT /api/v1/projects/{project}/agent-tokens/{token}/flex-lease`. It stores per-run and period milli-CNY caps, a worst-case milli-CNY per GPU-hour, allowed GPU names, allowed image UUIDs, optional allowed Public Elastic regions, and an expiry. Those caps cannot exceed the Project per-run cap or monthly budget. There is no second authorization model. The Agent cannot set or clear the lease, and cannot lower `price_to_milli`.

A `run_flex_training` call inside the lease is confirmed by the server and still reserves budget. Anything outside the lease is returned as a proposal and still needs the exact digest. **Clear lease** calls `DELETE` on the same path. With no lease, flex still records the rows and never spends. `GEMCP_AUTODL_FLEX` is rejected on the full edition.

Allowed regions are optional. If you list them, and the Agent names an allowlisted region that has no stock, the server may place another allowlisted region that has stock. The actual region is written into the confirmation summary and the `flex.auto_confirmed` audit. It does not silently change region, and it does not fall back to Private Cloud, Cloud SSH, or a self-hosted node. If no allowlisted region has stock, the Agent gets `no_stock` and a stock snapshot. Nothing is spent.

`replace_flex_training` replaces a failed, preempted, or out-of-stock Public Elastic job inside the same lease: same repository, commit, argv, and image. It cannot expand `replica_num`, and `gpu_num` cannot exceed the lease maximum or the original count. It is not a way to replace a live machine or to scale a running deployment. Notifications remain Owner SMTP. The Agent pulls status with `get_experiment`; Gemcp does not push job events to the Agent.

The console home is Training jobs, not the research Graph. Provider, budget, Agents, diagnostics, and alerts stay in the Lab. Research, Nodes, and image bake are not in this edition.

## What this edition does not do

- It does not write a Study, hypothesis, run, or result, and it does not export a research plan.
- It does not launch local CPU, Cloud SSH, or a self-hosted `gemcp-node`. Those routes answer as disabled.
- It does not scale a running deployment's replica count or replace a live machine. A job is one AutoDL container whose GPU count was fixed in the confirmed profile. Failed infrastructure attempts retry inside `GEMCP_MAX_ATTEMPTS`. `replace_flex_training` is only for a failed, preempted, or out-of-stock job, and it still goes through the lease. Stop a job from the Experiment or with emergency stop.
- It does not call AutoDL during startup. Configuring the Provider stores the token; creating a deployment happens only after a confirmed submit and only when the scheduler is on.

Switching this database back to `GEMCP_EDITION=full` shows any Studies that were recorded earlier. This edition does not delete them.
