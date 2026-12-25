package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/XR-Lee/Gemcp/internal/experiment"
	"github.com/XR-Lee/Gemcp/internal/research"
	"github.com/gin-gonic/gin"
)

type ExperimentHandlers struct {
	service *experiment.Service
}

func NewExperimentHandlers(service *experiment.Service) *ExperimentHandlers {
	return &ExperimentHandlers{service: service}
}

func (h *ExperimentHandlers) List(c *gin.Context) {
	principal, ok := currentPrincipal(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required")
		return
	}
	limit := 25
	if value := strings.TrimSpace(c.Query("limit")); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil {
			writeError(c, http.StatusBadRequest, "INVALID_LIMIT", "limit must be an integer")
			return
		}
		limit = parsed
	}
	result, err := h.service.OwnerList(c.Request.Context(), principal.TenantID, c.Query("project_id"), experiment.ListInput{
		Limit: limit, States: c.QueryArray("state"),
	})
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result.Experiments})
}

func (h *ExperimentHandlers) Get(c *gin.Context) {
	principal, ok := currentPrincipal(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required")
		return
	}
	result, err := h.service.OwnerGet(c.Request.Context(), principal.TenantID, c.Query("project_id"), c.Param("id"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *ExperimentHandlers) Artifacts(c *gin.Context) {
	principal, ok := currentPrincipal(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required")
		return
	}
	result, err := h.service.OwnerArtifacts(c.Request.Context(), principal.TenantID, c.Query("project_id"), c.Param("id"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *ExperimentHandlers) ReadArtifact(c *gin.Context) {
	principal, ok := currentPrincipal(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required")
		return
	}
	result, err := h.service.OwnerReadArtifact(c.Request.Context(), principal.TenantID, c.Query("project_id"), c.Param("id"), c.Param("name"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *ExperimentHandlers) Attempts(c *gin.Context) {
	principal, ok := currentPrincipal(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required")
		return
	}
	result, err := h.service.OwnerAttempts(c.Request.Context(), principal.TenantID, c.Query("project_id"), c.Param("id"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *ExperimentHandlers) Cost(c *gin.Context) {
	principal, ok := currentPrincipal(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required")
		return
	}
	result, err := h.service.OwnerCost(c.Request.Context(), principal.TenantID, c.Param("id"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *ExperimentHandlers) AgentReadiness(c *gin.Context) {
	principal, ok := ownerPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.OwnerReadiness(c.Request.Context(), principal.TenantID, c.Param("id"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *ExperimentHandlers) RepositoryReadiness(c *gin.Context) {
	principal, ok := ownerPrincipal(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()
	result, err := h.service.OwnerRepositoryReadiness(ctx, principal.TenantID, c.Query("project_id"), c.Param("id"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *ExperimentHandlers) Prepare(c *gin.Context) {
	principal, ok := ownerPrincipal(c)
	if !ok {
		return
	}
	var input experiment.PrepareInput
	if err := c.ShouldBindJSON(&input); err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_EXPERIMENT_PREPARE", "prepared experiment input is invalid")
		return
	}
	result, err := h.service.OwnerPrepare(
		c.Request.Context(), principal.TenantID, principal.UserPublicID, c.Param("id"), input,
	)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

// ApproveProposal stores the Owner's approval of an exact digest without
// starting the Experiment. It is an Owner session route: Agent Tokens cannot
// call it, and MCP has no equivalent tool.
func (h *ExperimentHandlers) ApproveProposal(c *gin.Context) {
	principal, ok := ownerPrincipal(c)
	if !ok {
		return
	}
	var input experiment.OwnerSubmitPreparedInput
	if err := c.ShouldBindJSON(&input); err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_EXPERIMENT_CONFIRMATION", "confirmation_digest and confirmed are required")
		return
	}
	result, err := h.service.OwnerApproveProposal(
		c.Request.Context(), principal.TenantID, principal.UserPublicID, c.Param("id"), c.Param("proposalID"), input,
	)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *ExperimentHandlers) SubmitPrepared(c *gin.Context) {
	principal, ok := ownerPrincipal(c)
	if !ok {
		return
	}
	var input experiment.OwnerSubmitPreparedInput
	if err := c.ShouldBindJSON(&input); err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_EXPERIMENT_CONFIRMATION", "confirmation_digest and confirmed are required")
		return
	}
	result, err := h.service.OwnerSubmitPrepared(
		c.Request.Context(), principal.TenantID, principal.UserPublicID, c.Param("id"), c.Param("proposalID"), input,
	)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *ExperimentHandlers) ListWorkloads(c *gin.Context) {
	principal, ok := ownerPrincipal(c)
	if !ok {
		return
	}
	result, err := h.service.OwnerListWorkloads(c.Request.Context(), principal.TenantID, c.Param("id"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result.Workloads})
}

func (h *ExperimentHandlers) PreviewWorkload(c *gin.Context) {
	principal, ok := ownerPrincipal(c)
	if !ok {
		return
	}
	var input experiment.SaveWorkloadInput
	if err := c.ShouldBindJSON(&input); err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_PROJECT_WORKLOAD", "experiment_id and name are required")
		return
	}
	result, err := h.service.OwnerPreviewWorkload(c.Request.Context(), principal.TenantID, c.Param("id"), input)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *ExperimentHandlers) SaveWorkload(c *gin.Context) {
	principal, ok := ownerPrincipal(c)
	if !ok {
		return
	}
	var input experiment.SaveWorkloadInput
	if err := c.ShouldBindJSON(&input); err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_PROJECT_WORKLOAD", "experiment_id and name are required")
		return
	}
	result, err := h.service.OwnerSaveWorkload(
		c.Request.Context(), principal.TenantID, principal.UserPublicID, c.Param("id"), input,
	)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": result})
}

func (h *ExperimentHandlers) Operations(c *gin.Context) {
	principal, ok := currentPrincipal(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required")
		return
	}
	limit := 25
	if value := strings.TrimSpace(c.Query("limit")); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil {
			writeError(c, http.StatusBadRequest, "INVALID_LIMIT", "limit must be an integer")
			return
		}
		limit = parsed
	}
	result, err := h.service.OwnerOperations(c.Request.Context(), principal.TenantID, c.Param("id"), limit)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *ExperimentHandlers) writeError(c *gin.Context, err error) {
	var validation *experiment.ValidationError
	var graphValidation *research.ValidationError
	var digestMismatch *experiment.DigestMismatchError
	switch {
	case errors.As(err, &validation):
		writeError(c, http.StatusBadRequest, "INVALID_EXPERIMENT_QUERY", validation.Error())
	// Owner confirmation checks the Graph bind before spending, so its
	// refusals keep the codes the research API uses for the same condition.
	case errors.As(err, &graphValidation):
		writeError(c, http.StatusBadRequest, "INVALID_RESEARCH", graphValidation.Error())
	case errors.Is(err, research.ErrNodeLimit):
		writeError(c, http.StatusConflict, "RESEARCH_NODE_LIMIT", "research graph node limit reached")
	case errors.Is(err, research.ErrEdgeLimit):
		writeError(c, http.StatusConflict, "RESEARCH_EDGE_LIMIT", "research graph edge limit reached")
	case errors.Is(err, experiment.ErrNotFound):
		writeError(c, http.StatusNotFound, "EXPERIMENT_NOT_FOUND", "experiment or project not found")
	case errors.Is(err, experiment.ErrForbidden):
		writeError(c, http.StatusForbidden, "FORBIDDEN", "operation is not allowed")
	case errors.Is(err, experiment.ErrConfirmationRequired):
		writeError(c, http.StatusConflict, "EXPERIMENT_CONFIRMATION_REQUIRED", "review and explicitly confirm the immutable experiment proposal")
	case errors.Is(err, experiment.ErrProposalNotFound):
		writeError(c, http.StatusNotFound, "EXPERIMENT_PROPOSAL_NOT_FOUND", "experiment proposal not found")
	case errors.Is(err, experiment.ErrProposalExpired):
		writeError(c, http.StatusConflict, "EXPERIMENT_PROPOSAL_EXPIRED", "experiment proposal expired; prepare again")
	case errors.Is(err, experiment.ErrProposalSubmitted):
		writeError(c, http.StatusConflict, "EXPERIMENT_PROPOSAL_SUBMITTED", "experiment proposal was already submitted")
	case errors.As(err, &digestMismatch):
		writeError(c, http.StatusBadRequest, "EXPERIMENT_DIGEST_MISMATCH", digestMismatch.Error())
	case errors.Is(err, experiment.ErrProposalChanged):
		writeError(c, http.StatusConflict, "EXPERIMENT_PROPOSAL_CHANGED", "experiment proposal changed; prepare again and review the new digest")
	case errors.Is(err, experiment.ErrProposalBlocked):
		writeError(c, http.StatusConflict, "EXPERIMENT_PROPOSAL_BLOCKED", "experiment proposal preflight did not pass")
	case errors.Is(err, experiment.ErrBudgetExceeded), errors.Is(err, experiment.ErrExperimentCap):
		writeError(c, http.StatusConflict, "EXPERIMENT_BUDGET_REJECTED", err.Error())
	case errors.Is(err, experiment.ErrWorkloadConflict):
		writeError(c, http.StatusConflict, "PROJECT_WORKLOAD_CONFLICT", "a Project workload with this name already exists")
	case errors.Is(err, experiment.ErrWorkloadLimit):
		writeError(c, http.StatusConflict, "PROJECT_WORKLOAD_LIMIT", "Project workload limit reached")
	default:
		slog.Error("experiment API failed", "error", err)
		writeError(c, http.StatusInternalServerError, "EXPERIMENT_API_FAILED", "experiment operation failed")
	}
}
