package experiment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/XR-Lee/Gemcp/ent"
	entattempt "github.com/XR-Lee/Gemcp/ent/attempt"
	"github.com/XR-Lee/Gemcp/ent/auditevent"
	"github.com/XR-Lee/Gemcp/ent/budgetentry"
	"github.com/XR-Lee/Gemcp/ent/cloudsshassignment"
	"github.com/XR-Lee/Gemcp/ent/cloudsshnode"
	"github.com/XR-Lee/Gemcp/ent/cloudsshprojectaccess"
	"github.com/XR-Lee/Gemcp/ent/datasetbinding"
	"github.com/XR-Lee/Gemcp/ent/environment"
	entexperiment "github.com/XR-Lee/Gemcp/ent/experiment"
	"github.com/XR-Lee/Gemcp/ent/nodeassignment"
	"github.com/XR-Lee/Gemcp/ent/nodeprojectaccess"
	"github.com/XR-Lee/Gemcp/ent/providerresource"
	"github.com/XR-Lee/Gemcp/ent/repository"
	"github.com/XR-Lee/Gemcp/ent/researchedge"
	"github.com/XR-Lee/Gemcp/ent/researchnode"
	"github.com/XR-Lee/Gemcp/ent/resourceprofile"
	"github.com/XR-Lee/Gemcp/ent/selfhostednode"
	"github.com/XR-Lee/Gemcp/ent/study"
	"github.com/XR-Lee/Gemcp/ent/workspacedataset"
	"github.com/XR-Lee/Gemcp/internal/agentauth"
	"github.com/XR-Lee/Gemcp/internal/workspacecatalog"
	"github.com/google/uuid"
)

var validStates = map[string]struct{}{
	"queued": {}, "provisioning": {}, "running": {}, "cancelling": {}, "collecting": {},
	"succeeded": {}, "failed": {}, "cancelled": {}, "timed_out": {}, "budget_stopped": {}, "provider_error": {},
}

var terminalStates = map[string]struct{}{
	"succeeded": {}, "failed": {}, "cancelled": {}, "timed_out": {}, "budget_stopped": {}, "provider_error": {},
}

func (s *Service) Get(ctx context.Context, principal agentauth.Principal, experimentID string) (View, error) {
	var view View
	if !principal.HasScope("read") {
		return view, ErrForbidden
	}
	record, err := s.getRecord(ctx, principal.ProjectID, experimentID)
	if err != nil {
		return view, err
	}
	view = makeView(record)
	view.BudgetFinalizedAt = record.BudgetFinalizedAt
	if err := s.enrichRunnerStatus(ctx, record, &view); err != nil {
		return View{}, err
	}
	if err := s.enrichExecutionObservation(ctx, record, &view); err != nil {
		return View{}, err
	}
	listed, err := s.artifactView(ctx, record)
	if err != nil {
		return View{}, err
	}
	view.Artifacts = listed.Artifacts
	view.ArtifactManifest = listed.Manifest
	view.DatasetBindings = datasetBindingsFromSnapshot(record.EnvironmentSnapshot)
	views := []View{view}
	if err := s.attachGraphState(ctx, principal.ProjectID, []*ent.Experiment{record}, views); err != nil {
		return View{}, err
	}
	if err := s.attachClosableRun(ctx, record, &views[0]); err != nil {
		return View{}, err
	}
	stopReason := ""
	if views[0].BackendObservation != nil {
		stopReason = views[0].BackendObservation.StopReason
	}
	applyAttention(&views[0], stopReason)
	views[0].FlexNotice = flexNotice(views[0], stopReason)
	views[0].Assessment = assessExperiment(views[0])
	return views[0], nil
}

func (s *Service) attachClosableRun(ctx context.Context, record *ent.Experiment, view *View) error {
	if view == nil || !view.GraphLinked {
		return nil
	}
	if _, terminal := terminalStates[record.State]; !terminal {
		return nil
	}
	node, err := s.client.ResearchNode.Query().Where(
		researchnode.ExperimentIDEQ(record.ID), researchnode.KindEQ(researchnode.KindRun),
	).First(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	produced, err := s.client.ResearchEdge.Query().Where(
		researchedge.FromNodeIDEQ(node.ID), researchedge.RelationEQ(researchedge.RelationProduced),
	).Exist(ctx)
	if err != nil {
		return err
	}
	view.ClosableRun = !produced
	return nil
}

func (s *Service) enrichRunnerStatus(ctx context.Context, experimentRecord *ent.Experiment, view *View) error {
	attemptRecord, err := s.client.Attempt.Query().Where(entattempt.ExperimentIDEQ(experimentRecord.ID)).
		Order(ent.Desc(entattempt.FieldNumber)).First(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	attemptID := attemptRecord.PublicID.String()
	sourceDownloads := attemptRecord.SourceDownloads
	view.RunnerAttemptID = &attemptID
	view.RunnerSourceDownloads = &sourceDownloads
	if attemptRecord.LastHeartbeatAt != nil {
		heartbeat := *attemptRecord.LastHeartbeatAt
		view.LastHeartbeatAt = &heartbeat
	}

	events, err := s.client.AuditEvent.Query().Where(
		auditevent.TenantIDEQ(experimentRecord.TenantID),
		auditevent.ActionEQ("runner.bootstrap_stage"),
		auditevent.TargetTypeEQ("experiment"),
		auditevent.TargetIDEQ(experimentRecord.PublicID.String()),
	).Order(ent.Desc(auditevent.FieldCreatedAt), ent.Desc(auditevent.FieldID)).Limit(64).All(ctx)
	if err != nil {
		return err
	}
	stages := make([]RunnerStageEvent, 0, len(events))
	for _, event := range events {
		if value, _ := event.Metadata["attempt_id"].(string); value != attemptID {
			continue
		}
		stage, ok := event.Metadata["stage"].(string)
		if !ok || stage == "" {
			continue
		}
		item := RunnerStageEvent{Stage: stage, At: event.CreatedAt}
		if errorType, ok := event.Metadata["error_type"].(string); ok && errorType != "" {
			item.ErrorType = errorType
		}
		stages = append(stages, item)
	}
	for i, j := 0, len(stages)-1; i < j; i, j = i+1, j-1 {
		stages[i], stages[j] = stages[j], stages[i]
	}
	if len(stages) > 16 {
		stages = append([]RunnerStageEvent(nil), stages[len(stages)-16:]...)
	}
	view.RunnerStages = stages
	if len(stages) > 0 {
		latest := stages[len(stages)-1]
		view.RunnerStage = &latest.Stage
		stageUpdatedAt := latest.At
		view.RunnerStageUpdatedAt = &stageUpdatedAt
		if latest.ErrorType != "" {
			view.RunnerErrorType = &latest.ErrorType
		}
	}
	return nil
}

func (s *Service) List(ctx context.Context, principal agentauth.Principal, input ListInput) (ListResult, error) {
	var result ListResult
	if !principal.HasScope("read") {
		return result, ErrForbidden
	}
	limit := input.Limit
	if limit == 0 {
		limit = 25
	}
	if limit < 1 || limit > 100 {
		return result, &ValidationError{Message: "limit must be between 1 and 100"}
	}
	states := make([]string, 0, len(input.States))
	for _, value := range input.States {
		state := strings.TrimSpace(value)
		if _, ok := validStates[state]; !ok {
			return result, &ValidationError{Message: fmt.Sprintf("unsupported experiment state %q", state)}
		}
		states = append(states, state)
	}
	query := s.client.Experiment.Query().Where(entexperiment.ProjectIDEQ(principal.ProjectID))
	if len(states) > 0 {
		query.Where(entexperiment.StateIn(states...))
	}
	records, err := query.Order(ent.Desc(entexperiment.FieldCreatedAt)).Limit(limit).All(ctx)
	if err != nil {
		return result, err
	}
	result.Experiments = make([]View, 0, len(records))
	for _, record := range records {
		result.Experiments = append(result.Experiments, makeView(record))
	}
	if err := s.attachListAttention(ctx, records, result.Experiments); err != nil {
		return ListResult{}, err
	}
	if err := s.attachGraphState(ctx, principal.ProjectID, records, result.Experiments); err != nil {
		return ListResult{}, err
	}
	return result, nil
}

func (s *Service) attachListAttention(ctx context.Context, records []*ent.Experiment, views []View) error {
	if len(records) == 0 {
		return nil
	}
	ids := make([]int, 0, len(records))
	index := map[int]int{}
	for i, record := range records {
		ids = append(ids, record.ID)
		index[record.ID] = i
	}
	resources, err := s.client.ProviderResource.Query().Where(providerresource.ExperimentIDIn(ids...)).All(ctx)
	if err != nil {
		return err
	}
	stopByExperiment := map[int]string{}
	for _, resource := range resources {
		if resource.StopReason == nil || strings.TrimSpace(*resource.StopReason) == "" {
			continue
		}
		stopByExperiment[resource.ExperimentID] = strings.TrimSpace(*resource.StopReason)
	}
	for i := range views {
		applyAttention(&views[i], stopByExperiment[records[i].ID])
		views[i].FlexNotice = nil
	}
	return nil
}

func (s *Service) attachGraphState(ctx context.Context, projectID int, records []*ent.Experiment, views []View) error {
	if len(records) == 0 {
		return nil
	}
	hasStudy, err := s.client.Study.Query().Where(study.ProjectIDEQ(projectID), study.StatusEQ(study.StatusActive)).Exist(ctx)
	if err != nil {
		return err
	}
	ids := make([]int, 0, len(records))
	for _, record := range records {
		ids = append(ids, record.ID)
	}
	nodes, err := s.client.ResearchNode.Query().Where(researchnode.ExperimentIDIn(ids...)).WithStudy().All(ctx)
	if err != nil {
		return err
	}
	linked := map[int]bool{}
	studyByExperiment := map[int]string{}
	for _, node := range nodes {
		if node.ExperimentID == nil {
			continue
		}
		linked[*node.ExperimentID] = true
		if node.Kind != researchnode.KindRun {
			continue
		}
		if studyRecord, studyErr := node.Edges.StudyOrErr(); studyErr == nil && studyRecord != nil {
			studyByExperiment[*node.ExperimentID] = studyRecord.PublicID.String()
		}
	}
	for index, record := range records {
		views[index].GraphLinked = linked[record.ID]
		views[index].Orphaned = hasStudy && !views[index].GraphLinked
		if studyID := studyByExperiment[record.ID]; studyID != "" {
			views[index].StudyID = studyID
		}
	}
	return nil
}

func (s *Service) Cancel(ctx context.Context, principal agentauth.Principal, experimentID string) (View, error) {
	var view View
	if !principal.HasScope("cancel") {
		return view, ErrForbidden
	}
	publicID, err := uuid.Parse(strings.TrimSpace(experimentID))
	if err != nil {
		return view, ErrNotFound
	}
	for attempt := 0; attempt < 3; attempt++ {
		view, err = s.cancelOnce(ctx, principal, publicID, "agent_token", principal.TokenPublicID)
		if err == nil {
			return view, nil
		}
		if !isRetryableTransaction(err) && !errors.Is(err, errStateChanged) {
			return View{}, err
		}
	}
	return View{}, err
}

var errStateChanged = errors.New("experiment state changed concurrently")

func (s *Service) cancelOnce(ctx context.Context, principal agentauth.Principal, publicID uuid.UUID, actorType auditevent.ActorType, actorID string) (View, error) {
	var view View
	tx, err := s.client.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return view, err
	}
	defer tx.Rollback()
	record, err := tx.Experiment.Query().Where(
		entexperiment.PublicIDEQ(publicID), entexperiment.ProjectIDEQ(principal.ProjectID),
	).Only(ctx)
	if ent.IsNotFound(err) {
		return view, ErrNotFound
	}
	if err != nil {
		return view, err
	}
	if _, terminal := terminalStates[record.State]; terminal {
		return makeView(record), nil
	}
	if record.DesiredState == "cancelled" {
		now := s.now().UTC()
		if _, err := tx.ProviderResource.Update().Where(
			providerresource.ExperimentIDEQ(record.ID), providerresource.OwnedEQ(true),
			providerresource.StateIn(
				providerresource.StateCreating, providerresource.StateActive, providerresource.StateStopping,
				providerresource.StateStopped, providerresource.StateDeleting,
			), providerresource.StopRequestedAtIsNil(),
		).SetStopRequestedAt(now).SetStopReason("cancelled").Save(ctx); err != nil {
			return view, err
		}
		if err := tx.Commit(); err != nil {
			return view, err
		}
		return makeView(record), nil
	}
	now := s.now().UTC()
	if record.State == "queued" {
		updated, err := tx.Experiment.Update().Where(
			entexperiment.IDEQ(record.ID), entexperiment.StateEQ("queued"),
		).SetState("cancelled").SetDesiredState("cancelled").SetCancelRequestedAt(now).SetFinishedAt(now).SetBudgetFinalizedAt(now).Save(ctx)
		if err != nil {
			return view, err
		}
		if updated != 1 {
			return view, errStateChanged
		}
		reservation, err := tx.BudgetEntry.Query().Where(
			budgetentry.ExperimentIDEQ(record.ID), budgetentry.KindEQ("reservation"),
		).Order(ent.Desc(budgetentry.FieldID)).First(ctx)
		if err != nil {
			return view, err
		}
		if _, err := tx.BudgetEntry.Create().
			SetTenantID(principal.TenantID).
			SetProjectID(principal.ProjectID).
			SetExperimentID(record.ID).
			SetPeriod(reservation.Period).
			SetKind("release").
			SetAmountMilli(-record.ReservedCostMilli).
			SetDescription("queued experiment cancellation release").
			Save(ctx); err != nil {
			return view, err
		}
	} else {
		updated, err := tx.Experiment.Update().Where(
			entexperiment.IDEQ(record.ID), entexperiment.StateEQ(record.State),
		).SetDesiredState("cancelled").SetState("cancelling").SetCancelRequestedAt(now).Save(ctx)
		if err != nil {
			return view, err
		}
		if updated != 1 {
			return view, errStateChanged
		}
		if _, err := tx.ProviderResource.Update().Where(
			providerresource.ExperimentIDEQ(record.ID), providerresource.OwnedEQ(true),
			providerresource.StateIn(
				providerresource.StateCreating, providerresource.StateActive, providerresource.StateStopping,
				providerresource.StateStopped, providerresource.StateDeleting,
			), providerresource.StopRequestedAtIsNil(),
		).SetStopRequestedAt(now).SetStopReason("cancelled").Save(ctx); err != nil {
			return view, err
		}
	}
	if _, err := tx.AuditEvent.Create().
		SetTenantID(principal.TenantID).
		SetActorType(actorType).
		SetActorID(actorID).
		SetAction("experiment.cancel_requested").
		SetTargetType("experiment").
		SetTargetID(publicID.String()).
		SetMetadata(map[string]any{"previous_state": record.State}).
		Save(ctx); err != nil {
		return view, err
	}
	if err := tx.Commit(); err != nil {
		return view, err
	}
	updatedRecord, err := s.getRecord(ctx, principal.ProjectID, publicID.String())
	if err != nil {
		return view, err
	}
	return makeView(updatedRecord), nil
}

func (s *Service) Options(ctx context.Context, principal agentauth.Principal) (ProjectOptions, error) {
	if !principal.HasScope("read") {
		return ProjectOptions{}, ErrForbidden
	}
	return s.projectOptions(ctx, principal, true)
}

func (s *Service) projectOptions(ctx context.Context, principal agentauth.Principal, ensureSSHCloud bool) (ProjectOptions, error) {
	var result ProjectOptions
	projectRecord, err := s.client.Project.Get(ctx, principal.ProjectID)
	if ent.IsNotFound(err) || (err == nil && projectRecord.Status == "archived") {
		return result, ErrProjectPaused
	}
	if err != nil {
		return result, err
	}
	repositories, err := s.client.Repository.Query().Where(
		repository.ProjectIDEQ(principal.ProjectID), repository.StatusEQ("active"),
	).Order(ent.Asc(repository.FieldName)).All(ctx)
	if err != nil {
		return result, err
	}
	environments, err := s.client.Environment.Query().Where(
		environment.ProjectIDEQ(principal.ProjectID), environment.StatusEQ("approved"),
	).Order(ent.Desc(environment.FieldIsDefault), ent.Asc(environment.FieldName)).All(ctx)
	if err != nil {
		return result, err
	}
	profiles, err := s.client.ResourceProfile.Query().Where(
		resourceprofile.ProjectIDEQ(principal.ProjectID), resourceprofile.StatusEQ("active"),
	).Order(ent.Desc(resourceprofile.FieldIsDefault), ent.Asc(resourceprofile.FieldName)).All(ctx)
	if err != nil {
		return result, err
	}
	datasets, err := s.client.WorkspaceDataset.Query().Where(
		workspacedataset.ProjectIDEQ(principal.ProjectID), workspacedataset.StatusEQ(workspacedataset.StatusActive),
	).WithNode().Order(ent.Asc(workspacedataset.FieldName)).All(ctx)
	if err != nil {
		return result, err
	}
	bindings, err := s.client.DatasetBinding.Query().Where(
		datasetbinding.ProjectIDEQ(principal.ProjectID),
	).Order(ent.Asc(datasetbinding.FieldBackend), ent.Asc(datasetbinding.FieldName)).All(ctx)
	if err != nil {
		return result, err
	}
	result.Project = ProjectPolicy{
		ID: projectRecord.PublicID.String(), Name: projectRecord.Name, MonthlyBudgetMilli: projectRecord.MonthlyBudgetMilli,
		MaxExperimentMilli: projectRecord.MaxExperimentMilli, MaxConcurrency: projectRecord.MaxConcurrency,
		MaxRuntimeSeconds: projectRecord.MaxRuntimeSeconds, TimeoutExtensionSeconds: projectRecord.TimeoutExtensionSeconds,
		TerminationGraceSeconds: projectRecord.TerminationGraceSeconds, Timezone: projectRecord.Timezone,
	}
	result.Repositories = make([]RepositoryOption, 0, len(repositories))
	for _, record := range repositories {
		result.Repositories = append(result.Repositories, RepositoryOption{
			ID: record.PublicID.String(), Name: record.Name, SSHURL: record.SSHURL, DefaultBranch: record.DefaultBranch,
		})
	}
	result.Environments = make([]EnvironmentOption, 0, len(environments))
	for _, record := range environments {
		result.Environments = append(result.Environments, EnvironmentOption{
			ID: record.PublicID.String(), Name: record.Name, Backend: string(record.Backend), ImageUUID: record.ImageUUID, IsDefault: record.IsDefault,
		})
	}
	result.ResourceProfiles = make([]ResourceProfileOption, 0, len(profiles))
	for _, record := range profiles {
		result.ResourceProfiles = append(result.ResourceProfiles, ResourceProfileOption{
			ID: record.PublicID.String(), Name: record.Name, Backend: string(record.Backend), Region: record.Region, GPUNames: record.GpuNames,
			GPUNum: record.GpuNum, PriceFromMilli: record.PriceFromMilli, PriceToMilli: record.PriceToMilli,
			ReuseContainer: record.ReuseContainer, IsDefault: record.IsDefault,
		})
	}
	result.DatasetBindings = make([]DatasetBindingOption, 0, len(bindings))
	for _, record := range bindings {
		result.DatasetBindings = append(result.DatasetBindings, DatasetBindingOption{
			ID: record.PublicID.String(), Name: record.Name, Backend: string(record.Backend),
			CanonicalRoot: record.CanonicalRoot, EnvironmentVariable: record.EnvironmentVariable,
			RequiredMarkers: append([]string(nil), record.RequiredMarkers...), Sources: datasetBindingSources(record),
			Status: string(record.Status),
		})
	}
	result.WorkspaceDatasets = make([]WorkspaceDatasetOption, 0, len(datasets))
	datasetsByNode := map[int]bool{}
	for _, record := range datasets {
		node, edgeErr := record.Edges.NodeOrErr()
		if edgeErr != nil {
			return result, edgeErr
		}
		datasetsByNode[node.ID] = true
		result.WorkspaceDatasets = append(result.WorkspaceDatasets, WorkspaceDatasetOption{
			ID: record.PublicID.String(), NodeID: node.PublicID.String(), NodeLabel: node.Label, Name: record.Name,
			RelativePath: record.RelativePath, ContainerPath: workspacecatalog.ContainerPath(record.RelativePath),
			EnvironmentVariable: record.EnvironmentVariable,
		})
	}
	nodes, err := s.client.SelfHostedNode.Query().Where(
		selfhostednode.TenantIDEQ(principal.TenantID),
		selfhostednode.HasProjectAccessWith(
			nodeprojectaccess.ProjectIDEQ(principal.ProjectID),
			nodeprojectaccess.StatusEQ(nodeprojectaccess.StatusActive),
		),
	).Order(ent.Asc(selfhostednode.FieldLabel), ent.Asc(selfhostednode.FieldID)).All(ctx)
	if err != nil {
		return result, err
	}
	busyNodes := map[int]bool{}
	accessByNode := map[int]*ent.NodeProjectAccess{}
	if len(nodes) > 0 {
		nodeIDs := make([]int, 0, len(nodes))
		for _, node := range nodes {
			nodeIDs = append(nodeIDs, node.ID)
		}
		assignments, err := s.client.NodeAssignment.Query().Where(
			nodeassignment.NodeIDIn(nodeIDs...),
			nodeassignment.StateIn(nodeassignment.StateStarting, nodeassignment.StateRunning, nodeassignment.StateStopping, nodeassignment.StateCollecting),
		).All(ctx)
		if err != nil {
			return result, err
		}
		for _, assignment := range assignments {
			busyNodes[assignment.NodeID] = true
		}
		accesses, err := s.client.NodeProjectAccess.Query().Where(
			nodeprojectaccess.ProjectIDEQ(principal.ProjectID), nodeprojectaccess.NodeIDIn(nodeIDs...), nodeprojectaccess.StatusEQ(nodeprojectaccess.StatusActive),
		).All(ctx)
		if err != nil {
			return result, err
		}
		for _, access := range accesses {
			accessByNode[access.NodeID] = access
		}
	}
	result.SelfHostedNodes = make([]SelfHostedNodeOption, 0, len(nodes))
	staleBefore := s.now().UTC().Add(-s.proposalConfig.NodeStaleAfter)
	for _, node := range nodes {
		access := accessByNode[node.ID]
		gpus := selfHostedOptionGPUs(node.Capabilities)
		executionModes := selfHostedOptionExecutionModes(node.Capabilities)
		workspaceCapable := proposalNodeSupportsWorkspace(node.Capabilities)
		datasetCapable := proposalNodeSupportsDatasets(node.Capabilities)
		runtimeConfigured := selfHostedOptionRuntimeConfigured(gpus, environments, profiles)
		workspaceEnabled := access != nil && access.ExecutionPolicy == nodeprojectaccess.ExecutionPolicyTrustedWorkspace
		blockers := selfHostedOptionBlockers(node, executionModes, runtimeConfigured, workspaceEnabled, workspaceCapable, datasetsByNode[node.ID], datasetCapable, busyNodes[node.ID], staleBefore)
		readiness := "ready"
		if len(blockers) > 0 {
			readiness = blockers[0]
		}
		result.SelfHostedNodes = append(result.SelfHostedNodes, SelfHostedNodeOption{
			ID: node.PublicID.String(), Label: node.Label, Status: string(node.Status), ObservedState: string(node.ObservedState),
			AgentVersion: node.AgentVersion, GPUs: gpus, ExecutionModes: executionModes, LastSeenAt: node.LastSeenAt,
			RuntimeConfigured: runtimeConfigured, Ready: len(blockers) == 0, Readiness: readiness, Blockers: blockers,
		})
		option := &result.SelfHostedNodes[len(result.SelfHostedNodes)-1]
		option.WorkspaceCapable = workspaceCapable
		option.DatasetCapable = datasetCapable
		option.ExecutionPolicy = "strict"
		if access != nil {
			option.ExecutionPolicy = string(access.ExecutionPolicy)
			if access.WorkspacePath != nil {
				option.WorkspacePath = *access.WorkspacePath
			}
			option.SuccessfulImages = append([]string(nil), access.SuccessfulImages...)
		}
	}
	if ensureSSHCloud && s.proposalConfig.SSHCloudEnabled && s.sshCloud != nil {
		_, _ = s.sshCloud.EnsureForProject(ctx, principal.TenantID, "agent:"+principal.TokenPublicID, principal.ProjectPublicID, "")
		if s.sshCloud.LocalProcessEnabled() && s.localCPUDataset != nil {
			_, _ = s.localCPUDataset.EnsureModelNet40Mini(ctx, principal.TenantID, "agent:"+principal.TokenPublicID, principal.ProjectPublicID)
		}
		if refreshed, refreshErr := s.client.Environment.Query().Where(
			environment.ProjectIDEQ(principal.ProjectID), environment.StatusEQ("approved"),
		).Order(ent.Desc(environment.FieldIsDefault), ent.Asc(environment.FieldName)).All(ctx); refreshErr == nil {
			environments = refreshed
			result.Environments = make([]EnvironmentOption, 0, len(environments))
			for _, record := range environments {
				result.Environments = append(result.Environments, EnvironmentOption{
					ID: record.PublicID.String(), Name: record.Name, Backend: string(record.Backend), ImageUUID: record.ImageUUID, IsDefault: record.IsDefault,
				})
			}
		}
		if refreshed, refreshErr := s.client.ResourceProfile.Query().Where(
			resourceprofile.ProjectIDEQ(principal.ProjectID), resourceprofile.StatusEQ("active"),
		).Order(ent.Desc(resourceprofile.FieldIsDefault), ent.Asc(resourceprofile.FieldName)).All(ctx); refreshErr == nil {
			profiles = refreshed
			result.ResourceProfiles = make([]ResourceProfileOption, 0, len(profiles))
			for _, record := range profiles {
				result.ResourceProfiles = append(result.ResourceProfiles, ResourceProfileOption{
					ID: record.PublicID.String(), Name: record.Name, Backend: string(record.Backend), Region: record.Region, GPUNames: record.GpuNames,
					GPUNum: record.GpuNum, PriceFromMilli: record.PriceFromMilli, PriceToMilli: record.PriceToMilli,
					ReuseContainer: record.ReuseContainer, IsDefault: record.IsDefault,
				})
			}
		}
		if refreshed, refreshErr := s.client.DatasetBinding.Query().Where(
			datasetbinding.ProjectIDEQ(principal.ProjectID),
		).Order(ent.Asc(datasetbinding.FieldBackend), ent.Asc(datasetbinding.FieldName)).All(ctx); refreshErr == nil {
			result.DatasetBindings = make([]DatasetBindingOption, 0, len(refreshed))
			for _, record := range refreshed {
				result.DatasetBindings = append(result.DatasetBindings, DatasetBindingOption{
					ID: record.PublicID.String(), Name: record.Name, Backend: string(record.Backend),
					CanonicalRoot: record.CanonicalRoot, EnvironmentVariable: record.EnvironmentVariable,
					RequiredMarkers: append([]string(nil), record.RequiredMarkers...), Sources: datasetBindingSources(record),
					Status: string(record.Status),
				})
			}
		}
	}
	if err := s.appendSSHCloudOptions(ctx, principal, environments, profiles, &result); err != nil {
		return result, err
	}
	result.DatasetSources = catalogSourceOptions()
	s.appendProviderImages(ctx, principal.TenantID, environments, profiles, &result)
	result.Onboarding = executionOnboarding(result, s.proposalConfig.SSHCloudEnabled)
	result.Readiness = projectOptionsReadiness(result)
	return result, nil
}

func (s *Service) appendSSHCloudOptions(ctx context.Context, principal agentauth.Principal, environments []*ent.Environment, profiles []*ent.ResourceProfile, result *ProjectOptions) error {
	result.SSHCloudNodes = []SSHCloudNodeOption{}
	if !s.proposalConfig.SSHCloudEnabled {
		return nil
	}
	nodes, err := s.client.CloudSSHNode.Query().Where(
		cloudsshnode.TenantIDEQ(principal.TenantID),
		cloudsshnode.StatusNEQ(cloudsshnode.StatusRevoked),
	).Order(ent.Asc(cloudsshnode.FieldLabel), ent.Asc(cloudsshnode.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	busyNodes := map[int]bool{}
	boundNodes := map[int]bool{}
	if len(nodes) > 0 {
		nodeIDs := make([]int, 0, len(nodes))
		for _, node := range nodes {
			nodeIDs = append(nodeIDs, node.ID)
		}
		assignments, err := s.client.CloudSSHAssignment.Query().Where(
			cloudsshassignment.NodeIDIn(nodeIDs...),
			cloudsshassignment.StateIn(cloudsshassignment.StateStarting, cloudsshassignment.StateRunning, cloudsshassignment.StateStopping, cloudsshassignment.StateCollecting),
		).All(ctx)
		if err != nil {
			return err
		}
		for _, assignment := range assignments {
			busyNodes[assignment.NodeID] = true
		}
		accesses, err := s.client.CloudSSHProjectAccess.Query().Where(
			cloudsshprojectaccess.ProjectIDEQ(principal.ProjectID),
			cloudsshprojectaccess.NodeIDIn(nodeIDs...),
			cloudsshprojectaccess.StatusEQ(cloudsshprojectaccess.StatusActive),
		).All(ctx)
		if err != nil {
			return err
		}
		for _, access := range accesses {
			boundNodes[access.NodeID] = true
		}
	}
	for _, node := range nodes {
		gpus := sshCloudOptionGPUs(node.Inventory)
		runtimeConfigured := sshCloudRuntimeConfigured(gpus, environments, profiles)
		blockers := sshCloudOptionBlockers(node, runtimeConfigured, busyNodes[node.ID])
		readiness := "ready"
		if len(blockers) > 0 {
			readiness = blockers[0]
		}
		result.SSHCloudNodes = append(result.SSHCloudNodes, SSHCloudNodeOption{
			ID: node.PublicID.String(), Label: node.Label, Status: string(node.Status), Experimental: true, Warning: sshCloudAgentWarning,
			Host: node.SSHHost, User: node.SSHUser, GPUs: gpus, RuntimeConfigured: runtimeConfigured,
			Ready: len(blockers) == 0, Readiness: readiness, Blockers: blockers, LastProbedAt: node.LastProbedAt,
			BoundToProject: boundNodes[node.ID],
		})
	}
	return nil
}

func sshCloudOptionGPUs(inventory map[string]any) []SelfHostedGPUOption {
	result := []SelfHostedGPUOption{}
	switch values := inventory["gpus"].(type) {
	case []any:
		for _, value := range values {
			gpu, ok := value.(map[string]any)
			if !ok {
				continue
			}
			name, _ := gpu["name"].(string)
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			result = append(result, SelfHostedGPUOption{Name: name, MemoryBytes: int64(snapshotInt(gpu, "memory_bytes"))})
		}
	}
	return result
}

func sshCloudRuntimeConfigured(gpus []SelfHostedGPUOption, environments []*ent.Environment, profiles []*ent.ResourceProfile) bool {
	_ = gpus
	approved := map[string]bool{}
	for _, record := range environments {
		if record.Backend == environment.BackendSSHCloud {
			approved[record.Name] = true
		}
	}
	for _, profile := range profiles {
		if profile.Backend == resourceprofile.BackendSSHCloud && approved[profile.Name] {
			return true
		}
	}
	return false
}

func sshCloudOptionBlockers(node *ent.CloudSSHNode, runtimeConfigured, busy bool) []string {
	result := make([]string, 0, 3)
	switch node.Status {
	case cloudsshnode.StatusHostKeyChanged:
		result = append(result, "host_key_changed")
	case cloudsshnode.StatusActive:
	default:
		result = append(result, "node_not_active")
	}
	if !runtimeConfigured {
		result = append(result, "runtime_configuration_required")
	}
	if busy {
		result = append(result, "node_busy")
	}
	return result
}

func selfHostedOptionGPUs(capabilities map[string]any) []SelfHostedGPUOption {
	values := proposalGPUValues(capabilities)
	result := make([]SelfHostedGPUOption, 0, len(values))
	for _, value := range values {
		gpu, ok := value.(map[string]any)
		if !ok {
			continue
		}
		name, _ := gpu["name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		var memoryBytes int64
		switch value := gpu["memory_bytes"].(type) {
		case float64:
			if value > 0 && value <= math.MaxInt64 {
				memoryBytes = int64(value)
			}
		case int64:
			memoryBytes = value
		case int:
			memoryBytes = int64(value)
		}
		result = append(result, SelfHostedGPUOption{Name: name, MemoryBytes: memoryBytes})
	}
	return result
}

func selfHostedOptionExecutionModes(capabilities map[string]any) []string {
	seen := map[string]bool{}
	var values []string
	switch raw := capabilities["execution_modes"].(type) {
	case []any:
		for _, value := range raw {
			if mode, ok := value.(string); ok {
				values = append(values, mode)
			}
		}
	case []string:
		values = append(values, raw...)
	}
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	sort.Strings(result)
	return result
}

func selfHostedOptionRuntimeConfigured(gpus []SelfHostedGPUOption, environments []*ent.Environment, profiles []*ent.ResourceProfile) bool {
	approvedEnvironments := map[string]bool{}
	for _, record := range environments {
		if record.Backend == environment.BackendSelfHosted {
			approvedEnvironments[record.Name] = true
		}
	}
	for _, profile := range profiles {
		if profile.Backend != resourceprofile.BackendSelfHosted || !approvedEnvironments[profile.Name] || profile.GpuNum != 1 {
			continue
		}
		for _, gpu := range gpus {
			for _, accepted := range profile.GpuNames {
				if strings.EqualFold(strings.TrimSpace(accepted), gpu.Name) {
					return true
				}
			}
		}
	}
	return false
}

func selfHostedOptionBlockers(node *ent.SelfHostedNode, executionModes []string, runtimeConfigured, workspaceEnabled, workspaceCapable, datasetsEnabled, datasetCapable, busy bool, staleBefore time.Time) []string {
	result := make([]string, 0, 5)
	if node.Status != selfhostednode.StatusActive {
		result = append(result, "node_not_active")
	}
	switch node.ObservedState {
	case selfhostednode.ObservedStateOnline:
	case selfhostednode.ObservedStateExternallyBusy:
		result = append(result, "gpu_busy")
	case selfhostednode.ObservedStateIncompatible:
		result = append(result, "node_incompatible")
	default:
		result = append(result, "node_not_online")
	}
	if node.LastSeenAt == nil || node.LastSeenAt.Before(staleBefore) {
		result = append(result, "node_stale")
	}
	if !slices.Contains(executionModes, "argv") {
		result = append(result, "argv_upgrade_required")
	}
	if workspaceEnabled && !workspaceCapable {
		result = append(result, "workspace_upgrade_required")
	}
	if datasetsEnabled && !datasetCapable {
		result = append(result, "dataset_upgrade_required")
	}
	if busy {
		result = append(result, "node_busy")
	}
	if !runtimeConfigured {
		result = append(result, "runtime_configuration_required")
	}
	return result
}

func (s *Service) Cost(ctx context.Context, principal agentauth.Principal) (CostView, error) {
	var result CostView
	if !principal.HasScope("read") {
		return result, ErrForbidden
	}
	projectRecord, err := s.client.Project.Get(ctx, principal.ProjectID)
	if ent.IsNotFound(err) {
		return result, ErrProjectPaused
	}
	if err != nil {
		return result, err
	}
	period, err := budgetPeriod(s.now().UTC(), projectRecord.Timezone)
	if err != nil {
		return result, err
	}
	entries, err := s.client.BudgetEntry.Query().Where(
		budgetentry.ProjectIDEQ(principal.ProjectID), budgetentry.PeriodEQ(period),
	).All(ctx)
	if err != nil {
		return result, err
	}
	result.Period = period
	result.MonthlyBudgetMilli = projectRecord.MonthlyBudgetMilli
	for _, entry := range entries {
		var next int64
		var ok bool
		switch entry.Kind {
		case "reservation", "release":
			next, ok = addInt64(result.ReservedMilli, entry.AmountMilli)
			result.ReservedMilli = next
		case "charge":
			next, ok = addInt64(result.ChargedMilli, entry.AmountMilli)
			result.ChargedMilli = next
		case "adjustment":
			next, ok = addInt64(result.AdjustmentsMilli, entry.AmountMilli)
			result.AdjustmentsMilli = next
		default:
			ok = true
		}
		if !ok {
			return CostView{}, fmt.Errorf("budget ledger overflow")
		}
	}
	committed, ok := addInt64(result.ReservedMilli, result.ChargedMilli)
	if !ok {
		return CostView{}, fmt.Errorf("budget ledger overflow")
	}
	committed, ok = addInt64(committed, result.AdjustmentsMilli)
	if !ok {
		return CostView{}, fmt.Errorf("budget ledger overflow")
	}
	result.CommittedMilli = committed
	available, ok := subtractInt64(projectRecord.MonthlyBudgetMilli, result.CommittedMilli)
	if !ok {
		return CostView{}, fmt.Errorf("budget ledger overflow")
	}
	result.AvailableMilli = available
	if result.AvailableMilli < 0 {
		result.AvailableMilli = 0
	}
	return result, nil
}

func (s *Service) getRecord(ctx context.Context, projectID int, value string) (*ent.Experiment, error) {
	publicID, err := uuid.Parse(strings.TrimSpace(value))
	if err != nil {
		return nil, ErrNotFound
	}
	record, err := s.client.Experiment.Query().Where(
		entexperiment.PublicIDEQ(publicID), entexperiment.ProjectIDEQ(projectID),
	).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	return record, err
}

func addInt64(left, right int64) (int64, bool) {
	if right > 0 && left > math.MaxInt64-right {
		return 0, false
	}
	if right < 0 && left < math.MinInt64-right {
		return 0, false
	}
	return left + right, true
}

func subtractInt64(left, right int64) (int64, bool) {
	if right > 0 && left < math.MinInt64+right {
		return 0, false
	}
	if right < 0 && left > math.MaxInt64+right {
		return 0, false
	}
	return left - right, true
}
