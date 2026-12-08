package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/hands"
	"github.com/yosuang/philo/server/internal/idempotency"
	"github.com/yosuang/philo/server/internal/llm"
	"github.com/yosuang/philo/server/internal/policy"
)

const (
	maxWebFetchBytes   = 256 * 1024
	webFetchTimeout    = 15 * time.Second
	maxWebRedirects    = 5
)

type handTaskCompletedPayload struct {
	HandTaskID string `json:"handTaskId"`
}

func hasSandboxTools(agent domain.Agent) bool {
	d := strings.TrimSpace(agent.SandboxDriver)
	return d != "" && d != hands.DriverSandboxNone
}

func hasCodingTools(agent domain.Agent) bool {
	d := strings.TrimSpace(agent.CodingDriver)
	return d != "" && d != hands.DriverCodingDisabled
}

func (r *Runtime) toolsForAgent(agent domain.Agent) []llm.ToolSpec {
	tools := []llm.ToolSpec{
		{
			Name:        "memory_search",
			Description: "Search agent memory files using hybrid lexical and vector retrieval.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string"},
					"limit": map[string]any{"type": "integer"},
				},
				"required": []string{"query"},
			},
		},
		{
			Name:        "memory_read",
			Description: "Read a single agent memory file under /memories/.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path": map[string]any{"type": "string"},
				},
				"required": []string{"path"},
			},
		},
		{
			Name:        "memory_write",
			Description: "Write or update an agent memory file under /memories/.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":    map[string]any{"type": "string"},
					"layer":   map[string]any{"type": "string"},
					"content": map[string]any{"type": "string"},
				},
				"required": []string{"path", "content"},
			},
		},
		{
			Name:        "schedule_timer",
			Description: "Schedule a one-shot or recurring timer on the current session.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":         map[string]any{"type": "string"},
					"delaySeconds": map[string]any{"type": "integer"},
					"cronExpr":     map[string]any{"type": "string"},
					"prompt":       map[string]any{"type": "string"},
				},
				"required": []string{"name", "prompt"},
			},
		},
		{
			Name:        "web_fetch",
			Description: "Fetch an HTTP or HTTPS URL with a bounded 256 KiB response body.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url": map[string]any{"type": "string"},
				},
				"required": []string{"url"},
			},
		},
	}

	if hasSandboxTools(agent) {
		tools = append(tools,
			llm.ToolSpec{
				Name:        "sandbox_exec",
				Description: "Execute an allowed program inside the isolated session workspace.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"program":      map[string]any{"type": "string"},
						"args":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"allowNetwork": map[string]any{"type": "boolean"},
						"targetHost":   map[string]any{"type": "string"},
					},
					"required": []string{"program"},
				},
			},
			llm.ToolSpec{
				Name:        "sandbox_read_file",
				Description: "Read a file inside the isolated session workspace.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{"type": "string"},
					},
					"required": []string{"path"},
				},
			},
			llm.ToolSpec{
				Name:        "sandbox_write_file",
				Description: "Write a file inside the isolated session workspace.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":    map[string]any{"type": "string"},
						"content": map[string]any{"type": "string"},
					},
					"required": []string{"path", "content"},
				},
			},
			llm.ToolSpec{
				Name:        "host_action",
				Description: "Request an explicit approval-gated command action.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"summary": map[string]any{"type": "string"},
						"command": map[string]any{"type": "string"},
					},
					"required": []string{"summary", "command"},
				},
			},
		)
	}

	if hasCodingTools(agent) {
		tools = append(tools, llm.ToolSpec{
			Name:        "delegate_coding_task",
			Description: "Delegate an asynchronous coding task to the configured coding hand.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"repoRef": map[string]any{"type": "string"},
					"prompt":  map[string]any{"type": "string"},
				},
				"required": []string{"repoRef", "prompt"},
			},
		})
	}

	return tools
}

func isToolAvailableForAgent(agent domain.Agent, toolName string) bool {
	switch toolName {
	case "memory_search", "memory_read", "memory_write", "schedule_timer", "web_fetch":
		return true
	case "sandbox_exec", "sandbox_read_file", "sandbox_write_file", "host_action":
		return hasSandboxTools(agent)
	case "delegate_coding_task":
		return hasCodingTools(agent)
	default:
		return false
	}
}

func (r *Runtime) sessionWorkspaceDir(ownerID domain.OwnerID, sessionID domain.SessionID) (string, error) {
	if err := os.MkdirAll(r.cfg.WorkspaceBaseDir, 0o700); err != nil {
		return "", err
	}
	rel := filepath.Join(safeWorkspaceSegment(string(ownerID)), safeWorkspaceSegment(string(sessionID)))
	verified, err := policy.VerifyWorkspacePath(r.cfg.WorkspaceBaseDir, rel)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(verified, 0o700); err != nil {
		return "", err
	}
	return verified, nil
}

func safeWorkspaceSegment(raw string) string {
	trimmed := strings.TrimSpace(raw)
	var b strings.Builder
	clean := true
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if ok {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
			clean = false
		}
	}
	if b.Len() == 0 || !clean {
		sum := sha256.Sum256([]byte(raw))
		prefix := b.String()
		if len(prefix) > 24 {
			prefix = prefix[:24]
		}
		if prefix == "" {
			return hex.EncodeToString(sum[:8])
		}
		return prefix + "_" + hex.EncodeToString(sum[:6])
	}
	return b.String()
}

func (r *Runtime) buildToolInvocation(
	sess domain.Session,
	tc domain.ToolCallPart,
	repairedArgs string,
	workDir string,
) policy.ToolInvocation {
	inv := policy.ToolInvocation{
		SessionTaints: sess.Taints,
		ToolCallID:    tc.CallID,
		ToolName:      tc.Name,
		ArgumentsJSON: repairedArgs,
	}

	switch tc.Name {
	case "memory_search", "memory_read":
		inv.Class = policy.ClassSafeRead
	case "memory_write", "schedule_timer":
		inv.Class = policy.ClassWorkspaceWrite
	case "web_fetch":
		var args struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal([]byte(repairedArgs), &args)
		inv.Class = policy.ClassExternalIngest
		inv.SourceTaint = domain.TaintExternalWeb
		if u, err := url.Parse(strings.TrimSpace(args.URL)); err == nil {
			inv.TargetHost = u.Host
		}
	case "sandbox_exec":
		var args struct {
			AllowNetwork bool   `json:"allowNetwork"`
			TargetHost   string `json:"targetHost"`
		}
		_ = json.Unmarshal([]byte(repairedArgs), &args)
		inv.WorkspaceRoot = workDir
		if args.AllowNetwork {
			inv.Class = policy.ClassNetworkEgress
			inv.TargetHost = strings.TrimSpace(args.TargetHost)
		} else {
			inv.Class = policy.ClassWorkspaceWrite
		}
	case "sandbox_read_file":
		var args struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal([]byte(repairedArgs), &args)
		inv.Class = policy.ClassSafeRead
		inv.WorkspaceRoot = workDir
		inv.TargetPath = args.Path
	case "sandbox_write_file":
		var args struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal([]byte(repairedArgs), &args)
		inv.Class = policy.ClassWorkspaceWrite
		inv.WorkspaceRoot = workDir
		inv.TargetPath = args.Path
	case "host_action":
		inv.Class = policy.ClassHostMutate
		inv.WorkspaceRoot = workDir
	case "delegate_coding_task":
		inv.Class = policy.ClassCodingDelegation
	default:
		inv.Class = policy.ClassHostMutate
	}
	return inv
}

func (r *Runtime) executeAllowedTool(
	ctx context.Context,
	sess domain.Session,
	agent domain.Agent,
	run domain.Run,
	callID string,
	toolName string,
	argumentsJSON string,
	workDir string,
) domain.ToolResultPart {
	out, exempt, err := r.runToolImpl(ctx, sess, agent, run, callID, toolName, argumentsJSON, workDir)
	if err != nil {
		msg := err.Error()
		return domain.ToolResultPart{
			CallID:             callID,
			Name:               toolName,
			Output:             msg,
			IsError:            true,
			ExemptFromClearing: exempt,
			ByteSize:           len(msg),
		}
	}
	return domain.ToolResultPart{
		CallID:             callID,
		Name:               toolName,
		Output:             out,
		IsError:            false,
		ExemptFromClearing: exempt,
		ByteSize:           len(out),
	}
}

func (r *Runtime) runToolImpl(
	ctx context.Context,
	sess domain.Session,
	agent domain.Agent,
	run domain.Run,
	callID string,
	toolName string,
	argumentsJSON string,
	workDir string,
) (string, bool, error) {
	switch toolName {
	case "memory_search":
		if r.memory == nil {
			return "", true, errors.New("memory engine not configured")
		}
		var args struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", true, fmt.Errorf("invalid arguments: %w", err)
		}
		hits, err := r.memory.Search(ctx, sess.OwnerID, agent.ID, args.Query, args.Limit)
		if err != nil {
			return "", true, err
		}
		type hitItem struct {
			Path          string             `json:"path"`
			Layer         domain.MemoryLayer `json:"layer"`
			ContextPrefix string             `json:"contextPrefix,omitempty"`
			Content       string             `json:"content"`
			RRFScore      float64            `json:"rrfScore"`
		}
		items := make([]hitItem, len(hits))
		for i, h := range hits {
			items[i] = hitItem{
				Path:          h.Chunk.FilePath,
				Layer:         h.Chunk.Layer,
				ContextPrefix: h.Chunk.ContextPrefix,
				Content:       h.Chunk.Content,
				RRFScore:      h.RRFScore,
			}
		}
		raw, err := json.Marshal(map[string]any{"results": items})
		return string(raw), true, err

	case "memory_read":
		if r.memory == nil {
			return "", true, errors.New("memory engine not configured")
		}
		var args struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", true, fmt.Errorf("invalid arguments: %w", err)
		}
		mf, err := r.memory.ReadFile(ctx, sess.OwnerID, agent.ID, args.Path)
		if err != nil {
			return "", true, err
		}
		raw, err := json.Marshal(map[string]any{
			"path":    mf.Path,
			"layer":   mf.Layer,
			"version": mf.Version,
			"content": mf.Content,
		})
		return string(raw), true, err

	case "memory_write":
		if r.memory == nil {
			return "", false, errors.New("memory engine not configured")
		}
		var args struct {
			Path    string `json:"path"`
			Layer   string `json:"layer"`
			Content string `json:"content"`
		}
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", false, fmt.Errorf("invalid arguments: %w", err)
		}
		mf, err := r.memory.WriteFile(ctx, sess.OwnerID, agent.ID, domain.MemoryLayer(strings.TrimSpace(args.Layer)), args.Path, args.Content)
		if err != nil {
			return "", false, err
		}
		raw, err := json.Marshal(map[string]any{
			"path":    mf.Path,
			"layer":   mf.Layer,
			"version": mf.Version,
		})
		return string(raw), false, err

	case "schedule_timer":
		var args struct {
			Name         string `json:"name"`
			DelaySeconds int    `json:"delaySeconds"`
			CronExpr     string `json:"cronExpr"`
			Prompt       string `json:"prompt"`
		}
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", false, fmt.Errorf("invalid arguments: %w", err)
		}
		name := strings.TrimSpace(args.Name)
		prompt := strings.TrimSpace(args.Prompt)
		cronExpr := strings.TrimSpace(args.CronExpr)
		if name == "" || prompt == "" {
			return "", false, fmt.Errorf("%w: timer name and prompt are required", domain.ErrInvalidInput)
		}
		if err := ValidateCronExpr(cronExpr); err != nil {
			return "", false, err
		}
		now := time.Now().UTC()
		var nextFire time.Time
		switch {
		case args.DelaySeconds > 0:
			nextFire = now.Add(time.Duration(args.DelaySeconds) * time.Second)
		case cronExpr != "":
			var err error
			nextFire, _, err = ComputeNextFire(cronExpr, now)
			if err != nil {
				return "", false, err
			}
		default:
			nextFire = now.Add(time.Second)
		}
		tm, err := r.store.UpsertTimer(ctx, domain.Timer{
			OwnerID:    sess.OwnerID,
			SessionID:  sess.ID,
			Name:       name,
			CronExpr:   cronExpr,
			NextFireAt: nextFire,
			Prompt:     prompt,
			Enabled:    true,
		})
		if err != nil {
			return "", false, err
		}
		r.NotifyTimer()
		raw, err := json.Marshal(tm)
		return string(raw), false, err

	case "web_fetch":
		var args struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", false, fmt.Errorf("invalid arguments: %w", err)
		}
		out, err := r.fetchURL(ctx, args.URL)
		return out, false, err

	case "sandbox_exec":
		var args struct {
			Program      string   `json:"program"`
			Args         []string `json:"args"`
			AllowNetwork bool     `json:"allowNetwork"`
			TargetHost   string   `json:"targetHost"`
		}
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", false, fmt.Errorf("invalid arguments: %w", err)
		}
		if workDir == "" {
			var wErr error
			workDir, wErr = r.sessionWorkspaceDir(sess.OwnerID, sess.ID)
			if wErr != nil {
				return "", false, wErr
			}
		}
		hand, err := r.hands.Sandbox(agent.SandboxDriver)
		if err != nil {
			return "", false, err
		}
		res, err := hand.Exec(ctx, hands.ExecRequest{
			WorkDir:        workDir,
			Program:        args.Program,
			Args:           args.Args,
			AllowNetwork:   args.AllowNetwork,
			MaxOutputBytes: hands.DefaultMaxOutputBytes,
		})
		if err != nil {
			return "", false, err
		}
		raw, err := json.Marshal(map[string]any{
			"exitCode":   res.ExitCode,
			"stdout":     res.Stdout,
			"stderr":     res.Stderr,
			"truncated":  res.Truncated,
			"durationMs": res.Duration.Milliseconds(),
		})
		return string(raw), false, err

	case "sandbox_read_file":
		var args struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", false, fmt.Errorf("invalid arguments: %w", err)
		}
		if workDir == "" {
			var wErr error
			workDir, wErr = r.sessionWorkspaceDir(sess.OwnerID, sess.ID)
			if wErr != nil {
				return "", false, wErr
			}
		}
		if _, err := policy.VerifyWorkspacePath(workDir, args.Path); err != nil {
			return "", false, err
		}
		hand, err := r.hands.Sandbox(agent.SandboxDriver)
		if err != nil {
			return "", false, err
		}
		data, err := hand.ReadFile(ctx, workDir, args.Path, hands.DefaultMaxFileBytes)
		if err != nil {
			return "", false, err
		}
		raw, err := json.Marshal(map[string]any{
			"path":     args.Path,
			"content":  string(data),
			"byteSize": len(data),
		})
		return string(raw), false, err

	case "sandbox_write_file":
		var args struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", false, fmt.Errorf("invalid arguments: %w", err)
		}
		if workDir == "" {
			var wErr error
			workDir, wErr = r.sessionWorkspaceDir(sess.OwnerID, sess.ID)
			if wErr != nil {
				return "", false, wErr
			}
		}
		if _, err := policy.VerifyWorkspacePath(workDir, args.Path); err != nil {
			return "", false, err
		}
		hand, err := r.hands.Sandbox(agent.SandboxDriver)
		if err != nil {
			return "", false, err
		}
		if err := hand.WriteFile(ctx, workDir, args.Path, []byte(args.Content)); err != nil {
			return "", false, err
		}
		raw, err := json.Marshal(map[string]any{
			"path":         args.Path,
			"writtenBytes": len(args.Content),
		})
		return string(raw), false, err

	case "host_action":
		var args struct {
			Summary string `json:"summary"`
			Command string `json:"command"`
		}
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", false, fmt.Errorf("invalid arguments: %w", err)
		}
		if strings.TrimSpace(args.Command) == "" {
			return "", false, fmt.Errorf("%w: command is required", domain.ErrInvalidInput)
		}
		if workDir == "" {
			var wErr error
			workDir, wErr = r.sessionWorkspaceDir(sess.OwnerID, sess.ID)
			if wErr != nil {
				return "", false, wErr
			}
		}
		hand, err := r.hands.Sandbox(agent.SandboxDriver)
		if err != nil {
			return "", false, err
		}
		res, err := hand.Exec(ctx, hands.ExecRequest{
			WorkDir:        workDir,
			Program:        "sh",
			Args:           []string{"-c", args.Command},
			AllowNetwork:   false,
			MaxOutputBytes: hands.DefaultMaxOutputBytes,
		})
		if err != nil {
			return "", false, err
		}
		raw, err := json.Marshal(map[string]any{
			"executed":  true,
			"summary":   args.Summary,
			"command":   args.Command,
			"exitCode":  res.ExitCode,
			"stdout":    res.Stdout,
			"stderr":    res.Stderr,
			"truncated": res.Truncated,
		})
		return string(raw), false, err

	case "delegate_coding_task":
		var args struct {
			RepoRef string `json:"repoRef"`
			Prompt  string `json:"prompt"`
		}
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", false, fmt.Errorf("invalid arguments: %w", err)
		}
		out, err := r.submitAndWatchCodingTask(ctx, sess, agent, run, callID, args.RepoRef, args.Prompt)
		return out, false, err

	default:
		return "", false, fmt.Errorf("unknown tool %q", toolName)
	}
}

func (r *Runtime) submitAndWatchCodingTask(
	ctx context.Context,
	sess domain.Session,
	agent domain.Agent,
	run domain.Run,
	callID string,
	repoRef string,
	prompt string,
) (string, error) {
	hand, err := r.hands.Coding(agent.CodingDriver)
	if err != nil {
		return "", err
	}
	snap, err := hand.SubmitTask(ctx, hands.CodingTaskRequest{
		IdempotencyKey: fmt.Sprintf("%s:%s", run.ID, callID),
		RepoRef:        repoRef,
		Prompt:         prompt,
	})
	if err != nil {
		return "", err
	}
	status := snap.Status
	if status == "" {
		status = domain.HandTaskQueued
	}
	summary := strings.TrimSpace(snap.Summary)
	if summary == "" {
		summary = strings.TrimSpace(prompt)
	}
	task, err := r.store.UpsertHandTask(ctx, domain.HandTask{
		OwnerID:        sess.OwnerID,
		SessionID:      sess.ID,
		RunID:          run.ID,
		Slot:           hands.SlotCoding,
		Driver:         agent.CodingDriver,
		ExternalTaskID: snap.ExternalTaskID,
		LastCursor:     snap.LastCursor,
		Status:         status,
		Summary:        summary,
		ResultJSON:     snap.ResultJSON,
	})
	if err != nil {
		return "", err
	}
	r.publishHandTaskUpdated(ctx, task)

	if isTerminalHandTask(task.Status) {
		r.enqueueHandTaskCompleted(ctx, task)
	} else {
		r.wg.Add(1)
		go r.watchCodingTask(hand, task)
	}

	raw, err := json.Marshal(map[string]any{
		"handTaskId":     task.ID,
		"externalTaskId": task.ExternalTaskID,
		"status":         task.Status,
		"summary":        task.Summary,
	})
	return string(raw), err
}

func (r *Runtime) watchCodingTask(hand hands.CodingHand, initial domain.HandTask) {
	defer r.wg.Done()
	cur := initial

	_ = hand.StreamTaskEvents(r.bgCtx, cur.ExternalTaskID, cur.LastCursor, func(ev hands.CodingTaskEvent) error {
		if ev.Cursor != "" {
			cur.LastCursor = ev.Cursor
		}
		if ev.Summary != "" {
			cur.Summary = ev.Summary
		}
		if ev.PayloadJSON != "" {
			cur.ResultJSON = ev.PayloadJSON
		}
		if ev.Status != "" && ev.Status != cur.Status && domain.CanTransitionHandTask(cur.Status, ev.Status) {
			cur.Status = ev.Status
		}
		updated, uErr := r.store.UpsertHandTask(r.bgCtx, cur)
		if uErr == nil {
			cur = updated
			r.publishHandTaskUpdated(r.bgCtx, cur)
		}
		if isTerminalHandTask(cur.Status) {
			r.enqueueHandTaskCompleted(r.bgCtx, cur)
		}
		return nil
	})

	if !isTerminalHandTask(cur.Status) && r.bgCtx.Err() == nil {
		if snap, err := hand.GetTask(r.bgCtx, cur.ExternalTaskID); err == nil {
			if snap.LastCursor != "" {
				cur.LastCursor = snap.LastCursor
			}
			if snap.Summary != "" {
				cur.Summary = snap.Summary
			}
			if snap.ResultJSON != "" {
				cur.ResultJSON = snap.ResultJSON
			}
			if snap.Status != "" && snap.Status != cur.Status && domain.CanTransitionHandTask(cur.Status, snap.Status) {
				cur.Status = snap.Status
			}
			if updated, uErr := r.store.UpsertHandTask(r.bgCtx, cur); uErr == nil {
				cur = updated
				r.publishHandTaskUpdated(r.bgCtx, cur)
			}
			if isTerminalHandTask(cur.Status) {
				r.enqueueHandTaskCompleted(r.bgCtx, cur)
			}
		}
	}
}

func (r *Runtime) publishHandTaskUpdated(ctx context.Context, task domain.HandTask) {
	payload, err := json.Marshal(task)
	if err != nil {
		return
	}
	ev, err := r.store.AppendBusinessEvent(ctx, task.OwnerID, task.SessionID, "hand_task.updated", payload)
	if err != nil {
		return
	}
	if r.hub != nil {
		r.hub.Publish(string(task.SessionID), map[string]any{
			"type":      "hand_task.updated",
			"cursor":    ev.Cursor,
			"sessionId": task.SessionID,
			"handTask":  task,
		})
	}
}

func (r *Runtime) enqueueHandTaskCompleted(ctx context.Context, task domain.HandTask) {
	payload, err := json.Marshal(handTaskCompletedPayload{HandTaskID: string(task.ID)})
	if err != nil {
		return
	}
	_, err = r.store.EnqueueInboxEvent(ctx, domain.InboxEvent{
		OwnerID:     task.OwnerID,
		SessionID:   task.SessionID,
		Kind:        "hand_task_completed",
		DedupKey:    "hand_task:" + string(task.ID),
		PayloadJSON: payload,
		AvailableAt: time.Now().UTC(),
	})
	if err == nil {
		r.Notify()
	}
}

func isTerminalHandTask(st domain.HandTaskStatus) bool {
	return st == domain.HandTaskCompleted || st == domain.HandTaskFailed || st == domain.HandTaskCanceled
}

func (r *Runtime) fetchURL(ctx context.Context, rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("%w: invalid url", domain.ErrInvalidInput)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("%w: url scheme must be http or https", domain.ErrInvalidInput)
	}
	if parsed.User != nil {
		return "", fmt.Errorf("%w: credentials in url are not allowed", domain.ErrInvalidInput)
	}
	if !r.cfg.AllowPrivateWebFetch {
		hostOnly := parsed.Hostname()
		if ip, parseErr := netip.ParseAddr(hostOnly); parseErr == nil && isBlockedFetchAddr(ip) {
			return "", fmt.Errorf("%w: private or loopback address blocked", domain.ErrForbidden)
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, webFetchTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Philo-Runtime/1.0")

	resp, err := r.webClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxWebFetchBytes+1))
	if err != nil {
		return "", err
	}
	truncated := false
	if len(body) > maxWebFetchBytes {
		body = body[:maxWebFetchBytes]
		truncated = true
	}

	raw, err := json.Marshal(map[string]any{
		"url":         parsed.String(),
		"statusCode":  resp.StatusCode,
		"contentType": resp.Header.Get("Content-Type"),
		"truncated":   truncated,
		"body":        string(body),
	})
	return string(raw), err
}

func newWebFetchClient(allowPrivate bool) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	transport := &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        16,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if allowPrivate {
				return dialer.DialContext(ctx, network, addr)
			}
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if ip, parseErr := netip.ParseAddr(strings.Trim(host, "[]")); parseErr == nil {
				if isBlockedFetchAddr(ip) {
					return nil, fmt.Errorf("%w: private or loopback address blocked", domain.ErrForbidden)
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("%w: host %q resolved to zero addresses", domain.ErrNotFound, host)
			}
			for _, ip := range ips {
				if isBlockedFetchAddr(ip) {
					return nil, fmt.Errorf("%w: host %q resolved to private or loopback address", domain.ErrForbidden, host)
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
		},
	}

	return &http.Client{
		Transport: transport,
		Timeout:   webFetchTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxWebRedirects {
				return errors.New("too many redirects")
			}
			sc := strings.ToLower(req.URL.Scheme)
			if sc != "http" && sc != "https" {
				return errors.New("unsupported redirect scheme")
			}
			if !allowPrivate {
				if ip, err := netip.ParseAddr(req.URL.Hostname()); err == nil && isBlockedFetchAddr(ip) {
					return fmt.Errorf("%w: redirect to private or loopback address blocked", domain.ErrForbidden)
				}
			}
			return nil
		},
	}
}

func isBlockedFetchAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() {
		return true
	}
	if addr.Is4() {
		b := addr.As4()
		if b[0] == 100 && (b[1]&0xC0) == 64 {
			return true
		}
		if b[0] == 198 && (b[1] == 18 || b[1] == 19) {
			return true
		}
		if b[0] == 0 || b[0] >= 240 {
			return true
		}
	}
	return false
}

func CanonicalArgumentsHash(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		h, err := idempotency.Hash(map[string]any{})
		if err == nil {
			return h
		}
		sum := sha256.Sum256([]byte("{}"))
		return hex.EncodeToString(sum[:])
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err == nil {
		var extra any
		if trailingErr := dec.Decode(&extra); errors.Is(trailingErr, io.EOF) {
			if canonicalHash, hashErr := idempotency.Hash(parsed); hashErr == nil {
				return canonicalHash
			}
		}
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:])
}
