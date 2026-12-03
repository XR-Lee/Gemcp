# Gemcp AutoDL training edition — Agent guide

This process is the `autodl-train` edition. It schedules AutoDL Private Cloud and Public Elastic training jobs. It does not serve the research Graph, Study tools, or evidence write-back. Local CPU, Cloud SSH, and self-hosted nodes are disabled and are not a fallback.

## Non-negotiable rules

- Call `get_project_options` and `get_project_cost` before preparing paid work.
- `prepare_experiment` is zero-cost. It returns an immutable proposal and a confirmation digest that includes the repository, full commit, argv or workload, AutoDL backend, and worst-case reservation.
- Show that exact digest to the Owner. Never call `submit_prepared_experiment` until the Owner explicitly confirms that digest. A `submit` scope is a technical capability, not financial approval.
- Do not invent a Graph origin. Omit `from_node_id`. This edition does not record a hypothesis, run, or result node.
- Do not register Cloud SSH, a local CPU host, or a self-hosted workspace dataset. Dataset bindings and environments are AutoDL Private Cloud or Public Elastic only.
- Poll `get_experiment` for state, `log_tail`, and `metrics.json`. Use `list_artifacts` and `read_artifact` for registered output names. Do not infer metrics from logs, and do not SSH or fetch remote files.
- Stop a job with `cancel_experiment`. Queued work releases its reservation. The Owner can also stop a managed deployment.
- Identical `submit_prepared_experiment` retries of the same confirmed digest return the same job. Do not prepare a second proposal to retry a submit that already succeeded.
- Never put Provider tokens, Agent Tokens, or other secrets into tool arguments, logs, or research text. This edition has no research text fields.

## Required workflow

1. Register the GitHub repository (`register_repository`, then `verify_repository` when a private repository needs a deploy key or a write-only HTTPS token). Public repositories activate over anonymous HTTPS.
2. Register an AutoDL image with `register_environment` and a dataset root under `/root/autodl-fs/` with `register_dataset_binding` when the job needs them.
3. `prepare_experiment` with argv, a named workload, or `runtime_preset=provision` for a Gemcp-owned dataset fetch. `runtime_preset=train` is the long training preset, still inside the Project runtime cap.
4. Wait for explicit human approval of the confirmation digest.
5. `submit_prepared_experiment` once, then watch `get_experiment` until the job is terminal.
6. Read artifacts by registered filename. The training outcome stays on the Experiment. It is not written onto a Graph.

Multi-GPU placement is the confirmed resource profile `gpu_num` on one AutoDL container. This edition does not change replica count after launch. Retry of a failed infrastructure attempt stays inside the control plane's existing attempt cap. Replacing a running machine or scaling the replica count is not a tool.

`submit_experiment` remains the advanced shell path. It still reserves budget and still rejects any backend other than AutoDL Private Cloud or Public Elastic. It still needs a repository, environment, and resource profile that already exist.

## Flex training

If `tools/list` includes `run_flex_training`, the Owner enabled flex mode. Call it with the GitHub URL, argv, image UUID, GPU name, Public Elastic region, and an idempotency key. An optional `dataset_root` must be under `/root/autodl-fs/`. Do not register the repository, image, GPU profile, or dataset first, and do not create a Study.

When the result says `submitted: true`, the Owner's standing lease covered that worst-case reservation. Budget was still reserved. When it returns a proposal and a reason such as `no_lease`, `per_run_cap`, `period_cap`, `image_not_allowed`, or `gpu_not_allowed`, do not spend: show the confirmation digest and wait for the Owner. A private repository returns a deploy public key and does not start. Reuse the same idempotency key to retry a submitted run.
