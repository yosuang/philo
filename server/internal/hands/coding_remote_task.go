package hands

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/idempotency"
)

const (
	defaultMaxSSEReconnects = 3
	maxSSEEventBytes        = 1024 * 1024
)

type RemoteCodingHand struct {
	baseURL          string
	bearerToken      string
	rpcClient        *http.Client
	streamClient     *http.Client
	maxResponseBytes int64
	maxReconnects    int
}

func NewRemoteCodingHand(cfg RemoteEndpointConfig) (*RemoteCodingHand, error) {
	cleanedURL, err := validateRemoteBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	rpcClient := cfg.HTTPClient
	if rpcClient == nil {
		rpcClient = &http.Client{Timeout: 60 * time.Second}
	}
	streamClient := &http.Client{
		Transport:     rpcClient.Transport,
		CheckRedirect: rpcClient.CheckRedirect,
		Jar:           rpcClient.Jar,
	}
	maxBytes := cfg.MaxResponseBytes
	if maxBytes <= 0 {
		maxBytes = DefaultHTTPMaxBytes
	}
	maxReconnects := cfg.MaxReconnects
	if maxReconnects == 0 {
		maxReconnects = defaultMaxSSEReconnects
	} else if maxReconnects < 0 {
		maxReconnects = 0
	}
	return &RemoteCodingHand{
		baseURL:          cleanedURL,
		bearerToken:      strings.TrimSpace(cfg.BearerToken),
		rpcClient:        rpcClient,
		streamClient:     streamClient,
		maxResponseBytes: maxBytes,
		maxReconnects:    maxReconnects,
	}, nil
}

func (h *RemoteCodingHand) Driver() string {
	return DriverCodingRemoteTask
}

func (h *RemoteCodingHand) SubmitTask(ctx context.Context, req CodingTaskRequest) (CodingTaskSnapshot, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return CodingTaskSnapshot{}, fmt.Errorf("%w: coding task prompt is required", domain.ErrInvalidInput)
	}
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey == "" {
		computed, err := computeCodingRequestHash(req)
		if err != nil {
			return CodingTaskSnapshot{}, err
		}
		idemKey = computed
		req.IdempotencyKey = idemKey
	}

	headers := map[string]string{
		"Idempotency-Key": idemKey,
	}
	var out CodingTaskSnapshot
	if err := doRemoteJSON(ctx, h.rpcClient, http.MethodPost, h.baseURL+"/v1/coding/tasks", h.bearerToken, headers, req, h.maxResponseBytes, &out); err != nil {
		return CodingTaskSnapshot{}, err
	}
	return out, nil
}

func (h *RemoteCodingHand) GetTask(ctx context.Context, externalTaskID string) (CodingTaskSnapshot, error) {
	taskID := strings.TrimSpace(externalTaskID)
	if taskID == "" {
		return CodingTaskSnapshot{}, fmt.Errorf("%w: externalTaskID is required", domain.ErrInvalidInput)
	}
	endpoint := h.baseURL + "/v1/coding/tasks/" + url.PathEscape(taskID)
	var out CodingTaskSnapshot
	if err := doRemoteJSON(ctx, h.rpcClient, http.MethodGet, endpoint, h.bearerToken, nil, nil, h.maxResponseBytes, &out); err != nil {
		return CodingTaskSnapshot{}, err
	}
	return out, nil
}

func (h *RemoteCodingHand) CancelTask(ctx context.Context, externalTaskID string) error {
	taskID := strings.TrimSpace(externalTaskID)
	if taskID == "" {
		return fmt.Errorf("%w: externalTaskID is required", domain.ErrInvalidInput)
	}
	endpoint := h.baseURL + "/v1/coding/tasks/" + url.PathEscape(taskID) + "/cancel"
	return doRemoteJSON(ctx, h.rpcClient, http.MethodPost, endpoint, h.bearerToken, nil, nil, h.maxResponseBytes, nil)
}

func (h *RemoteCodingHand) StreamTaskEvents(ctx context.Context, externalTaskID, afterCursor string, onEvent func(CodingTaskEvent) error) error {
	taskID := strings.TrimSpace(externalTaskID)
	if taskID == "" {
		return fmt.Errorf("%w: externalTaskID is required", domain.ErrInvalidInput)
	}
	if onEvent == nil {
		return fmt.Errorf("%w: onEvent callback is required", domain.ErrInvalidInput)
	}

	currentCursor := strings.TrimSpace(afterCursor)
	seen := make(map[string]struct{})
	if currentCursor != "" {
		seen[currentCursor] = struct{}{}
	}

	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		sawTerminal, cleanEOF, streamErr := h.consumeTaskStreamOnce(ctx, taskID, &currentCursor, seen, onEvent)
		if streamErr == nil && cleanEOF {
			return nil
		}
		if sawTerminal && streamErr == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if sawTerminal || cleanEOF || attempt >= h.maxReconnects || isNonRetryableStreamError(streamErr) {
			return streamErr
		}
	}
}

func (h *RemoteCodingHand) consumeTaskStreamOnce(
	ctx context.Context,
	taskID string,
	currentCursor *string,
	seen map[string]struct{},
	onEvent func(CodingTaskEvent) error,
) (bool, bool, error) {
	endpoint := h.baseURL + "/v1/coding/tasks/" + url.PathEscape(taskID) + "/events"
	if *currentCursor != "" {
		q := url.Values{}
		q.Set("after", *currentCursor)
		endpoint += "?" + q.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false, false, &nonRetryableError{err: err}
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")
	if h.bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+h.bearerToken)
	}
	if *currentCursor != "" {
		req.Header.Set("Last-Event-ID", *currentCursor)
	}

	resp, err := h.streamClient.Do(req)
	if err != nil {
		return false, false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		mapped := mapRemoteHTTPError(resp.StatusCode, rawErr)
		if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
			return false, false, &nonRetryableError{err: mapped}
		}
		return false, false, mapped
	}

	boundedBody := io.LimitReader(resp.Body, h.maxResponseBytes)
	scanner := bufio.NewScanner(boundedBody)
	scanner.Buffer(make([]byte, 4096), maxSSEEventBytes)

	var (
		eventID     string
		eventType   string
		dataLines   []string
		sawTerminal bool
	)

	dispatchFrame := func() (bool, error) {
		if len(dataLines) == 0 && eventID == "" && eventType == "" {
			return false, nil
		}
		rawData := strings.Join(dataLines, "\n")
		curID := eventID
		curType := eventType
		eventID = ""
		eventType = ""
		dataLines = dataLines[:0]

		if strings.TrimSpace(rawData) == "[DONE]" || curType == "done" {
			sawTerminal = true
			return true, nil
		}
		if rawData == "" && curID == "" {
			return false, nil
		}

		ev := parseSSETaskEvent(taskID, curID, curType, rawData)
		if ev.Cursor != "" {
			if _, dup := seen[ev.Cursor]; dup {
				return false, nil
			}
		}

		if callErr := onEvent(ev); callErr != nil {
			return false, &nonRetryableError{err: callErr}
		}

		if ev.Cursor != "" {
			seen[ev.Cursor] = struct{}{}
			*currentCursor = ev.Cursor
		}
		if isTerminalHandStatus(ev.Status) {
			sawTerminal = true
		}
		return false, nil
	}

	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			done, err := dispatchFrame()
			if err != nil {
				return sawTerminal, false, err
			}
			if done {
				return true, true, nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, val, hasColon := strings.Cut(line, ":")
		if hasColon {
			val = strings.TrimPrefix(val, " ")
		}
		switch field {
		case "id":
			if !strings.ContainsRune(val, 0) {
				eventID = val
			}
		case "event":
			eventType = val
		case "data":
			dataLines = append(dataLines, val)
		}
	}

	if scanErr := scanner.Err(); scanErr != nil {
		return sawTerminal, false, scanErr
	}

	_, dispatchErr := dispatchFrame()
	if dispatchErr != nil {
		return sawTerminal, false, dispatchErr
	}
	return sawTerminal, true, nil
}

func parseSSETaskEvent(taskID, frameID, frameType, rawData string) CodingTaskEvent {
	var ev CodingTaskEvent
	trimmed := strings.TrimSpace(rawData)
	if trimmed != "" && json.Unmarshal([]byte(trimmed), &ev) == nil {
		if ev.PayloadJSON == "" {
			ev.PayloadJSON = trimmed
		}
	} else {
		ev.PayloadJSON = rawData
	}
	if ev.Cursor == "" {
		ev.Cursor = strings.TrimSpace(frameID)
	}
	if ev.Type == "" {
		if strings.TrimSpace(frameType) != "" {
			ev.Type = strings.TrimSpace(frameType)
		} else {
			ev.Type = "task.event"
		}
	}
	if ev.ExternalTaskID == "" {
		ev.ExternalTaskID = taskID
	}
	return ev
}

func isTerminalHandStatus(status domain.HandTaskStatus) bool {
	return status == domain.HandTaskCompleted ||
		status == domain.HandTaskFailed ||
		status == domain.HandTaskCanceled
}

func computeCodingRequestHash(req CodingTaskRequest) (string, error) {
	meta := make(map[string]any, len(req.Metadata))
	for k, v := range req.Metadata {
		meta[k] = v
	}
	payload := map[string]any{
		"repoRef":  req.RepoRef,
		"prompt":   req.Prompt,
		"metadata": meta,
	}
	return idempotency.Hash(payload)
}

type nonRetryableError struct {
	err error
}

func (e *nonRetryableError) Error() string {
	return e.err.Error()
}

func (e *nonRetryableError) Unwrap() error {
	return e.err
}

func isNonRetryableStreamError(err error) bool {
	var target *nonRetryableError
	return errors.As(err, &target)
}
