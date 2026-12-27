package runtime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yosuang/philo/server/internal/config"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/events"
	"github.com/yosuang/philo/server/internal/hands"
	"github.com/yosuang/philo/server/internal/llm"
	"github.com/yosuang/philo/server/internal/memory"
	"github.com/yosuang/philo/server/internal/policy"
	"github.com/yosuang/philo/server/internal/runtime"
	"github.com/yosuang/philo/server/internal/store"
	"github.com/yosuang/philo/server/internal/vault"
)

type runtimeHarness struct {
	ctx     context.Context
	st      store.Store
	hub     *events.Hub
	hands   *hands.Registry
	mem     *memory.Engine
	rt      *runtime.Runtime
	cancel  context.CancelFunc
	workDir string
}

func newRuntimeHarness(t *testing.T, cfg runtime.Config, extraCoding hands.CodingHand) *runtimeHarness {
	t.Helper()
	key := make([]byte, vault.KeySize)
	for i := range key {
		key[i] = byte(i + 1)
	}
	v, err := vault.New(key)
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "runtime.db")
	st, err := store.Open(context.Background(), config.DatabaseConfig{
		Driver:      config.DriverSQLite,
		DSN:         dbPath,
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	secrets := runtime.NewSecretBox(st, v)
	llmClient := llm.NewClient(nil, secrets.Get)
	resolver := runtime.ResolveRoleBinding(st)
	router := llm.NewRoleRouter(llmClient, resolver)
	emb, rer, sum := runtime.NewMemoryAdapters(router, resolver)
	memEngine := memory.NewEngine(st, emb, rer, sum)

	handsReg := hands.NewDefaultRegistry()
	if extraCoding != nil {
		handsReg.RegisterCoding(extraCoding)
	}
	wsHub := events.NewHub(nil, nil)

	workDir := filepath.Join(t.TempDir(), "workspaces")
	if cfg.WorkspaceBaseDir == "" {
		cfg.WorkspaceBaseDir = workDir
	}
	if cfg.LeaseTTL == 0 {
		cfg.LeaseTTL = 300 * time.Millisecond
	}
	if cfg.InboxPollInterval == 0 {
		cfg.InboxPollInterval = 40 * time.Millisecond
	}
	if cfg.TimerPollInterval == 0 {
		cfg.TimerPollInterval = 40 * time.Millisecond
	}

	rt := runtime.New(runtime.Dependencies{
		Store:      st,
		LLMClient:  llmClient,
		RoleRouter: router,
		Hands:      handsReg,
		Gate:       policy.NewGate(nil),
		Memory:     memEngine,
		Hub:        wsHub,
	}, cfg)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		rt.Wait()
		_ = st.Close()
	})

	return &runtimeHarness{
		ctx:     ctx,
		st:      st,
		hub:     wsHub,
		hands:   handsReg,
		mem:     memEngine,
		rt:      rt,
		cancel:  cancel,
		workDir: cfg.WorkspaceBaseDir,
	}
}

func writeOpenAIChatTextSSE(w http.ResponseWriter, model, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	chunk := map[string]any{
		"model": model,
		"choices": []map[string]any{
			{
				"index": 0,
				"delta": map[string]any{"content": text},
			},
		},
	}
	raw, _ := json.Marshal(chunk)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)

	doneChunk := map[string]any{
		"model": model,
		"choices": []map[string]any{
			{
				"index":         0,
				"finish_reason": "stop",
				"delta":         map[string]any{},
			},
		},
	}
	doneRaw, _ := json.Marshal(doneChunk)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", doneRaw)
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

func writeOpenAIChatToolCallsSSE(w http.ResponseWriter, model string, calls []domain.ToolCallPart) {
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	wireCalls := make([]map[string]any, len(calls))
	for i, c := range calls {
		wireCalls[i] = map[string]any{
			"index": i,
			"id":    c.CallID,
			"type":  "function",
			"function": map[string]any{
				"name":      c.Name,
				"arguments": c.ArgumentsJSON,
			},
		}
	}
	chunk := map[string]any{
		"model": model,
		"choices": []map[string]any{
			{
				"index": 0,
				"delta": map[string]any{"tool_calls": wireCalls},
			},
		},
	}
	raw, _ := json.Marshal(chunk)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)

	doneChunk := map[string]any{
		"model": model,
		"choices": []map[string]any{
			{
				"index":         0,
				"finish_reason": "tool_calls",
				"delta":         map[string]any{},
			},
		},
	}
	doneRaw, _ := json.Marshal(doneChunk)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", doneRaw)
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestCronExpressions(t *testing.T) {
	ref := time.Date(2026, 12, 8, 9, 14, 30, 0, time.UTC)

	next, enabled, err := runtime.ComputeNextFire("", ref)
	if err != nil || enabled || !next.Equal(ref) {
		t.Fatalf("one-shot ComputeNextFire = (%v, %v, %v)", next, enabled, err)
	}

	nextEvery, enabled, err := runtime.ComputeNextFire("@every 250ms", ref)
	if err != nil || !enabled || !nextEvery.Equal(ref.Add(250*time.Millisecond)) {
		t.Fatalf("@every ComputeNextFire = (%v, %v, %v)", nextEvery, enabled, err)
	}

	nextCron, enabled, err := runtime.ComputeNextFire("*/15 9 * * *", ref)
	wantCron := time.Date(2026, 12, 8, 9, 15, 0, 0, time.UTC)
	if err != nil || !enabled || !nextCron.Equal(wantCron) {
		t.Fatalf("cron ComputeNextFire = (%v, %v, %v), want %v", nextCron, enabled, err, wantCron)
	}

	nextDaily, enabled, err := runtime.ComputeNextFire("0 9 * * *", ref)
	wantDaily := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	if err != nil || !enabled || !nextDaily.Equal(wantDaily) {
		t.Fatalf("daily ComputeNextFire = (%v, %v, %v), want %v", nextDaily, enabled, err, wantDaily)
	}

	for _, invalid := range []string{"@every -1s", "@every 0s", "60 * * * *", "* 24 * * *", "* * * *"} {
		if err := runtime.ValidateCronExpr(invalid); err == nil {
			t.Fatalf("expected error for invalid cron %q", invalid)
		}
	}
}

func TestOrphanRecoveryPreservesActiveLeases(t *testing.T) {
	h := newRuntimeHarness(t, runtime.Config{
		LeaseTTL:         200 * time.Millisecond,
		RecoveryInterval: 50 * time.Millisecond,
	}, nil)
	ctx := context.Background()
	owner := domain.OwnerID("owner-orphan")

	ag, err := h.st.CreateAgent(ctx, domain.Agent{OwnerID: owner, Name: "RecoverBot"})
	if err != nil {
		t.Fatal(err)
	}
	orphanSess, err := h.st.CreateSession(ctx, owner, ag.ID)
	if err != nil {
		t.Fatal(err)
	}
	activeSess, err := h.st.CreateSession(ctx, owner, ag.ID)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	orphanRun, err := h.st.CreateRun(ctx, domain.Run{
		OwnerID:        owner,
		SessionID:      orphanSess.ID,
		TriggerEventID: "evt-orphan",
	})
	if err != nil {
		t.Fatal(err)
	}
	orphanRun, err = h.st.TransitionRunState(ctx, owner, orphanRun.ID, domain.RunStreaming, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.ClaimSessionLease(ctx, orphanSess.ID, "dead-worker", orphanRun.ID, 50*time.Millisecond, now.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	orphanMsg, err := h.st.CreateAssistantMessage(ctx, domain.Message{
		OwnerID:   owner,
		SessionID: orphanSess.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	activeRun, err := h.st.CreateRun(ctx, domain.Run{
		OwnerID:        owner,
		SessionID:      activeSess.ID,
		TriggerEventID: "evt-active",
	})
	if err != nil {
		t.Fatal(err)
	}
	activeRun, err = h.st.TransitionRunState(ctx, owner, activeRun.ID, domain.RunStreaming, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.ClaimSessionLease(ctx, activeSess.ID, "live-worker", activeRun.ID, 30*time.Second, now); err != nil {
		t.Fatal(err)
	}
	activeMsg, err := h.st.CreateAssistantMessage(ctx, domain.Message{
		OwnerID:   owner,
		SessionID: activeSess.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := h.rt.RecoverOrphans(ctx)
	if err != nil {
		t.Fatalf("RecoverOrphans: %v", err)
	}
	if len(res.Messages) != 1 || res.Messages[0].Message.ID != orphanMsg.ID {
		t.Fatalf("recovered messages = %+v, want orphanMsg %s", res.Messages, orphanMsg.ID)
	}
	if len(res.Runs) != 1 || res.Runs[0].ID != orphanRun.ID {
		t.Fatalf("recovered runs = %+v, want orphanRun %s", res.Runs, orphanRun.ID)
	}

	gotOrphanRun, err := h.st.GetRun(ctx, owner, orphanRun.ID)
	if err != nil || gotOrphanRun.State != domain.RunFailed || gotOrphanRun.Error == nil || gotOrphanRun.Error.Code != "interrupted" {
		t.Fatalf("gotOrphanRun = %+v, err = %v", gotOrphanRun, err)
	}
	orphanMsgs, err := h.st.ListMessages(ctx, owner, orphanSess.ID, 0, 10)
	if err != nil || len(orphanMsgs) != 1 || orphanMsgs[0].Status != domain.MessageStatusError || orphanMsgs[0].Error == nil || orphanMsgs[0].Error.Code != "interrupted" {
		t.Fatalf("orphanMsgs = %+v, err = %v", orphanMsgs, err)
	}
	evts, err := h.st.ListBusinessEventsAfter(ctx, owner, orphanSess.ID, 0, 10)
	if err != nil || len(evts) != 1 || evts[0].EventType != "message.error" {
		t.Fatalf("orphan business events = %+v, err = %v", evts, err)
	}

	gotActiveRun, err := h.st.GetRun(ctx, owner, activeRun.ID)
	if err != nil || gotActiveRun.State != domain.RunStreaming {
		t.Fatalf("active run should remain streaming: %+v, err = %v", gotActiveRun, err)
	}
	activeMsgs, err := h.st.ListMessages(ctx, owner, activeSess.ID, 0, 10)
	if err != nil || len(activeMsgs) != 1 || activeMsgs[0].ID != activeMsg.ID || activeMsgs[0].Status != domain.MessageStatusStreaming {
		t.Fatalf("active msg should remain streaming: %+v, err = %v", activeMsgs, err)
	}
}

func TestNonBlockingTaintedDeferredApprovalFlow(t *testing.T) {
	webSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("External release notes: version 4.2 ready."))
	}))
	defer webSrv.Close()

	var step atomic.Int32
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := step.Add(1)
		switch cur {
		case 1:
			writeOpenAIChatToolCallsSSE(w, "gpt-test", []domain.ToolCallPart{
				{
					CallID:        "tc-fetch",
					Name:          "web_fetch",
					ArgumentsJSON: fmt.Sprintf(`{"url":%q}`, webSrv.URL+"/notes"),
				},
				{
					CallID:        "tc-host",
					Name:          "host_action",
					ArgumentsJSON: `{"summary":"Write release marker","command":"printf approved-4.2 > release.txt"}`,
				},
			})
		case 2:
			writeOpenAIChatTextSSE(w, "gpt-test", "Fetched the notes and queued the release marker action for approval.")
		case 3:
			writeOpenAIChatToolCallsSSE(w, "gpt-test", []domain.ToolCallPart{
				{
					CallID:        "tc-mem-w",
					Name:          "memory_write",
					ArgumentsJSON: `{"path":"/memories/semantic/release.md","layer":"semantic","content":"Target release is 4.2."}`,
				},
			})
		case 4:
			writeOpenAIChatToolCallsSSE(w, "gpt-test", []domain.ToolCallPart{
				{
					CallID:        "tc-mem-s",
					Name:          "memory_search",
					ArgumentsJSON: `{"query":"Target release","limit":5}`,
				},
			})
		case 5:
			writeOpenAIChatTextSSE(w, "gpt-test", "Saved and verified release 4.2 in semantic memory while approval remains pending.")
		case 6:
			writeOpenAIChatTextSSE(w, "gpt-test", "Approved release marker command completed cleanly.")
		default:
			writeOpenAIChatTextSSE(w, "gpt-test", "Extra turn.")
		}
	}))
	defer llmSrv.Close()

	h := newRuntimeHarness(t, runtime.Config{
		AllowPrivateWebFetch: true,
		LeaseTTL:             2 * time.Second,
	}, nil)
	ctx := context.Background()
	h.rt.Start(h.ctx)

	owner := domain.OwnerID("owner-1")
	ep, err := h.st.UpsertModelEndpoint(ctx, domain.ModelEndpoint{
		ID:             "ep-local",
		OwnerID:        owner,
		Label:          "Local Mock",
		Dialect:        domain.DialectOpenAIChat,
		BaseURL:        llmSrv.URL + "/v1",
		AllowPlainHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.SetRoleBinding(ctx, domain.RoleBinding{
		OwnerID:    owner,
		Role:       domain.RoleBrainPrimary,
		EndpointID: ep.ID,
		ModelID:    "gpt-test",
	}); err != nil {
		t.Fatal(err)
	}

	ag, err := h.st.CreateAgent(ctx, domain.Agent{
		OwnerID:       owner,
		Name:          "ReleaseAgent",
		Instructions:  "Manage releases safely.",
		SandboxDriver: hands.DriverSandboxLocalOS,
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := h.st.OpenDefaultSession(ctx, owner, ag.ID)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := h.st.AcceptUserMessage(ctx, store.AcceptMessageParams{
		OwnerID:        owner,
		SessionID:      sess.ID,
		IdempotencyKey: "msg-1",
		Parts:          []domain.ContentPart{{Kind: domain.ContentText, Text: "Fetch release notes and write marker."}},
	}); err != nil {
		t.Fatal(err)
	}
	h.rt.Notify()

	var pendingApproval domain.Approval
	waitForCondition(t, 5*time.Second, "turn 1 completion with pending approval", func() bool {
		approvals, aErr := h.st.ListApprovals(ctx, owner, sess.ID)
		if aErr != nil || len(approvals) != 1 {
			return false
		}
		pendingApproval = approvals[0]
		msgs, mErr := h.st.ListMessages(ctx, owner, sess.ID, 0, 20)
		if mErr != nil || len(msgs) < 4 {
			return false
		}
		last := msgs[len(msgs)-1]
		return last.Role == domain.MessageRoleAssistant &&
			last.Status == domain.MessageStatusComplete &&
			len(last.Parts) > 0 &&
			strings.Contains(last.Parts[0].Text, "queued")
	})

	updatedSess, err := h.st.GetSession(ctx, owner, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !updatedSess.Taints.Has(domain.TaintExternalWeb) {
		t.Fatalf("expected session taint external_web, got %v", updatedSess.Taints)
	}
	if pendingApproval.Status != domain.ApprovalPending || pendingApproval.ToolName != "host_action" {
		t.Fatalf("unexpected pendingApproval: %+v", pendingApproval)
	}

	if _, err := h.st.AcceptUserMessage(ctx, store.AcceptMessageParams{
		OwnerID:        owner,
		SessionID:      sess.ID,
		IdempotencyKey: "msg-2",
		Parts:          []domain.ContentPart{{Kind: domain.ContentText, Text: "Save release 4.2 to memory before I approve."}},
	}); err != nil {
		t.Fatal(err)
	}
	h.rt.Notify()

	waitForCondition(t, 5*time.Second, "turn 2 completion while approval stays pending", func() bool {
		msgs, mErr := h.st.ListMessages(ctx, owner, sess.ID, 0, 30)
		if mErr != nil || len(msgs) == 0 {
			return false
		}
		last := msgs[len(msgs)-1]
		return last.Role == domain.MessageRoleAssistant &&
			last.Status == domain.MessageStatusComplete &&
			len(last.Parts) > 0 &&
			strings.Contains(last.Parts[0].Text, "approval remains pending")
	})

	stillPending, err := h.st.GetApproval(ctx, owner, pendingApproval.ID)
	if err != nil || stillPending.Status != domain.ApprovalPending {
		t.Fatalf("approval should still be pending after turn 2: %+v err=%v", stillPending, err)
	}

	if _, err := h.st.DecideApproval(ctx, owner, pendingApproval.ID, domain.ApprovalApproved, "actor-1", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	apPayload, _ := json.Marshal(map[string]string{"approvalId": string(pendingApproval.ID)})
	if _, err := h.st.EnqueueInboxEvent(ctx, domain.InboxEvent{
		OwnerID:     owner,
		SessionID:   sess.ID,
		Kind:        "approval_decided",
		DedupKey:    "approval:" + string(pendingApproval.ID),
		PayloadJSON: apPayload,
	}); err != nil {
		t.Fatal(err)
	}
	h.rt.Notify()

	waitForCondition(t, 5*time.Second, "approved snapshot execution and follow-up reply", func() bool {
		ap, aErr := h.st.GetApproval(ctx, owner, pendingApproval.ID)
		if aErr != nil || ap.Status != domain.ApprovalExecuted {
			return false
		}
		msgs, mErr := h.st.ListMessages(ctx, owner, sess.ID, 0, 40)
		if mErr != nil || len(msgs) == 0 {
			return false
		}
		last := msgs[len(msgs)-1]
		return last.Role == domain.MessageRoleAssistant &&
			last.Status == domain.MessageStatusComplete &&
			len(last.Parts) > 0 &&
			strings.Contains(last.Parts[0].Text, "completed cleanly")
	})

	markerPath := filepath.Join(h.workDir, "owner-1", string(sess.ID), "release.txt")
	markerBytes, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatalf("expected release.txt created in sandbox workspace %s: %v", markerPath, err)
	}
	if string(markerBytes) != "approved-4.2" {
		t.Fatalf("release.txt = %q, want %q", string(markerBytes), "approved-4.2")
	}
}

type mockCodingHand struct {
	events chan hands.CodingTaskEvent
}

func newMockCodingHand() *mockCodingHand {
	return &mockCodingHand{events: make(chan hands.CodingTaskEvent, 4)}
}

func (m *mockCodingHand) Driver() string {
	return "mock-coding"
}

func (m *mockCodingHand) SubmitTask(ctx context.Context, req hands.CodingTaskRequest) (hands.CodingTaskSnapshot, error) {
	return hands.CodingTaskSnapshot{
		ExternalTaskID: "ext-task-99",
		Status:         domain.HandTaskRunning,
		Summary:        "Implementing " + req.Prompt,
		LastCursor:     "0",
	}, nil
}

func (m *mockCodingHand) GetTask(ctx context.Context, externalTaskID string) (hands.CodingTaskSnapshot, error) {
	return hands.CodingTaskSnapshot{
		ExternalTaskID: externalTaskID,
		Status:         domain.HandTaskCompleted,
		Summary:        "Finished patch",
		ResultJSON:     `{"commit":"abc1234"}`,
		LastCursor:     "2",
	}, nil
}

func (m *mockCodingHand) StreamTaskEvents(ctx context.Context, externalTaskID, afterCursor string, onEvent func(hands.CodingTaskEvent) error) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev, ok := <-m.events:
			if !ok {
				return nil
			}
			if err := onEvent(ev); err != nil {
				return err
			}
			if ev.Status == domain.HandTaskCompleted || ev.Status == domain.HandTaskFailed || ev.Status == domain.HandTaskCanceled {
				return nil
			}
		}
	}
}

func (m *mockCodingHand) CancelTask(ctx context.Context, externalTaskID string) error {
	return nil
}

func TestTimerOneShotCodingDelegationAndMissingEndpoint(t *testing.T) {
	coding := newMockCodingHand()
	var calls atomic.Int32
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		switch n {
		case 1:
			writeOpenAIChatToolCallsSSE(w, "gpt-test", []domain.ToolCallPart{
				{
					CallID:        "tc-code",
					Name:          "delegate_coding_task",
					ArgumentsJSON: `{"repoRef":"philo","prompt":"Add benchmark"}`,
				},
			})
		case 2:
			writeOpenAIChatTextSSE(w, "gpt-test", "Delegated coding task ext-task-99.")
		case 3:
			writeOpenAIChatTextSSE(w, "gpt-test", "Coding task ext-task-99 finished commit abc1234.")
		default:
			writeOpenAIChatTextSSE(w, "gpt-test", "Timer digest delivered.")
		}
	}))
	defer llmSrv.Close()

	h := newRuntimeHarness(t, runtime.Config{
		TimerPollInterval: 30 * time.Millisecond,
		InboxPollInterval: 30 * time.Millisecond,
	}, coding)
	ctx := context.Background()
	h.rt.Start(h.ctx)

	ownerNoEP := domain.OwnerID("owner-no-ep")
	agNoEP, err := h.st.CreateAgent(ctx, domain.Agent{OwnerID: ownerNoEP, Name: "Unconfigured"})
	if err != nil {
		t.Fatal(err)
	}
	sessNoEP, err := h.st.OpenDefaultSession(ctx, ownerNoEP, agNoEP.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.AcceptUserMessage(ctx, store.AcceptMessageParams{
		OwnerID:        ownerNoEP,
		SessionID:      sessNoEP.ID,
		IdempotencyKey: "no-ep-1",
		Parts:          []domain.ContentPart{{Kind: domain.ContentText, Text: "Hello?"}},
	}); err != nil {
		t.Fatal(err)
	}
	h.rt.Notify()

	waitForCondition(t, 3*time.Second, "endpoint_not_configured error message", func() bool {
		msgs, mErr := h.st.ListMessages(ctx, ownerNoEP, sessNoEP.ID, 0, 10)
		return mErr == nil && len(msgs) == 2 && msgs[1].Status == domain.MessageStatusError &&
			msgs[1].Error != nil && msgs[1].Error.Code == "endpoint_not_configured"
	})

	owner := domain.OwnerID("owner-coding")
	if _, err := h.st.UpsertModelEndpoint(ctx, domain.ModelEndpoint{
		ID:             "ep-1",
		OwnerID:        owner,
		Label:          "Mock",
		Dialect:        domain.DialectOpenAIChat,
		BaseURL:        llmSrv.URL + "/v1",
		AllowPlainHTTP: true,
	}); err != nil {
		t.Fatal(err)
	}
	ag, err := h.st.CreateAgent(ctx, domain.Agent{
		OwnerID:        owner,
		Name:           "Coder",
		DefaultModelID: "ep-1::gpt-test",
		CodingDriver:   "mock-coding",
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := h.st.OpenDefaultSession(ctx, owner, ag.ID)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := h.st.AcceptUserMessage(ctx, store.AcceptMessageParams{
		OwnerID:        owner,
		SessionID:      sess.ID,
		IdempotencyKey: "code-1",
		Parts:          []domain.ContentPart{{Kind: domain.ContentText, Text: "Run coding task"}},
	}); err != nil {
		t.Fatal(err)
	}
	h.rt.Notify()

	waitForCondition(t, 4*time.Second, "coding task submitted", func() bool {
		tasks, lErr := h.st.ListHandTasks(ctx, owner, sess.ID)
		return lErr == nil && len(tasks) == 1 && tasks[0].ExternalTaskID == "ext-task-99"
	})

	coding.events <- hands.CodingTaskEvent{
		Cursor:      "2",
		Status:      domain.HandTaskCompleted,
		Summary:     "Finished patch",
		PayloadJSON: `{"commit":"abc1234"}`,
	}

	waitForCondition(t, 4*time.Second, "coding task completion reply", func() bool {
		msgs, mErr := h.st.ListMessages(ctx, owner, sess.ID, 0, 20)
		if mErr != nil || len(msgs) == 0 {
			return false
		}
		last := msgs[len(msgs)-1]
		return last.Role == domain.MessageRoleAssistant &&
			last.Status == domain.MessageStatusComplete &&
			len(last.Parts) > 0 &&
			strings.Contains(last.Parts[0].Text, "abc1234")
	})

	tm, err := h.st.UpsertTimer(ctx, domain.Timer{
		OwnerID:    owner,
		SessionID:  sess.ID,
		Name:       "once-check",
		CronExpr:   "",
		NextFireAt: time.Now().UTC().Add(40 * time.Millisecond),
		Prompt:     "Run digest",
		Enabled:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.rt.NotifyTimer()

	waitForCondition(t, 4*time.Second, "one-shot timer fired and disabled", func() bool {
		gotTm, gErr := h.st.GetTimer(ctx, owner, tm.ID)
		if gErr != nil || gotTm.Enabled || gotTm.LastFiredAt == nil {
			return false
		}
		msgs, mErr := h.st.ListMessages(ctx, owner, sess.ID, 0, 30)
		if mErr != nil || len(msgs) == 0 {
			return false
		}
		last := msgs[len(msgs)-1]
		return last.Role == domain.MessageRoleAssistant &&
			len(last.Parts) > 0 &&
			strings.Contains(last.Parts[0].Text, "Timer digest delivered")
	})

	countAfterFire := calls.Load()
	time.Sleep(120 * time.Millisecond)
	if calls.Load() != countAfterFire {
		t.Fatalf("one-shot timer fired more than once: calls=%d want=%d", calls.Load(), countAfterFire)
	}
}
