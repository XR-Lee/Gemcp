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

Optional flex mode is the one standing authorization. Set `GEMCP_AUTODL_FLEX=true` as well as `GEMCP_EDITION=autodl-train`, then restart. On an Agent Token, `PUT /api/v1/projects/{project}/agent-tokens/{token}/flex-lease` stores per-run and period milli-CNY caps, a worst-case milli-CNY per GPU-hour, allowed GPU names, allowed image UUIDs, and an expiry. Those caps cannot exceed the Project per-run cap or monthly budget. A `run_flex_training` call inside the lease is confirmed by the server and still reserves budget. Anything outside the lease is returned as a proposal and still needs the exact digest. Delete the lease to turn auto-confirm off. `GEMCP_AUTODL_FLEX` is rejected on the full edition.

The console home is Training jobs, not the research Graph. Provider, budget, Agents, diagnostics, and alerts stay in the Lab. Research, Nodes, and image bake are not in this edition.

## What this edition does not do

- It does not write a Study, hypothesis, run, or result, and it does not export a research plan.
- It does not launch local CPU, Cloud SSH, or a self-hosted `gemcp-node`. Those routes answer as disabled.
- It does not scale a running deployment's replica count or replace a live machine. A job is one AutoDL container whose GPU count was fixed in the confirmed profile. Failed infrastructure attempts retry inside `GEMCP_MAX_ATTEMPTS`. Stop a job from the Experiment or with emergency stop.
- It does not call AutoDL during startup. Configuring the Provider stores the token; creating a deployment happens only after a confirmed submit and only when the scheduler is on.

Switching this database back to `GEMCP_EDITION=full` shows any Studies that were recorded earlier. This edition does not delete them.
