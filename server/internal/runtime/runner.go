package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	pctx "github.com/yosuang/philo/server/internal/context"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/llm"
	"github.com/yosuang/philo/server/internal/memory"
	"github.com/yosuang/philo/server/internal/policy"
	"github.com/yosuang/philo/server/internal/store"
)

type userMessageInboxPayload struct {
	TurnID    string `json:"turnId"`
	MessageID string `json:"messageId"`
	ActorID   string `json:"actorId,omitempty"`
}

type approvalDecidedInboxPayload struct {
	ApprovalID string `json:"approvalId"`
}

func (r *Runtime) executeRunForEvent(ctx context.Context, evt domain.InboxEvent, run domain.Run) bool {
	sess, err := r.store.GetSession(ctx, evt.OwnerID, evt.SessionID)
	if err != nil {
		r.transitionRunFailure(run, domain.ErrorDetail{Code: "session_not_found", Message: "session not found"})
		return true
	}
	agent, err := r.store.GetAgent(ctx, evt.OwnerID, sess.AgentID)
	if err != nil {
		r.transitionRunFailure(run, domain.ErrorDetail{Code: "agent_not_found", Message: "agent not found"})
		return true
	}

	switch evt.Kind {
	case "user_message":
		var payload userMessageInboxPayload
		_ = json.Unmarshal(evt.PayloadJSON, &payload)
		turnID := domain.TurnID(payload.TurnID)
		if turnID == "" {
			turnID = domain.TurnID(uuid.NewString())
		}
		actor := domain.ActorID(payload.ActorID)
		if actor == "" {
			actor = domain.ActorID(evt.OwnerID)
		}
		r.runModelLoop(ctx, sess, agent, run, turnID, actor)
		return true

	case "timer_fired":
		var payload timerFiredPayload
		if err := json.Unmarshal(evt.PayloadJSON, &payload); err != nil {
			r.transitionRunFailure(run, domain.ErrorDetail{Code: "invalid_payload", Message: "invalid timer payload"})
			return true
		}
		turnID := domain.TurnID(uuid.NewString())
		text := fmt.Sprintf("[Scheduled timer %q fired]\n%s", payload.Name, payload.Prompt)
		msg, err := r.store.AppendMessage(ctx, domain.Message{
			OwnerID:   sess.OwnerID,
			SessionID: sess.ID,
			TurnID:    turnID,
			Role:      domain.MessageRoleUser,
			Status:    domain.MessageStatusComplete,
			Parts:     []domain.ContentPart{{Kind: domain.ContentText, Text: text}},
			Metadata: map[string]string{
				"source":    "timer_fired",
				"timerId":   payload.TimerID,
				"timerName": payload.Name,
			},
		})
		if err != nil {
			r.transitionRunOnContextOrFail(ctx, run, domain.ErrorDetail{Code: "store_error", Message: "failed to record timer trigger"})
			return ctx.Err() == nil
		}
		r.appendAndPublishMessageEvent(ctx, "message.created", msg)
		r.runModelLoop(ctx, sess, agent, run, turnID, domain.ActorID("system:timer"))
		return true

	case "hand_task_completed":
		var payload handTaskCompletedPayload
		if err := json.Unmarshal(evt.PayloadJSON, &payload); err != nil || payload.HandTaskID == "" {
			r.transitionRunFailure(run, domain.ErrorDetail{Code: "invalid_payload", Message: "invalid hand task payload"})
			return true
		}
		task, err := r.store.GetHandTask(ctx, sess.OwnerID, domain.HandTaskID(payload.HandTaskID))
		if err != nil {
			r.transitionRunFailure(run, domain.ErrorDetail{Code: "hand_task_not_found", Message: "hand task not found"})
			return true
		}
		turnID := domain.TurnID(uuid.NewString())
		text := fmt.Sprintf("[Coding task %s (%s) finished with status %s]\nSummary: %s", task.ID, task.ExternalTaskID, task.Status, task.Summary)
		if strings.TrimSpace(task.ResultJSON) != "" {
			text += "\nResult: " + task.ResultJSON
		}
		msg, err := r.store.AppendMessage(ctx, domain.Message{
			OwnerID:   sess.OwnerID,
			SessionID: sess.ID,
			TurnID:    turnID,
			Role:      domain.MessageRoleUser,
			Status:    domain.MessageStatusComplete,
			Parts:     []domain.ContentPart{{Kind: domain.ContentText, Text: text}},
			Metadata: map[string]string{
				"source":     "hand_task_completed",
				"handTaskId": string(task.ID),
				"status":     string(task.Status),
			},
		})
		if err != nil {
			r.transitionRunOnContextOrFail(ctx, run, domain.ErrorDetail{Code: "store_error", Message: "failed to record hand task completion"})
			return ctx.Err() == nil
		}
		r.appendAndPublishMessageEvent(ctx, "message.created", msg)
		r.runModelLoop(ctx, sess, agent, run, turnID, domain.ActorID("system:hand_task"))
		return true

	case "approval_decided":
		var payload approvalDecidedInboxPayload
		if err := json.Unmarshal(evt.PayloadJSON, &payload); err != nil || payload.ApprovalID == "" {
			r.transitionRunFailure(run, domain.ErrorDetail{Code: "invalid_payload", Message: "invalid approval payload"})
			return true
		}
		r.executeApprovedDecision(ctx, sess, agent, run, domain.ApprovalID(payload.ApprovalID))
		return true

	default:
		r.transitionRunFailure(run, domain.ErrorDetail{Code: "unknown_event_kind", Message: "unsupported inbox event kind"})
		return true
	}
}

func (r *Runtime) executeApprovedDecision(
	ctx context.Context,
	sess domain.Session,
	agent domain.Agent,
	run domain.Run,
	approvalID domain.ApprovalID,
) {
	ap, err := r.store.GetApproval(ctx, sess.OwnerID, approvalID)
	if err != nil {
		r.transitionRunFailure(run, domain.ErrorDetail{Code: "approval_not_found", Message: "approval not found"})
		return
	}
	if ap.Status != domain.ApprovalApproved {
		if stepped, sErr := r.store.TransitionRunState(ctx, run.OwnerID, run.ID, domain.RunStreaming, nil, time.Now().UTC()); sErr == nil {
			_, _ = r.store.TransitionRunState(ctx, stepped.OwnerID, stepped.ID, domain.RunCompleted, nil, time.Now().UTC())
		}
		return
	}
	if CanonicalArgumentsHash(ap.ArgumentsJSON) != ap.ArgumentsHash {
		r.transitionRunFailure(run, domain.ErrorDetail{
			Code:    "approval_hash_mismatch",
			Message: "approval arguments hash does not match snapshot",
		})
		return
	}

	var sErr error
	run, sErr = r.store.TransitionRunState(ctx, run.OwnerID, run.ID, domain.RunStreaming, nil, time.Now().UTC())
	if sErr != nil {
		return
	}
	run, sErr = r.store.TransitionRunState(ctx, run.OwnerID, run.ID, domain.RunExecutingTools, nil, time.Now().UTC())
	if sErr != nil {
		return
	}

	var workDir string
	if hasSandboxTools(agent) {
		workDir, _ = r.sessionWorkspaceDir(sess.OwnerID, sess.ID)
	}

	var tr domain.ToolResultPart
	if !isToolAvailableForAgent(agent, ap.ToolName) {
		out := fmt.Sprintf("tool %q is not enabled for this agent", ap.ToolName)
		tr = domain.ToolResultPart{
			CallID:   ap.ToolCallID,
			Name:     ap.ToolName,
			Output:   out,
			IsError:  true,
			ByteSize: len(out),
		}
	} else {
		tr = r.executeAllowedTool(ctx, sess, agent, run, ap.ToolCallID, ap.ToolName, ap.ArgumentsJSON, workDir)
	}

	executedAp, dErr := r.store.DecideApproval(ctx, sess.OwnerID, ap.ID, domain.ApprovalExecuted, ap.DecidedBy, time.Now().UTC())
	if dErr == nil {
		r.appendAndPublishApprovalEvent(ctx, "approval.updated", executedAp)
	}

	statusLabel := "succeeded"
	if tr.IsError {
		statusLabel = "failed"
	}
	turnID := domain.TurnID(uuid.NewString())
	text := fmt.Sprintf("[Approved tool %s %s (approvalId=%s)]\n%s", ap.ToolName, statusLabel, ap.ID, tr.Output)
	msg, mErr := r.store.AppendMessage(ctx, domain.Message{
		OwnerID:   sess.OwnerID,
		SessionID: sess.ID,
		TurnID:    turnID,
		Role:      domain.MessageRoleUser,
		Status:    domain.MessageStatusComplete,
		Parts:     []domain.ContentPart{{Kind: domain.ContentText, Text: text}},
		Metadata: map[string]string{
			"source":     "approval_executed",
			"approvalId": string(ap.ID),
			"toolName":   ap.ToolName,
			"toolCallId": ap.ToolCallID,
		},
	})
	if mErr != nil {
		r.transitionRunOnContextOrFail(ctx, run, domain.ErrorDetail{Code: "store_error", Message: "failed to record approved tool output"})
		return
	}
	r.appendAndPublishMessageEvent(ctx, "message.created", msg)

	actor := ap.DecidedBy
	if actor == "" {
		actor = domain.ActorID(sess.OwnerID)
	}
	r.runModelLoop(ctx, sess, agent, run, turnID, actor)
}

func (r *Runtime) runModelLoop(
	ctx context.Context,
	sess domain.Session,
	agent domain.Agent,
	run domain.Run,
	turnID domain.TurnID,
	requesterActor domain.ActorID,
) {
	if r.llmClient == nil {
		r.recordAssistantErrorAndFailRun(ctx, sess, run, turnID, domain.ErrorDetail{
			Code:    "endpoint_not_configured",
			Message: "no model client configured",
		})
		return
	}

	ep, modelID, err := r.resolveAgentModel(ctx, sess.OwnerID, agent)
	if err != nil {
		r.recordAssistantErrorAndFailRun(ctx, sess, run, turnID, domain.ErrorDetail{
			Code:    "endpoint_not_configured",
			Message: "no model endpoint configured",
		})
		return
	}

	if run.State != domain.RunStreaming {
		updatedRun, tErr := r.store.TransitionRunState(ctx, run.OwnerID, run.ID, domain.RunStreaming, nil, time.Now().UTC())
		if tErr != nil {
			return
		}
		run = updatedRun
	}

	var workDir string
	if hasSandboxTools(agent) {
		workDir, _ = r.sessionWorkspaceDir(sess.OwnerID, sess.ID)
	}

	tools := r.toolsForAgent(agent)
	caps := r.llmClient.ResolveCapabilities(modelID, nil)
	budget := r.cfg.Budget
	if budget.ContextWindow <= 0 && caps.ContextWindow > 0 {
		budget.ContextWindow = caps.ContextWindow
	}
	if budget.MaxOutputTokens <= 0 && caps.MaxOutputTokens > 0 {
		budget.MaxOutputTokens = caps.MaxOutputTokens
	}

	for iter := 0; iter < r.cfg.MaxToolIterations; iter++ {
		if ctx.Err() != nil {
			r.transitionRunCanceled(run)
			return
		}

		workingProfile := r.loadOptionalWorkingProfile(ctx, sess.OwnerID, agent.ID)
		var skills []pctx.SkillMeta
		if r.memory != nil {
			skills, _ = r.memory.LoadSkillCatalog(ctx, sess.OwnerID, agent.ID)
		}

		var cpPtr *domain.CompactionCheckpoint
		if cp, cpErr := r.store.GetLatestCompactionCheckpoint(ctx, sess.OwnerID, sess.ID); cpErr == nil {
			cpPtr = &cp
		}

		rawHistory, lErr := r.store.ListMessages(ctx, sess.OwnerID, sess.ID, 0, 2000)
		if lErr != nil {
			r.transitionRunOnContextOrFail(ctx, run, domain.ErrorDetail{Code: "store_error", Message: "failed to load session history"})
			return
		}

		assembled := pctx.Assemble(agent.Instructions, workingProfile, skills, cpPtr, rawHistory, budget)
		if assembled.NeedsCompaction && r.router != nil {
			if nextCP, cErr := pctx.Compact(ctx, r.store, r.router, sess.OwnerID, sess.ID, rawHistory, cpPtr, budget.KeepRecentTurns); cErr == nil && nextCP != nil {
				cpPtr = nextCP
				assembled = pctx.Assemble(agent.Instructions, workingProfile, skills, cpPtr, rawHistory, budget)
			}
		}

		sysBlocks := make([]llm.SystemBlock, len(assembled.SystemBlocks))
		for i, txt := range assembled.SystemBlocks {
			sysBlocks[i] = llm.SystemBlock{
				Text:      txt,
				CacheHint: i < 2,
			}
		}

		asstMsg, cErr := r.store.CreateAssistantMessage(ctx, domain.Message{
			OwnerID:   sess.OwnerID,
			SessionID: sess.ID,
			TurnID:    turnID,
		})
		if cErr != nil {
			r.transitionRunOnContextOrFail(ctx, run, domain.ErrorDetail{Code: "store_error", Message: "failed to create assistant message"})
			return
		}

		var (
			parts          []domain.ContentPart
			textBuf        strings.Builder
			thinkFallback  strings.Builder
			gotThinkDone   bool
			requestedTools []domain.ToolCallPart
			upstreamModel  = modelID
		)

		flushText := func() {
			if textBuf.Len() > 0 {
				parts = append(parts, domain.ContentPart{
					Kind: domain.ContentText,
					Text: textBuf.String(),
				})
				textBuf.Reset()
			}
		}

		maxOut := budget.MaxOutputTokens
		if maxOut <= 0 {
			maxOut = pctx.DefaultMaxOutputTokens
		}

		streamErr := r.llmClient.StreamTurn(ctx, ep, llm.TurnRequest{
			SessionID:       sess.ID,
			ModelID:         modelID,
			System:          sysBlocks,
			Messages:        assembled.Messages,
			Tools:           tools,
			MaxOutputTokens: maxOut,
		}, func(ev llm.StreamEvent) error {
			if ev.UpstreamModel != "" {
				upstreamModel = ev.UpstreamModel
			}
			switch ev.Kind {
			case llm.EventTextDelta:
				if ev.TextDelta != "" {
					textBuf.WriteString(ev.TextDelta)
					if r.hub != nil {
						r.hub.Publish(string(sess.ID), map[string]any{
							"type":      "message.delta",
							"sessionId": sess.ID,
							"messageId": asstMsg.ID,
							"textDelta": ev.TextDelta,
						})
					}
				}
			case llm.EventThinkingDelta:
				if ev.TextDelta != "" {
					thinkFallback.WriteString(ev.TextDelta)
					if r.hub != nil {
						r.hub.Publish(string(sess.ID), map[string]any{
							"type":          "message.delta",
							"sessionId":     sess.ID,
							"messageId":     asstMsg.ID,
							"thinkingDelta": ev.TextDelta,
						})
					}
				}
			case llm.EventThinkingDone:
				if ev.Thinking != nil {
					gotThinkDone = true
					flushText()
					cp := *ev.Thinking
					parts = append(parts, domain.ContentPart{
						Kind:     domain.ContentThinking,
						Thinking: &cp,
					})
				}
			case llm.EventToolCallDelta:
				if r.hub != nil && (ev.ToolCallID != "" || ev.ToolArgsDelta != "") {
					r.hub.Publish(string(sess.ID), map[string]any{
						"type":          "message.delta",
						"sessionId":     sess.ID,
						"messageId":     asstMsg.ID,
						"toolCallId":    ev.ToolCallID,
						"toolArgsDelta": ev.ToolArgsDelta,
					})
				}
			case llm.EventToolCallDone:
				if ev.ToolCall != nil {
					flushText()
					tc := *ev.ToolCall
					tc.ArgumentsJSON = llm.RepairJSONObject(tc.ArgumentsJSON)
					parts = append(parts, domain.ContentPart{
						Kind:     domain.ContentToolCall,
						ToolCall: &tc,
					})
					requestedTools = append(requestedTools, tc)
				}
			}
			return nil
		})

		if !gotThinkDone && thinkFallback.Len() > 0 {
			tp := domain.ThinkingPart{
				Summary:       thinkFallback.String(),
				SourceDialect: ep.Dialect,
				UpstreamModel: upstreamModel,
			}
			parts = append([]domain.ContentPart{{Kind: domain.ContentThinking, Thinking: &tp}}, parts...)
		}
		flushText()

		if streamErr != nil {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			if errors.Is(streamErr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
				canceledMsg, fErr := r.store.FailAssistantMessage(
					cleanupCtx,
					sess.OwnerID,
					sess.ID,
					asstMsg.ID,
					domain.MessageStatusCanceled,
					parts,
					domain.ErrorDetail{Code: "canceled", Message: "generation canceled"},
				)
				if fErr == nil {
					r.appendAndPublishMessageEvent(cleanupCtx, "message.canceled", canceledMsg)
				}
				r.transitionRunCanceled(run)
				return
			}

			errDetail := domain.ErrorDetail{
				Code:    "upstream_error",
				Message: "model stream failed",
			}
			failedMsg, fErr := r.store.FailAssistantMessage(
				cleanupCtx,
				sess.OwnerID,
				sess.ID,
				asstMsg.ID,
				domain.MessageStatusError,
				parts,
				errDetail,
			)
			if fErr == nil {
				r.appendAndPublishMessageEvent(cleanupCtx, "message.error", failedMsg)
			}
			r.transitionRunFailure(run, errDetail)
			return
		}

		completedMsg, compErr := r.store.CompleteAssistantMessage(
			ctx,
			sess.OwnerID,
			sess.ID,
			asstMsg.ID,
			parts,
			upstreamModel,
			nil,
		)
		if compErr != nil {
			r.transitionRunOnContextOrFail(ctx, run, domain.ErrorDetail{Code: "store_error", Message: "failed to complete assistant message"})
			return
		}
		r.appendAndPublishMessageEvent(ctx, "message.completed", completedMsg)

		if len(requestedTools) == 0 {
			_, _ = r.store.TransitionRunState(ctx, run.OwnerID, run.ID, domain.RunCompleted, nil, time.Now().UTC())
			return
		}

		updatedRun, tErr := r.store.TransitionRunState(ctx, run.OwnerID, run.ID, domain.RunExecutingTools, nil, time.Now().UTC())
		if tErr != nil {
			return
		}
		run = updatedRun

		if refreshed, gErr := r.store.GetSession(ctx, sess.OwnerID, sess.ID); gErr == nil {
			sess = refreshed
		}

		toolParts := make([]domain.ContentPart, 0, len(requestedTools))
		for _, tc := range requestedTools {
			repairedArgs := llm.RepairJSONObject(tc.ArgumentsJSON)
			if !isToolAvailableForAgent(agent, tc.Name) {
				out := fmt.Sprintf("tool %q is not available for this agent", tc.Name)
				tr := domain.ToolResultPart{
					CallID:   tc.CallID,
					Name:     tc.Name,
					Output:   out,
					IsError:  true,
					ByteSize: len(out),
				}
				toolParts = append(toolParts, domain.ContentPart{Kind: domain.ContentToolResult, ToolResult: &tr})
				continue
			}

			inv := r.buildToolInvocation(sess, tc, repairedArgs, workDir)
			dec := r.gate.Evaluate(inv)

			if dec.UpdatedTaints.String() != sess.Taints.String() {
				if updatedSess, uErr := r.store.UpdateSessionTaints(ctx, sess.OwnerID, sess.ID, dec.UpdatedTaints.Flags()...); uErr == nil {
					sess = updatedSess
				} else {
					sess.Taints = dec.UpdatedTaints
				}
			}

			switch dec.Kind {
			case policy.DecisionAllow:
				tr := r.executeAllowedTool(ctx, sess, agent, run, tc.CallID, tc.Name, repairedArgs, workDir)
				toolParts = append(toolParts, domain.ContentPart{Kind: domain.ContentToolResult, ToolResult: &tr})

			case policy.DecisionDeny:
				out := "denied by policy: " + dec.Reason
				tr := domain.ToolResultPart{
					CallID:   tc.CallID,
					Name:     tc.Name,
					Output:   out,
					IsError:  true,
					ByteSize: len(out),
				}
				toolParts = append(toolParts, domain.ContentPart{Kind: domain.ContentToolResult, ToolResult: &tr})

			default:
				ap, aErr := r.store.CreateApproval(ctx, domain.Approval{
					OwnerID:        sess.OwnerID,
					SessionID:      sess.ID,
					RunID:          run.ID,
					MessageID:      completedMsg.ID,
					ToolCallID:     tc.CallID,
					ToolName:       tc.Name,
					ActionSummary:  dec.ActionSummary,
					ArgumentsJSON:  repairedArgs,
					ArgumentsHash:  dec.ArgumentsHash,
					RequesterActor: requesterActor,
					Status:         domain.ApprovalPending,
				})
				if aErr != nil {
					out := "failed to queue approval"
					tr := domain.ToolResultPart{
						CallID:   tc.CallID,
						Name:     tc.Name,
						Output:   out,
						IsError:  true,
						ByteSize: len(out),
					}
					toolParts = append(toolParts, domain.ContentPart{Kind: domain.ContentToolResult, ToolResult: &tr})
					continue
				}
				r.appendAndPublishApprovalEvent(ctx, "approval.requested", ap)

				deferredJSON, _ := json.Marshal(map[string]string{
					"status":     "deferred_for_approval",
					"approvalId": string(ap.ID),
					"summary":    ap.ActionSummary,
					"note":       "Queued for user approval. Conclude your current response without retrying.",
				})
				out := string(deferredJSON)
				tr := domain.ToolResultPart{
					CallID:   tc.CallID,
					Name:     tc.Name,
					Output:   out,
					IsError:  false,
					ByteSize: len(out),
				}
				toolParts = append(toolParts, domain.ContentPart{Kind: domain.ContentToolResult, ToolResult: &tr})
			}
		}

		toolMsg, tmErr := r.store.AppendMessage(ctx, domain.Message{
			OwnerID:   sess.OwnerID,
			SessionID: sess.ID,
			TurnID:    turnID,
			Role:      domain.MessageRoleTool,
			Status:    domain.MessageStatusComplete,
			Parts:     toolParts,
		})
		if tmErr != nil {
			r.transitionRunOnContextOrFail(ctx, run, domain.ErrorDetail{Code: "store_error", Message: "failed to store tool results"})
			return
		}
		r.appendAndPublishMessageEvent(ctx, "message.completed", toolMsg)

		updatedRun, tErr = r.store.TransitionRunState(ctx, run.OwnerID, run.ID, domain.RunStreaming, nil, time.Now().UTC())
		if tErr != nil {
			return
		}
		run = updatedRun
	}

	_, _ = r.store.TransitionRunState(ctx, run.OwnerID, run.ID, domain.RunCompleted, nil, time.Now().UTC())
}

func (r *Runtime) resolveAgentModel(
	ctx context.Context,
	ownerID domain.OwnerID,
	agent domain.Agent,
) (domain.ModelEndpoint, string, error) {
	def := strings.TrimSpace(agent.DefaultModelID)
	if idx := strings.Index(def, "::"); idx > 0 && idx+2 < len(def) {
		epID := domain.EndpointID(strings.TrimSpace(def[:idx]))
		mID := strings.TrimSpace(def[idx+2:])
		if epID != "" && mID != "" {
			ep, err := r.store.GetModelEndpoint(ctx, ownerID, epID)
			if err == nil {
				return ep, mID, nil
			}
		}
	}

	if strings.ContainsRune(def, '/') {
		eps, err := r.store.ListModelEndpoints(ctx, ownerID)
		if err == nil {
			var bestEP domain.ModelEndpoint
			var bestModel string
			bestLen := 0
			for _, ep := range eps {
				prefix := string(ep.ID) + "/"
				if strings.HasPrefix(def, prefix) && len(prefix) > bestLen {
					rest := strings.TrimSpace(def[len(prefix):])
					if rest != "" {
						bestEP = ep
						bestModel = rest
						bestLen = len(prefix)
					}
				}
			}
			if bestLen > 0 {
				return bestEP, bestModel, nil
			}
		}
	}

	bindings, err := r.store.GetRoleBindings(ctx, ownerID)
	if err != nil {
		return domain.ModelEndpoint{}, "", err
	}
	for _, b := range bindings {
		if b.Role == domain.RoleBrainPrimary {
			ep, gErr := r.store.GetModelEndpoint(ctx, ownerID, b.EndpointID)
			if gErr != nil {
				return domain.ModelEndpoint{}, "", gErr
			}
			mID := def
			if mID == "" {
				mID = strings.TrimSpace(b.ModelID)
			}
			if mID == "" {
				return domain.ModelEndpoint{}, "", domain.ErrNotFound
			}
			return ep, mID, nil
		}
	}
	return domain.ModelEndpoint{}, "", domain.ErrNotFound
}

func ResolveRoleBinding(st store.Store) llm.BindingResolver {
	return func(ctx context.Context, ownerID domain.OwnerID, role domain.ModelRole) (domain.ModelEndpoint, string, error) {
		bindings, err := st.GetRoleBindings(ctx, ownerID)
		if err != nil {
			return domain.ModelEndpoint{}, "", err
		}
		for _, b := range bindings {
			if b.Role == role {
				ep, gErr := st.GetModelEndpoint(ctx, ownerID, b.EndpointID)
				if gErr != nil {
					return domain.ModelEndpoint{}, "", gErr
				}
				modelID := strings.TrimSpace(b.ModelID)
				if modelID == "" {
					return domain.ModelEndpoint{}, "", domain.ErrNotFound
				}
				return ep, modelID, nil
			}
		}
		return domain.ModelEndpoint{}, "", domain.ErrNotFound
	}
}

type optionalMemoryAdapter struct {
	router  *llm.RoleRouter
	resolve llm.BindingResolver
}

func NewMemoryAdapters(router *llm.RoleRouter, resolve llm.BindingResolver) (domain.Embedder, domain.Reranker, domain.TextSummarizer) {
	if router == nil {
		return nil, nil, nil
	}
	ad := &optionalMemoryAdapter{router: router, resolve: resolve}
	return ad, ad, ad
}

func (a *optionalMemoryAdapter) Embed(ctx context.Context, ownerID domain.OwnerID, texts []string) ([][]float32, error) {
	vecs, err := a.router.Embed(ctx, ownerID, texts)
	if errors.Is(err, domain.ErrNotFound) {
		return make([][]float32, len(texts)), nil
	}
	return vecs, err
}

func (a *optionalMemoryAdapter) Rerank(ctx context.Context, ownerID domain.OwnerID, query string, docs []string, topN int) ([]int, error) {
	order, err := a.router.Rerank(ctx, ownerID, query, docs, topN)
	if errors.Is(err, domain.ErrNotFound) {
		out := make([]int, topN)
		for i := range topN {
			out[i] = i
		}
		return out, nil
	}
	return order, err
}

func (a *optionalMemoryAdapter) Summarize(ctx context.Context, ownerID domain.OwnerID, systemPrompt, input string) (string, error) {
	if strings.HasPrefix(systemPrompt, "Contextual retrieval") {
		if a.resolve != nil {
			if _, _, err := a.resolve(ctx, ownerID, domain.RoleBrainFast); errors.Is(err, domain.ErrNotFound) {
				return "", nil
			}
		}
		out, err := a.router.Summarize(ctx, ownerID, systemPrompt, input)
		if errors.Is(err, domain.ErrNotFound) {
			return "", nil
		}
		return out, err
	}
	return a.router.Summarize(ctx, ownerID, systemPrompt, input)
}

func (r *Runtime) loadOptionalWorkingProfile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) string {
	if r.memory == nil {
		return ""
	}
	mf, err := r.memory.ReadFile(ctx, ownerID, agentID, memory.WorkingProfilePath)
	if err != nil {
		return ""
	}
	return mf.Content
}

func (r *Runtime) recordAssistantErrorAndFailRun(
	ctx context.Context,
	sess domain.Session,
	run domain.Run,
	turnID domain.TurnID,
	detail domain.ErrorDetail,
) {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	asst, err := r.store.CreateAssistantMessage(cleanupCtx, domain.Message{
		OwnerID:   sess.OwnerID,
		SessionID: sess.ID,
		TurnID:    turnID,
	})
	if err == nil {
		failed, fErr := r.store.FailAssistantMessage(
			cleanupCtx,
			sess.OwnerID,
			sess.ID,
			asst.ID,
			domain.MessageStatusError,
			[]domain.ContentPart{},
			detail,
		)
		if fErr == nil {
			r.appendAndPublishMessageEvent(cleanupCtx, "message.error", failed)
		}
	} else {
		_ = ctx
	}
	r.transitionRunFailure(run, detail)
}

func (r *Runtime) appendAndPublishMessageEvent(ctx context.Context, eventType string, msg domain.Message) {
	payload, err := json.Marshal(msg)
	if err != nil {
		return
	}
	ev, err := r.store.AppendBusinessEvent(ctx, msg.OwnerID, msg.SessionID, eventType, payload)
	if err != nil {
		return
	}
	if r.hub != nil {
		r.hub.Publish(string(msg.SessionID), map[string]any{
			"type":      eventType,
			"cursor":    ev.Cursor,
			"sessionId": msg.SessionID,
			"message":   msg,
		})
	}
}

func (r *Runtime) appendAndPublishApprovalEvent(ctx context.Context, eventType string, ap domain.Approval) {
	payload, err := json.Marshal(ap)
	if err != nil {
		return
	}
	ev, err := r.store.AppendBusinessEvent(ctx, ap.OwnerID, ap.SessionID, eventType, payload)
	if err != nil {
		return
	}
	if r.hub != nil {
		r.hub.Publish(string(ap.SessionID), map[string]any{
			"type":      eventType,
			"cursor":    ev.Cursor,
			"sessionId": ap.SessionID,
			"approval":  ap,
		})
	}
}

func (r *Runtime) transitionRunFailure(run domain.Run, detail domain.ErrorDetail) {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = r.store.TransitionRunState(cleanupCtx, run.OwnerID, run.ID, domain.RunFailed, &detail, time.Now().UTC())
}

func (r *Runtime) transitionRunCanceled(run domain.Run) {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = r.store.TransitionRunState(cleanupCtx, run.OwnerID, run.ID, domain.RunCanceled, &domain.ErrorDetail{
		Code:    "canceled",
		Message: "run canceled",
	}, time.Now().UTC())
}

func (r *Runtime) transitionRunOnContextOrFail(ctx context.Context, run domain.Run, detail domain.ErrorDetail) {
	if errors.Is(ctx.Err(), context.Canceled) {
		r.transitionRunCanceled(run)
		return
	}
	r.transitionRunFailure(run, detail)
}
