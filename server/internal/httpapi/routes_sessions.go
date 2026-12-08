package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	pctx "github.com/yosuang/philo/server/internal/context"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/idempotency"
	"github.com/yosuang/philo/server/internal/llm"
	"github.com/yosuang/philo/server/internal/runtime"
	"github.com/yosuang/philo/server/internal/store"
)

func (s *Server) handleOpenDefaultConversation(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	agentID := domain.AgentID(strings.TrimSpace(r.PathValue("id")))
	sess, err := s.store.OpenDefaultSession(r.Context(), p.OwnerID, agentID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sess)
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	agentID := domain.AgentID(strings.TrimSpace(r.PathValue("id")))
	sess, err := s.store.CreateSession(r.Context(), p.OwnerID, agentID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, sess)
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	sessID := domain.SessionID(strings.TrimSpace(r.PathValue("id")))
	sess, err := s.store.GetSession(r.Context(), p.OwnerID, sessID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sess)
}

func (s *Server) handlePostMessage(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	sessID := domain.SessionID(strings.TrimSpace(r.PathValue("id")))
	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idemKey == "" || len(idemKey) > 256 {
		writeError(w, http.StatusBadRequest, "invalid_request", "Idempotency-Key header is required")
		return
	}

	var req struct {
		Content  string               `json:"content"`
		Parts    []domain.ContentPart `json:"parts"`
		Metadata map[string]string    `json:"metadata"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}

	parts := req.Parts
	if len(parts) == 0 && strings.TrimSpace(req.Content) != "" {
		parts = []domain.ContentPart{
			{
				Kind: domain.ContentText,
				Text: req.Content,
			},
		}
	}
	if len(parts) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "content or parts are required")
		return
	}

	payloadHash, err := computeMessagePayloadHash(parts, req.Metadata)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid message payload")
		return
	}

	res, err := s.store.AcceptUserMessage(r.Context(), store.AcceptMessageParams{
		OwnerID:        p.OwnerID,
		SessionID:      sessID,
		IdempotencyKey: idemKey,
		PayloadHash:    payloadHash,
		Parts:          parts,
		Metadata:       req.Metadata,
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}

	if !res.Replayed && s.hub != nil {
		s.hub.Publish(string(sessID), map[string]any{
			"type":      "message.created",
			"cursor":    res.Event.Cursor,
			"sessionId": sessID,
			"message":   res.Message,
		})
	}
	if s.runtime != nil {
		s.runtime.Notify()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"turnId":   res.TurnID,
		"replayed": res.Replayed,
		"message":  res.Message,
		"cursor":   res.Event.Cursor,
	})
}

func computeMessagePayloadHash(parts []domain.ContentPart, metadata map[string]string) (string, error) {
	raw, err := json.Marshal(map[string]any{
		"parts":    parts,
		"metadata": metadata,
	})
	if err != nil {
		return "", err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return "", err
	}
	return idempotency.Hash(generic)
}

func parseCursorAndLimit(r *http.Request, cursorParam string, defaultLimit, maxLimit int) (int64, int, error) {
	q := r.URL.Query()
	var after int64
	if rawAfter := strings.TrimSpace(q.Get(cursorParam)); rawAfter != "" {
		v, err := strconv.ParseInt(rawAfter, 10, 64)
		if err != nil || v < 0 {
			return 0, 0, domain.ErrInvalidInput
		}
		after = v
	}
	limit := defaultLimit
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		v, err := strconv.Atoi(rawLimit)
		if err != nil || v <= 0 {
			return 0, 0, domain.ErrInvalidInput
		}
		limit = min(v, maxLimit)
	}
	return after, limit, nil
}

func (s *Server) handleListMessages(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	sessID := domain.SessionID(strings.TrimSpace(r.PathValue("id")))
	afterSeq, limit, err := parseCursorAndLimit(r, "afterSeq", 200, 2000)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid afterSeq or limit")
		return
	}
	msgs, err := s.store.ListMessages(r.Context(), p.OwnerID, sessID, afterSeq, limit)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if msgs == nil {
		msgs = []domain.Message{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": msgs})
}

func (s *Server) buildSessionSnapshot(ctx context.Context, ownerID domain.OwnerID, sessID domain.SessionID) (map[string]any, error) {
	sess, err := s.store.GetSession(ctx, ownerID, sessID)
	if err != nil {
		return nil, err
	}
	msgs, err := s.store.ListMessages(ctx, ownerID, sessID, 0, 2000)
	if err != nil {
		return nil, err
	}
	if msgs == nil {
		msgs = []domain.Message{}
	}
	approvals, err := s.store.ListApprovals(ctx, ownerID, sessID)
	if err != nil {
		return nil, err
	}
	if approvals == nil {
		approvals = []domain.Approval{}
	}
	handTasks, err := s.store.ListHandTasks(ctx, ownerID, sessID)
	if err != nil {
		return nil, err
	}
	if handTasks == nil {
		handTasks = []domain.HandTask{}
	}
	timers, err := s.store.ListTimers(ctx, ownerID, sessID)
	if err != nil {
		return nil, err
	}
	if timers == nil {
		timers = []domain.Timer{}
	}
	return map[string]any{
		"session":   sess,
		"highWater": sess.HighWater,
		"messages":  msgs,
		"approvals": approvals,
		"handTasks": handTasks,
		"timers":    timers,
	}, nil
}

func (s *Server) handleGetSessionSnapshot(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	sessID := domain.SessionID(strings.TrimSpace(r.PathValue("id")))
	snap, err := s.buildSessionSnapshot(r.Context(), p.OwnerID, sessID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleListSessionEvents(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	sessID := domain.SessionID(strings.TrimSpace(r.PathValue("id")))
	after, limit, err := parseCursorAndLimit(r, "after", 500, 2000)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid after or limit")
		return
	}
	sess, err := s.store.GetSession(r.Context(), p.OwnerID, sessID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	evts, err := s.store.ListBusinessEventsAfter(r.Context(), p.OwnerID, sessID, after, limit)
	if err != nil {
		if errors.Is(err, domain.ErrCursorExpired) {
			snap, sErr := s.buildSessionSnapshot(r.Context(), p.OwnerID, sessID)
			if sErr != nil {
				writeDomainError(w, sErr)
				return
			}
			writeJSON(w, http.StatusGone, map[string]any{
				"code": "cursor_expired",
				"error": map[string]string{
					"code":    "cursor_expired",
					"message": "cursor expired; rebuild state from snapshot",
				},
				"snapshot": snap,
			})
			return
		}
		writeDomainError(w, err)
		return
	}
	if evts == nil {
		evts = []domain.BusinessEvent{}
	}
	highWater := sess.HighWater
	if len(evts) > 0 && evts[len(evts)-1].Cursor > highWater {
		highWater = evts[len(evts)-1].Cursor
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events":    evts,
		"highWater": highWater,
	})
}

func (s *Server) handleCancelSession(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	sessID := domain.SessionID(strings.TrimSpace(r.PathValue("id")))
	if s.runtime == nil {
		if _, err := s.store.GetSession(r.Context(), p.OwnerID, sessID); err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"sessionId": sessID,
			"canceled":  false,
		})
		return
	}
	canceled, err := s.runtime.CancelSession(r.Context(), p.OwnerID, sessID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sessionId": sessID,
		"canceled":  canceled,
	})
}

func (s *Server) handleCompactSession(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	sessID := domain.SessionID(strings.TrimSpace(r.PathValue("id")))
	if _, err := s.store.GetSession(r.Context(), p.OwnerID, sessID); err != nil {
		writeDomainError(w, err)
		return
	}
	var req struct {
		KeepRecentTurns int `json:"keepRecentTurns"`
	}
	if !decodeOptionalJSONBody(w, r, &req) {
		return
	}
	if s.router == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "summarizer role router not configured")
		return
	}
	rawHistory, err := s.store.ListMessages(r.Context(), p.OwnerID, sessID, 0, 5000)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	var prevPtr *domain.CompactionCheckpoint
	if prev, pErr := s.store.GetLatestCompactionCheckpoint(r.Context(), p.OwnerID, sessID); pErr == nil {
		prevPtr = &prev
	}
	nextCP, err := pctx.Compact(r.Context(), s.store, s.router, p.OwnerID, sessID, rawHistory, prevPtr, req.KeepRecentTurns)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	compacted := nextCP != nil && (prevPtr == nil || nextCP.ID != prevPtr.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"compacted":  compacted,
		"checkpoint": nextCP,
	})
}

func (s *Server) handleListSessionApprovals(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	sessID := domain.SessionID(strings.TrimSpace(r.PathValue("id")))
	if _, err := s.store.GetSession(r.Context(), p.OwnerID, sessID); err != nil {
		writeDomainError(w, err)
		return
	}
	approvals, err := s.store.ListApprovals(r.Context(), p.OwnerID, sessID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if approvals == nil {
		approvals = []domain.Approval{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"approvals": approvals})
}

func (s *Server) handleDecideApproval(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	approvalID := domain.ApprovalID(strings.TrimSpace(r.PathValue("id")))
	if approvalID == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "approval id is required")
		return
	}
	var req struct {
		Decision string `json:"decision"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	var targetStatus domain.ApprovalStatus
	switch strings.ToLower(strings.TrimSpace(req.Decision)) {
	case "approve":
		targetStatus = domain.ApprovalApproved
	case "reject":
		targetStatus = domain.ApprovalRejected
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "decision must be approve or reject")
		return
	}

	now := time.Now().UTC()
	updated, err := s.store.DecideApproval(r.Context(), p.OwnerID, approvalID, targetStatus, p.ActorID, now)
	if err != nil {
		writeDomainError(w, err)
		return
	}

	if payload, mErr := json.Marshal(updated); mErr == nil {
		if ev, eErr := s.store.AppendBusinessEvent(r.Context(), p.OwnerID, updated.SessionID, "approval.updated", payload); eErr == nil && s.hub != nil {
			s.hub.Publish(string(updated.SessionID), map[string]any{
				"type":      "approval.updated",
				"cursor":    ev.Cursor,
				"sessionId": updated.SessionID,
				"approval":  updated,
			})
		}
	}

	if targetStatus == domain.ApprovalApproved {
		inboxPayload, _ := json.Marshal(map[string]string{"approvalId": string(updated.ID)})
		_, err = s.store.EnqueueInboxEvent(r.Context(), domain.InboxEvent{
			OwnerID:     p.OwnerID,
			SessionID:   updated.SessionID,
			Kind:        "approval_decided",
			DedupKey:    "approval:" + string(updated.ID),
			PayloadJSON: inboxPayload,
			AvailableAt: now,
		})
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if s.runtime != nil {
			s.runtime.Notify()
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{"approval": updated})
}

func (s *Server) handleReplaceApproval(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	approvalID := domain.ApprovalID(strings.TrimSpace(r.PathValue("id")))
	if approvalID == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "approval id is required")
		return
	}
	existing, err := s.store.GetApproval(r.Context(), p.OwnerID, approvalID)
	if err != nil {
		writeDomainError(w, err)
		return
	}

	var req struct {
		ActionSummary string          `json:"actionSummary"`
		ArgumentsJSON json.RawMessage `json:"argumentsJson"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}

	rawArgs := strings.TrimSpace(string(req.ArgumentsJSON))
	if rawArgs == "" || rawArgs == "null" {
		writeError(w, http.StatusBadRequest, "invalid_request", "argumentsJson is required")
		return
	}
	var argsStr string
	if strings.HasPrefix(rawArgs, `"`) {
		if err := json.Unmarshal(req.ArgumentsJSON, &argsStr); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid argumentsJson string")
			return
		}
	} else {
		argsStr = rawArgs
	}
	repairedArgs := llm.RepairJSONObject(argsStr)
	argsHash := runtime.CanonicalArgumentsHash(repairedArgs)

	summary := strings.TrimSpace(req.ActionSummary)
	if summary == "" {
		summary = existing.ActionSummary
	}

	oldCard, newCard, err := s.store.InvalidateAndReplaceApproval(r.Context(), p.OwnerID, approvalID, domain.Approval{
		RunID:          existing.RunID,
		MessageID:      existing.MessageID,
		ToolCallID:     existing.ToolCallID,
		ToolName:       existing.ToolName,
		ActionSummary:  summary,
		ArgumentsJSON:  repairedArgs,
		ArgumentsHash:  argsHash,
		RequesterActor: p.ActorID,
	}, time.Now().UTC())
	if err != nil {
		writeDomainError(w, err)
		return
	}

	if payload, mErr := json.Marshal(oldCard); mErr == nil {
		if ev, eErr := s.store.AppendBusinessEvent(r.Context(), p.OwnerID, oldCard.SessionID, "approval.updated", payload); eErr == nil && s.hub != nil {
			s.hub.Publish(string(oldCard.SessionID), map[string]any{
				"type":      "approval.updated",
				"cursor":    ev.Cursor,
				"sessionId": oldCard.SessionID,
				"approval":  oldCard,
			})
		}
	}
	if payload, mErr := json.Marshal(newCard); mErr == nil {
		if ev, eErr := s.store.AppendBusinessEvent(r.Context(), p.OwnerID, newCard.SessionID, "approval.requested", payload); eErr == nil && s.hub != nil {
			s.hub.Publish(string(newCard.SessionID), map[string]any{
				"type":      "approval.requested",
				"cursor":    ev.Cursor,
				"sessionId": newCard.SessionID,
				"approval":  newCard,
			})
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"invalidated": oldCard,
		"replacement": newCard,
	})
}

func (s *Server) handleListSessionHandTasks(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	sessID := domain.SessionID(strings.TrimSpace(r.PathValue("id")))
	if _, err := s.store.GetSession(r.Context(), p.OwnerID, sessID); err != nil {
		writeDomainError(w, err)
		return
	}
	tasks, err := s.store.ListHandTasks(r.Context(), p.OwnerID, sessID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if tasks == nil {
		tasks = []domain.HandTask{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"handTasks": tasks})
}

func (s *Server) handleListSessionTimers(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	sessID := domain.SessionID(strings.TrimSpace(r.PathValue("id")))
	if _, err := s.store.GetSession(r.Context(), p.OwnerID, sessID); err != nil {
		writeDomainError(w, err)
		return
	}
	timers, err := s.store.ListTimers(r.Context(), p.OwnerID, sessID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if timers == nil {
		timers = []domain.Timer{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"timers": timers})
}

func (s *Server) handleCreateSessionTimer(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	sessID := domain.SessionID(strings.TrimSpace(r.PathValue("id")))
	var req struct {
		ID           string     `json:"id"`
		Name         string     `json:"name"`
		CronExpr     string     `json:"cronExpr"`
		DelaySeconds int        `json:"delaySeconds"`
		NextFireAt   *time.Time `json:"nextFireAt"`
		Prompt       string     `json:"prompt"`
		Enabled      *bool      `json:"enabled"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	prompt := strings.TrimSpace(req.Prompt)
	cronExpr := strings.TrimSpace(req.CronExpr)
	if name == "" || prompt == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "timer name and prompt are required")
		return
	}
	if err := runtime.ValidateCronExpr(cronExpr); err != nil {
		writeDomainError(w, err)
		return
	}
	now := time.Now().UTC()
	var nextFire time.Time
	switch {
	case req.NextFireAt != nil && !req.NextFireAt.IsZero():
		nextFire = req.NextFireAt.UTC()
	case req.DelaySeconds > 0:
		nextFire = now.Add(time.Duration(req.DelaySeconds) * time.Second)
	case cronExpr != "":
		var err error
		nextFire, _, err = runtime.ComputeNextFire(cronExpr, now)
		if err != nil {
			writeDomainError(w, err)
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "nextFireAt, delaySeconds, or cronExpr is required")
		return
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	saved, err := s.store.UpsertTimer(r.Context(), domain.Timer{
		ID:         domain.TimerID(strings.TrimSpace(req.ID)),
		OwnerID:    p.OwnerID,
		SessionID:  sessID,
		Name:       name,
		CronExpr:   cronExpr,
		NextFireAt: nextFire,
		Prompt:     prompt,
		Enabled:    enabled,
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if s.runtime != nil && saved.Enabled {
		s.runtime.NotifyTimer()
	}
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Server) handleDeleteTimer(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	timerID := domain.TimerID(strings.TrimSpace(r.PathValue("id")))
	if timerID == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "timer id is required")
		return
	}
	if err := s.store.DeleteTimer(r.Context(), p.OwnerID, timerID); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"timerId": timerID,
		"deleted": true,
	})
}

func (s *Server) handleWebSocketEvents(w http.ResponseWriter, r *http.Request) {
	if s.hub == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "event hub not configured")
		return
	}
	p := principalFromContext(r.Context())
	s.hub.Handle(w, r, func(lookupCtx context.Context, sessionID string) (bool, error) {
		_, err := s.store.GetSession(lookupCtx, p.OwnerID, domain.SessionID(sessionID))
		if errors.Is(err, domain.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return true, nil
	})
}
