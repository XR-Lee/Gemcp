package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type Project struct{ ent.Schema }

func (Project) Mixin() []ent.Mixin { return []ent.Mixin{RecordMixin{}} }

func (Project) Fields() []ent.Field {
	return []ent.Field{
		field.Int("tenant_id").Immutable(),
		field.String("name").NotEmpty().MaxLen(120),
		field.String("slug").NotEmpty().MaxLen(80),
		field.Enum("status").Values("active", "paused", "archived").Default("active"),
		field.Int64("monthly_budget_milli").NonNegative(),
		field.Int64("max_experiment_milli").NonNegative(),
		field.Int("max_concurrency").Positive().Default(1),
		field.Int("max_runtime_seconds").Positive().Default(86400),
		field.Int("timeout_extension_seconds").NonNegative().Default(3600),
		field.Int("termination_grace_seconds").NonNegative().Default(60),
		field.String("timezone").Default("Asia/Shanghai").MaxLen(64),
		// Paid backends need an Owner approval in either mode. owner_required
		// extends the same rule to unmetered backends.
		field.Enum("approval_mode").Values("agent_relay", "owner_required").Default("agent_relay"),
	}
}

func (Project) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("tenant", Tenant.Type).Ref("projects").Field("tenant_id").Unique().Required().Immutable(),
		edge.To("environments", Environment.Type),
		edge.To("resource_profiles", ResourceProfile.Type),
		edge.To("repositories", Repository.Type),
		edge.To("agent_tokens", AgentToken.Type),
		edge.To("agent_enrollments", AgentEnrollment.Type),
		edge.To("experiments", Experiment.Type),
		edge.To("attempts", Attempt.Type),
		edge.To("provider_resources", ProviderResource.Type),
		edge.To("budget_entries", BudgetEntry.Type),
		edge.To("node_access", NodeProjectAccess.Type),
		edge.To("node_assignments", NodeAssignment.Type),
		edge.To("cloud_ssh_access", CloudSSHProjectAccess.Type),
		edge.To("cloud_ssh_assignments", CloudSSHAssignment.Type),
		edge.To("diagnostic_runs", DiagnosticRun.Type),
		edge.To("image_bakes", ImageBake.Type),
		edge.To("experiment_proposals", ExperimentProposal.Type),
		edge.To("workspace_datasets", WorkspaceDataset.Type),
		edge.To("dataset_bindings", DatasetBinding.Type),
		edge.To("project_workloads", ProjectWorkload.Type),
		edge.To("studies", Study.Type),
		edge.To("iteration_plans", IterationPlan.Type),
		edge.To("research_nodes", ResearchNode.Type),
		edge.To("research_edges", ResearchEdge.Type),
		edge.To("experiment_catalog_rows", ExperimentCatalogRow.Type),
	}
}

func (Project) Indexes() []ent.Index {
	return []ent.Index{index.Fields("tenant_id", "slug").Unique()}
}
