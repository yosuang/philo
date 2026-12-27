package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/runtime"
	"github.com/yosuang/philo/server/pkg/protocol"
)

func (s *Server) GetDefaultConversation(c *echo.Context, id PathID) error {
	return s.OpenDefaultConversation(c, id)
}

func (s *Server) OpenDefaultConversation(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	sess, err := s.service.OpenDefaultConversation(c.Request().Context(), p.OwnerID, domain.AgentID(strings.TrimSpace(id)))
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, sess)
}

func (s *Server) CreateSession(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	sess, err := s.service.CreateSession(c.Request().Context(), p.OwnerID, domain.AgentID(strings.TrimSpace(id)))
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusCreated, sess)
}

func (s *Server) GetSession(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	sess, err := s.service.GetSession(c.Request().Context(), p.OwnerID, domain.SessionID(strings.TrimSpace(id)))
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, sess)
}

func (s *Server) PostMessage(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	idemKey := strings.TrimSpace(c.Request().Header.Get("Idempotency-Key"))
	if idemKey == "" || len(idemKey) > 256 {
		return writeError(c, http.StatusBadRequest, protocol.CodeInvalidRequest, "Idempotency-Key header is required")
	}
	var req struct {
		Content  string               `json:"content"`
		Parts    []domain.ContentPart `json:"parts"`
		Metadata map[string]string    `json:"metadata"`
	}
	if ok, err := decodeJSONBody(c, &req); !ok {
		return err
	}
	res, err := s.service.PostMessage(c.Request().Context(), p.OwnerID, domain.SessionID(strings.TrimSpace(id)), runtime.PostMessageInput{
		IdempotencyKey: idemKey,
		Content:        req.Content,
		Parts:          req.Parts,
		Metadata:       req.Metadata,
	})
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, res)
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

func (s *Server) ListMessages(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	afterSeq, limit, err := parseCursorAndLimit(c.Request(), "afterSeq", 200, 2000)
	if err != nil {
		return writeError(c, http.StatusBadRequest, protocol.CodeInvalidRequest, "invalid afterSeq or limit")
	}
	msgs, err := s.service.ListMessages(c.Request().Context(), p.OwnerID, domain.SessionID(strings.TrimSpace(id)), afterSeq, limit)
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"messages": msgs})
}

func (s *Server) GetSessionSnapshot(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	snap, err := s.service.GetSessionSnapshot(c.Request().Context(), p.OwnerID, domain.SessionID(strings.TrimSpace(id)))
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, snap)
}

func (s *Server) ListSessionBusinessEvents(c *echo.Context, id PathID) error {
	return s.ListSessionEvents(c, id)
}

func (s *Server) ListSessionEvents(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	after, limit, err := parseCursorAndLimit(c.Request(), "after", 500, 2000)
	if err != nil {
		return writeError(c, http.StatusBadRequest, protocol.CodeInvalidRequest, "invalid after or limit")
	}
	res, err := s.service.ListSessionEvents(c.Request().Context(), p.OwnerID, domain.SessionID(strings.TrimSpace(id)), after, limit)
	if err != nil {
		return writeDomainError(c, err)
	}
	if res.CursorExpired {
		return c.JSON(http.StatusGone, map[string]any{
			"code": protocol.CodeCursorExpired,
			"error": protocol.ErrorBody{
				Code:    protocol.CodeCursorExpired,
				Message: "cursor expired; rebuild state from snapshot",
			},
			"snapshot": res.Snapshot,
		})
	}
	return c.JSON(http.StatusOK, map[string]any{
		"events":    res.Events,
		"highWater": res.HighWater,
	})
}

func (s *Server) CancelSession(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	sessID := strings.TrimSpace(id)
	canceled, err := s.service.CancelSession(c.Request().Context(), p.OwnerID, domain.SessionID(sessID))
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, protocol.CancelSessionResponse{
		SessionID: sessID,
		Canceled:  canceled,
	})
}

func (s *Server) CompactSession(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	var req protocol.CompactSessionRequest
	if ok, err := decodeOptionalJSONBody(c, &req); !ok {
		return err
	}
	res, err := s.service.CompactSession(c.Request().Context(), p.OwnerID, domain.SessionID(strings.TrimSpace(id)), req.KeepRecentTurns)
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, res)
}

func (s *Server) ListSessionApprovals(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	approvals, err := s.service.ListSessionApprovals(c.Request().Context(), p.OwnerID, domain.SessionID(strings.TrimSpace(id)))
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"approvals": approvals})
}

func (s *Server) DecideApproval(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	var req protocol.DecideApprovalRequest
	if ok, err := decodeJSONBody(c, &req); !ok {
		return err
	}
	updated, err := s.service.DecideApproval(c.Request().Context(), p.OwnerID, p.ActorID, domain.ApprovalID(strings.TrimSpace(id)), req.Decision)
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"approval": updated})
}

func (s *Server) ReplaceApproval(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	var req struct {
		ActionSummary string          `json:"actionSummary"`
		ArgumentsJSON json.RawMessage `json:"argumentsJson"`
	}
	if ok, err := decodeJSONBody(c, &req); !ok {
		return err
	}
	res, err := s.service.ReplaceApproval(c.Request().Context(), p.OwnerID, p.ActorID, domain.ApprovalID(strings.TrimSpace(id)), runtime.ReplaceApprovalInput{
		ActionSummary: req.ActionSummary,
		ArgumentsJSON: req.ArgumentsJSON,
	})
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, res)
}

func (s *Server) ListSessionHandTasks(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	tasks, err := s.service.ListSessionHandTasks(c.Request().Context(), p.OwnerID, domain.SessionID(strings.TrimSpace(id)))
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"handTasks": tasks})
}

func (s *Server) ListSessionTimers(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	timers, err := s.service.ListSessionTimers(c.Request().Context(), p.OwnerID, domain.SessionID(strings.TrimSpace(id)))
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"timers": timers})
}

func (s *Server) CreateSessionTimer(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	var req protocol.CreateTimerRequest
	if ok, err := decodeJSONBody(c, &req); !ok {
		return err
	}
	saved, err := s.service.CreateSessionTimer(c.Request().Context(), p.OwnerID, domain.SessionID(strings.TrimSpace(id)), runtime.CreateTimerInput{
		ID:           req.ID,
		Name:         req.Name,
		CronExpr:     req.CronExpr,
		DelaySeconds: req.DelaySeconds,
		NextFireAt:   req.NextFireAt,
		Prompt:       req.Prompt,
		Enabled:      req.Enabled,
	})
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusCreated, saved)
}

func (s *Server) DeleteTimer(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	timerID := strings.TrimSpace(id)
	if err := s.service.DeleteTimer(c.Request().Context(), p.OwnerID, domain.TimerID(timerID)); err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, protocol.DeleteTimerResponse{
		TimerID: timerID,
		Deleted: true,
	})
}

func (s *Server) StreamEvents(c *echo.Context) error {
	if s.hub == nil {
		return writeError(c, http.StatusServiceUnavailable, protocol.CodeUnavailable, "event hub not configured")
	}
	p := principalFromContext(c.Request().Context())
	s.hub.Handle(c.Response(), c.Request(), func(lookupCtx context.Context, sessionID string) (bool, error) {
		return s.service.HasSession(lookupCtx, p.OwnerID, domain.SessionID(sessionID))
	})
	return nil
}
