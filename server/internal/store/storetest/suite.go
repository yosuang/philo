package storetest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/store"
	"github.com/yosuang/philo/server/internal/vault"
)

type Harness struct {
	Store         store.Store
	CorruptSecret func(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) error
}

func Run(t *testing.T, open func(t *testing.T) Harness) {
	t.Helper()

	t.Run("SecretsAndVaultTampering", func(t *testing.T) {
		h := open(t)
		ctx := context.Background()

		if err := h.Store.Ping(ctx); err != nil {
			t.Fatalf("Ping: %v", err)
		}
		if err := h.Store.Migrate(ctx); err != nil {
			t.Fatalf("idempotent second Migrate: %v", err)
		}

		v, err := vault.New(bytes.Repeat([]byte{0x42}, vault.KeySize))
		if err != nil {
			t.Fatalf("vault.New: %v", err)
		}

		putPlain := func(owner domain.OwnerID, id domain.SecretID, plain []byte) error {
			nonce, ct, sErr := v.Seal(owner, id, plain)
			if sErr != nil {
				return sErr
			}
			return h.Store.UpsertEncryptedSecret(ctx, store.EncryptedSecret{
				OwnerID:    owner,
				SecretID:   id,
				Nonce:      nonce,
				Ciphertext: ct,
			})
		}
		getPlain := func(owner domain.OwnerID, id domain.SecretID) ([]byte, error) {
			sec, gErr := h.Store.GetEncryptedSecret(ctx, owner, id)
			if gErr != nil {
				return nil, gErr
			}
			return v.Open(owner, id, sec.Nonce, sec.Ciphertext)
		}

		const (
			ownerA = domain.OwnerID("owner-a")
			ownerB = domain.OwnerID("owner-b")
			secID  = domain.SecretID("anthropic-key")
		)

		if err := putPlain(ownerA, secID, []byte("v1-secret")); err != nil {
			t.Fatalf("PutSecret v1: %v", err)
		}
		got, err := getPlain(ownerA, secID)
		if err != nil || !bytes.Equal(got, []byte("v1-secret")) {
			t.Fatalf("GetSecret = %q, err = %v", got, err)
		}

		if _, err := getPlain(ownerB, secID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-tenant GetSecret err = %v, want ErrNotFound", err)
		}
		if err := h.Store.DeleteSecret(ctx, ownerB, secID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-tenant DeleteSecret err = %v, want ErrNotFound", err)
		}

		if err := putPlain(ownerA, secID, []byte("v2-secret")); err != nil {
			t.Fatalf("PutSecret v2: %v", err)
		}
		got2, err := getPlain(ownerA, secID)
		if err != nil || !bytes.Equal(got2, []byte("v2-secret")) {
			t.Fatalf("GetSecret v2 = %q, err = %v", got2, err)
		}

		if h.CorruptSecret != nil {
			if err := h.CorruptSecret(ctx, ownerA, secID); err != nil {
				t.Fatalf("CorruptSecret: %v", err)
			}
			if _, err := getPlain(ownerA, secID); !errors.Is(err, vault.ErrDecryptFailed) {
				t.Fatalf("tampered GetSecret err = %v, want ErrDecryptFailed", err)
			}
		}

		if err := h.Store.DeleteSecret(ctx, ownerA, secID); err != nil {
			t.Fatalf("DeleteSecret: %v", err)
		}
		if _, err := getPlain(ownerA, secID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("deleted GetSecret err = %v, want ErrNotFound", err)
		}
	})

	t.Run("EndpointsAndRoleBindings", func(t *testing.T) {
		h := open(t)
		ctx := context.Background()
		const (
			ownerA = domain.OwnerID("owner-a")
			ownerB = domain.OwnerID("owner-b")
		)

		ep, err := h.Store.UpsertModelEndpoint(ctx, domain.ModelEndpoint{
			ID:                "ep-primary",
			OwnerID:           ownerA,
			Label:             "Primary Gateway",
			Dialect:           domain.DialectAnthropicMessages,
			BaseURL:           "https://gateway.example/v1",
			APIKeySecretID:    "sec-1",
			StaticHeaders:     map[string]string{"X-Title": "Philo"},
			SessionHeaderName: "X-Session-ID",
		})
		if err != nil {
			t.Fatalf("UpsertModelEndpoint: %v", err)
		}
		loaded, err := h.Store.GetModelEndpoint(ctx, ownerA, ep.ID)
		if err != nil {
			t.Fatalf("GetModelEndpoint: %v", err)
		}
		if loaded.StaticHeaders["X-Title"] != "Philo" || loaded.SessionHeaderName != "X-Session-ID" {
			t.Fatalf("loaded endpoint mismatch: %+v", loaded)
		}
		if _, err := h.Store.GetModelEndpoint(ctx, ownerB, ep.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-tenant GetModelEndpoint err = %v", err)
		}

		if _, err := h.Store.SetRoleBinding(ctx, domain.RoleBinding{
			OwnerID:    ownerB,
			Role:       domain.RoleBrainPrimary,
			EndpointID: ep.ID,
			ModelID:    "claude-sonnet",
		}); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-tenant SetRoleBinding err = %v, want ErrNotFound", err)
		}

		if _, err := h.Store.SetRoleBinding(ctx, domain.RoleBinding{
			OwnerID:    ownerA,
			Role:       domain.RoleBrainPrimary,
			EndpointID: ep.ID,
			ModelID:    "claude-opus",
		}); err != nil {
			t.Fatalf("SetRoleBinding: %v", err)
		}
		bindings, err := h.Store.GetRoleBindings(ctx, ownerA)
		if err != nil || len(bindings) != 1 || bindings[0].ModelID != "claude-opus" {
			t.Fatalf("GetRoleBindings = %+v, err = %v", bindings, err)
		}
		bBindings, err := h.Store.GetRoleBindings(ctx, ownerB)
		if err != nil || len(bBindings) != 0 {
			t.Fatalf("ownerB bindings = %+v, err = %v", bBindings, err)
		}

		if err := h.Store.DeleteModelEndpoint(ctx, ownerB, ep.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-tenant DeleteModelEndpoint err = %v", err)
		}
		if err := h.Store.DeleteModelEndpoint(ctx, ownerA, ep.ID); err != nil {
			t.Fatalf("DeleteModelEndpoint: %v", err)
		}
		afterDelBindings, err := h.Store.GetRoleBindings(ctx, ownerA)
		if err != nil || len(afterDelBindings) != 0 {
			t.Fatalf("expected cascade delete on role_bindings, got %+v err=%v", afterDelBindings, err)
		}
	})

	t.Run("AgentsDefaultSessionRaceAndTaints", func(t *testing.T) {
		h := open(t)
		ctx := context.Background()
		const (
			ownerA = domain.OwnerID("owner-a")
			ownerB = domain.OwnerID("owner-b")
		)

		agent, err := h.Store.CreateAgent(ctx, domain.Agent{
			OwnerID:        ownerA,
			Name:           "Ada",
			Instructions:   "Be direct.",
			DefaultModelID: "m1",
			SandboxDriver:  "local",
			CodingDriver:   "builtin",
		})
		if err != nil {
			t.Fatalf("CreateAgent: %v", err)
		}
		agent.Instructions = "Be concise."
		updated, err := h.Store.UpdateAgent(ctx, agent)
		if err != nil || updated.Instructions != "Be concise." {
			t.Fatalf("UpdateAgent = %+v, err = %v", updated, err)
		}
		if _, err := h.Store.GetAgent(ctx, ownerB, agent.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-tenant GetAgent err = %v", err)
		}
		if _, err := h.Store.OpenDefaultSession(ctx, ownerB, agent.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-tenant OpenDefaultSession err = %v", err)
		}

		const workers = 16
		sessionIDs := make([]domain.SessionID, workers)
		errs := make([]error, workers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(workers)
		for i := range workers {
			go func(idx int) {
				defer wg.Done()
				<-start
				sess, oErr := h.Store.OpenDefaultSession(ctx, ownerA, agent.ID)
				sessionIDs[idx] = sess.ID
				errs[idx] = oErr
			}(i)
		}
		close(start)
		wg.Wait()

		for i := range workers {
			if errs[i] != nil {
				t.Fatalf("worker %d OpenDefaultSession error: %v", i, errs[i])
			}
			if sessionIDs[i] == "" || sessionIDs[i] != sessionIDs[0] {
				t.Fatalf("worker %d got session %q, want %q", i, sessionIDs[i], sessionIDs[0])
			}
		}

		hist, err := h.Store.CreateSession(ctx, ownerA, agent.ID)
		if err != nil || hist.IsDefault || hist.ID == sessionIDs[0] {
			t.Fatalf("CreateSession = %+v, err = %v", hist, err)
		}

		s1, err := h.Store.UpdateSessionTaints(ctx, ownerA, sessionIDs[0], domain.TaintExternalWeb)
		if err != nil || !s1.Taints.Has(domain.TaintExternalWeb) {
			t.Fatalf("UpdateSessionTaints 1 = %+v, err = %v", s1, err)
		}
		s2, err := h.Store.UpdateSessionTaints(ctx, ownerA, sessionIDs[0], domain.TaintExternalFile)
		if err != nil || !s2.Taints.Has(domain.TaintExternalWeb) || !s2.Taints.Has(domain.TaintExternalFile) {
			t.Fatalf("UpdateSessionTaints monotonic union failed: %v err=%v", s2.Taints, err)
		}
		if _, err := h.Store.GetSession(ctx, ownerB, sessionIDs[0]); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-tenant GetSession err = %v", err)
		}
	})

	t.Run("IdempotentMessagesDualTrackCheckpointsAndCursors", func(t *testing.T) {
		h := open(t)
		ctx := context.Background()
		const (
			ownerA = domain.OwnerID("owner-a")
			ownerB = domain.OwnerID("owner-b")
		)

		agent, err := h.Store.CreateAgent(ctx, domain.Agent{OwnerID: ownerA, Name: "Bot"})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := h.Store.OpenDefaultSession(ctx, ownerA, agent.ID)
		if err != nil {
			t.Fatal(err)
		}

		res1, err := h.Store.AcceptUserMessage(ctx, store.AcceptMessageParams{
			OwnerID:        ownerA,
			SessionID:      sess.ID,
			IdempotencyKey: "idem-1",
			Parts:          []domain.ContentPart{{Kind: domain.ContentText, Text: "Hello Philo"}},
			Metadata:       map[string]string{"client": "desktop"},
		})
		if err != nil {
			t.Fatalf("AcceptUserMessage 1: %v", err)
		}
		if res1.Replayed || res1.Message.Seq != 1 || res1.Event.Cursor != 1 || res1.InboxEvent.Kind != "user_message" {
			t.Fatalf("unexpected res1: %+v", res1)
		}

		replay, err := h.Store.AcceptUserMessage(ctx, store.AcceptMessageParams{
			OwnerID:        ownerA,
			SessionID:      sess.ID,
			IdempotencyKey: "idem-1",
			Parts:          []domain.ContentPart{{Kind: domain.ContentText, Text: "Hello Philo"}},
		})
		if err != nil {
			t.Fatalf("AcceptUserMessage replay: %v", err)
		}
		if !replay.Replayed || replay.TurnID != res1.TurnID || replay.Message.ID != res1.Message.ID {
			t.Fatalf("replay mismatch: %+v vs %+v", replay, res1)
		}

		if _, err := h.Store.AcceptUserMessage(ctx, store.AcceptMessageParams{
			OwnerID:        ownerA,
			SessionID:      sess.ID,
			IdempotencyKey: "idem-1",
			Parts:          []domain.ContentPart{{Kind: domain.ContentText, Text: "Different text"}},
		}); !errors.Is(err, domain.ErrIdempotencyConflict) {
			t.Fatalf("expected ErrIdempotencyConflict, got %v", err)
		}

		if _, err := h.Store.AcceptUserMessage(ctx, store.AcceptMessageParams{
			OwnerID:        ownerB,
			SessionID:      sess.ID,
			IdempotencyKey: "idem-b",
			Parts:          []domain.ContentPart{{Kind: domain.ContentText, Text: "Cross tenant"}},
		}); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-tenant AcceptUserMessage err = %v", err)
		}

		asst, err := h.Store.CreateAssistantMessage(ctx, domain.Message{
			OwnerID:   ownerA,
			SessionID: sess.ID,
			TurnID:    res1.TurnID,
		})
		if err != nil || asst.Seq != 2 || asst.Status != domain.MessageStatusStreaming {
			t.Fatalf("CreateAssistantMessage = %+v, err = %v", asst, err)
		}

		dualParts := []domain.ContentPart{
			{
				Kind: domain.ContentThinking,
				Thinking: &domain.ThinkingPart{
					Summary:       "Checked store invariants",
					SourceDialect: domain.DialectAnthropicMessages,
					UpstreamModel: "claude-opus",
					OpaqueToken:   []byte("sig-opaque-bytes"),
				},
			},
			{
				Kind:     domain.ContentToolCall,
				ToolCall: &domain.ToolCallPart{CallID: "call-1", Name: "memory_read", ArgumentsJSON: `{"path":"/memories/user.md"}`},
			},
			{
				Kind:       domain.ContentToolResult,
				ToolResult: &domain.ToolResultPart{CallID: "call-1", Name: "memory_read", Output: "ok", ByteSize: 2},
			},
			{
				Kind: domain.ContentText,
				Text: "All systems operational.",
			},
		}
		doneMsg, err := h.Store.CompleteAssistantMessage(ctx, ownerA, sess.ID, asst.ID, dualParts, "claude-opus", map[string]string{"dialect": "anthropic-messages"})
		if err != nil {
			t.Fatalf("CompleteAssistantMessage: %v", err)
		}
		if doneMsg.Seq != 2 || doneMsg.Status != domain.MessageStatusComplete || !bytes.Equal(doneMsg.Parts[0].Thinking.OpaqueToken, []byte("sig-opaque-bytes")) {
			t.Fatalf("doneMsg = %+v", doneMsg)
		}

		asstErr, err := h.Store.CreateAssistantMessage(ctx, domain.Message{OwnerID: ownerA, SessionID: sess.ID})
		if err != nil {
			t.Fatal(err)
		}
		failedMsg, err := h.Store.FailAssistantMessage(ctx, ownerA, sess.ID, asstErr.ID, domain.MessageStatusCanceled,
			[]domain.ContentPart{{Kind: domain.ContentText, Text: "partial"}},
			domain.ErrorDetail{Code: "canceled", Message: "user canceled"},
		)
		if err != nil || failedMsg.Status != domain.MessageStatusCanceled || failedMsg.Error == nil || failedMsg.Error.Code != "canceled" {
			t.Fatalf("FailAssistantMessage = %+v, err = %v", failedMsg, err)
		}

		msgs, err := h.Store.ListMessages(ctx, ownerA, sess.ID, 0, 10)
		if err != nil || len(msgs) != 3 || msgs[0].Seq != 1 || msgs[1].Seq != 2 || msgs[2].Seq != 3 {
			t.Fatalf("ListMessages = %+v, err = %v", msgs, err)
		}

		cp, err := h.Store.SaveCompactionCheckpoint(ctx, domain.CompactionCheckpoint{
			SessionID:         sess.ID,
			OwnerID:           ownerA,
			CoveredThroughSeq: 2,
			SummaryMarkdown:   "## Summary\nGreeted Philo.",
			ActiveFactsJSON:   `{"greeted":true}`,
		})
		if err != nil {
			t.Fatalf("SaveCompactionCheckpoint: %v", err)
		}
		gotCP, err := h.Store.GetLatestCompactionCheckpoint(ctx, ownerA, sess.ID)
		if err != nil || gotCP.ID != cp.ID || gotCP.CoveredThroughSeq != 2 {
			t.Fatalf("GetLatestCompactionCheckpoint = %+v, err = %v", gotCP, err)
		}
		sessAfterCP, err := h.Store.GetSession(ctx, ownerA, sess.ID)
		if err != nil || sessAfterCP.ActiveCheckpointSeq != 2 {
			t.Fatalf("ActiveCheckpointSeq = %d, err = %v", sessAfterCP.ActiveCheckpointSeq, err)
		}

		for i := 2; i <= 4; i++ {
			evt, aErr := h.Store.AppendBusinessEvent(ctx, ownerA, sess.ID, fmt.Sprintf("evt.%d", i), []byte(`{"ok":true}`))
			if aErr != nil || evt.Cursor != int64(i) {
				t.Fatalf("AppendBusinessEvent %d = %+v, err = %v", i, evt, aErr)
			}
		}

		if err := h.Store.PruneBusinessEventsBefore(ctx, ownerA, sess.ID, 3); err != nil {
			t.Fatalf("PruneBusinessEventsBefore: %v", err)
		}
		if _, err := h.Store.ListBusinessEventsAfter(ctx, ownerA, sess.ID, 1, 10); !errors.Is(err, domain.ErrCursorExpired) {
			t.Fatalf("afterCursor=1 err = %v, want ErrCursorExpired", err)
		}
		if _, err := h.Store.ListBusinessEventsAfter(ctx, ownerA, sess.ID, 2, 10); !errors.Is(err, domain.ErrCursorExpired) {
			t.Fatalf("afterCursor=2 err = %v, want ErrCursorExpired", err)
		}
		retainedFrom3, err := h.Store.ListBusinessEventsAfter(ctx, ownerA, sess.ID, 3, 10)
		if err != nil || len(retainedFrom3) != 1 || retainedFrom3[0].Cursor != 4 {
			t.Fatalf("afterCursor=3 = %+v, err = %v", retainedFrom3, err)
		}
		retainedAll, err := h.Store.ListBusinessEventsAfter(ctx, ownerA, sess.ID, 0, 10)
		if err != nil || len(retainedAll) != 2 || retainedAll[0].Cursor != 3 || retainedAll[1].Cursor != 4 {
			t.Fatalf("afterCursor=0 = %+v, err = %v", retainedAll, err)
		}
	})

	t.Run("SessionLeaseRaceRunsInboxAndTimers", func(t *testing.T) {
		h := open(t)
		ctx := context.Background()
		const (
			ownerA = domain.OwnerID("owner-a")
			ownerB = domain.OwnerID("owner-b")
		)

		agent, err := h.Store.CreateAgent(ctx, domain.Agent{OwnerID: ownerA, Name: "Runner"})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := h.Store.OpenDefaultSession(ctx, ownerA, agent.ID)
		if err != nil {
			t.Fatal(err)
		}

		baseNow := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
		const contenders = 16
		var wins atomic.Int32
		var heldErrs atomic.Int32
		var winningLease domain.SessionLease
		var winMu sync.Mutex

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(contenders)
		for i := range contenders {
			go func(idx int) {
				defer wg.Done()
				<-start
				holder := "worker-" + strconv.Itoa(idx)
				lease, cErr := h.Store.ClaimSessionLease(ctx, sess.ID, holder, domain.RunID("run-"+strconv.Itoa(idx)), 30*time.Second, baseNow)
				switch {
				case cErr == nil:
					wins.Add(1)
					winMu.Lock()
					winningLease = lease
					winMu.Unlock()
				case errors.Is(cErr, domain.ErrLeaseHeld):
					heldErrs.Add(1)
				default:
					t.Errorf("worker %d unexpected lease error: %v", idx, cErr)
				}
			}(i)
		}
		close(start)
		wg.Wait()

		if wins.Load() != 1 || heldErrs.Load() != contenders-1 {
			t.Fatalf("lease race wins=%d held=%d, want 1 and %d", wins.Load(), heldErrs.Load(), contenders-1)
		}
		if winningLease.Epoch != 1 {
			t.Fatalf("winning epoch = %d, want 1", winningLease.Epoch)
		}

		renewed, err := h.Store.RenewSessionLease(ctx, sess.ID, winningLease.HolderID, winningLease.Epoch, 60*time.Second, baseNow.Add(10*time.Second))
		if err != nil || renewed.Epoch != 1 || !renewed.ExpiresAt.Equal(baseNow.Add(70*time.Second)) {
			t.Fatalf("RenewSessionLease = %+v, err = %v", renewed, err)
		}
		if _, err := h.Store.RenewSessionLease(ctx, sess.ID, "other-worker", winningLease.Epoch, 60*time.Second, baseNow.Add(10*time.Second)); !errors.Is(err, domain.ErrLeaseHeld) {
			t.Fatalf("wrong-holder RenewSessionLease err = %v", err)
		}

		takeover, err := h.Store.ClaimSessionLease(ctx, sess.ID, "worker-takeover", "run-takeover", 30*time.Second, baseNow.Add(71*time.Second))
		if err != nil || takeover.Epoch != 2 {
			t.Fatalf("expired takeover = %+v, err = %v", takeover, err)
		}
		if err := h.Store.ReleaseSessionLease(ctx, sess.ID, winningLease.HolderID, 1); !errors.Is(err, domain.ErrLeaseHeld) {
			t.Fatalf("stale release err = %v, want ErrLeaseHeld", err)
		}
		if err := h.Store.ReleaseSessionLease(ctx, sess.ID, "worker-takeover", 2); err != nil {
			t.Fatalf("ReleaseSessionLease: %v", err)
		}
		afterRelease, err := h.Store.ClaimSessionLease(ctx, sess.ID, "worker-after", "run-after", 30*time.Second, baseNow.Add(72*time.Second))
		if err != nil || afterRelease.Epoch != 3 {
			t.Fatalf("claim after release = %+v, err = %v", afterRelease, err)
		}

		e1, err := h.Store.EnqueueInboxEvent(ctx, domain.InboxEvent{
			OwnerID:     ownerA,
			SessionID:   sess.ID,
			Kind:        "timer_fire",
			DedupKey:    "timer:t1:100",
			PayloadJSON: []byte(`{"prompt":"check"}`),
			AvailableAt: baseNow,
		})
		if err != nil {
			t.Fatalf("EnqueueInboxEvent: %v", err)
		}
		e1Dup, err := h.Store.EnqueueInboxEvent(ctx, domain.InboxEvent{
			OwnerID:     ownerA,
			SessionID:   sess.ID,
			Kind:        "timer_fire",
			DedupKey:    "timer:t1:100",
			PayloadJSON: []byte(`{"prompt":"check"}`),
			AvailableAt: baseNow,
		})
		if err != nil || e1Dup.ID != e1.ID {
			t.Fatalf("dedup inbox event = %+v, want ID %q (err=%v)", e1Dup, e1.ID, err)
		}

		claimed, err := h.Store.ClaimDueInboxEvents(ctx, "w1", 10, 15*time.Second, baseNow)
		if err != nil || len(claimed) != 1 || claimed[0].ID != e1.ID {
			t.Fatalf("ClaimDueInboxEvents = %+v, err = %v", claimed, err)
		}
		claimedAgain, err := h.Store.ClaimDueInboxEvents(ctx, "w2", 10, 15*time.Second, baseNow.Add(5*time.Second))
		if err != nil || len(claimedAgain) != 0 {
			t.Fatalf("expected 0 while claim active, got %+v err=%v", claimedAgain, err)
		}
		reclaimed, err := h.Store.ClaimDueInboxEvents(ctx, "w2", 10, 15*time.Second, baseNow.Add(16*time.Second))
		if err != nil || len(reclaimed) != 1 || reclaimed[0].ID != e1.ID {
			t.Fatalf("expected expired claim recovery, got %+v err=%v", reclaimed, err)
		}
		if err := h.Store.CompleteInboxEvent(ctx, e1.ID, "w2"); err != nil {
			t.Fatalf("CompleteInboxEvent: %v", err)
		}
		afterComplete, err := h.Store.ClaimDueInboxEvents(ctx, "w3", 10, 15*time.Second, baseNow.Add(60*time.Second))
		if err != nil || len(afterComplete) != 0 {
			t.Fatalf("completed inbox event re-claimed: %+v err=%v", afterComplete, err)
		}

		run, err := h.Store.CreateRun(ctx, domain.Run{
			OwnerID:        ownerA,
			SessionID:      sess.ID,
			TriggerEventID: e1.ID,
		})
		if err != nil || run.State != domain.RunQueued {
			t.Fatalf("CreateRun = %+v, err = %v", run, err)
		}
		if _, err := h.Store.TransitionRunState(ctx, ownerA, run.ID, domain.RunCompleted, nil, baseNow); !errors.Is(err, domain.ErrInvalidTransition) {
			t.Fatalf("illegal Queued->Completed err = %v, want ErrInvalidTransition", err)
		}
		run, err = h.Store.TransitionRunState(ctx, ownerA, run.ID, domain.RunStreaming, nil, baseNow.Add(time.Second))
		if err != nil || run.State != domain.RunStreaming {
			t.Fatalf("Queued->Streaming = %+v, err = %v", run, err)
		}
		run, err = h.Store.TransitionRunState(ctx, ownerA, run.ID, domain.RunCompleted, nil, baseNow.Add(2*time.Second))
		if err != nil || run.State != domain.RunCompleted || run.CompletedAt == nil {
			t.Fatalf("Streaming->Completed = %+v, err = %v", run, err)
		}
		if _, err := h.Store.GetRun(ctx, ownerB, run.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-tenant GetRun err = %v", err)
		}

		tm, err := h.Store.UpsertTimer(ctx, domain.Timer{
			OwnerID:    ownerA,
			SessionID:  sess.ID,
			Name:       "morning-digest",
			CronExpr:   "0 9 * * *",
			NextFireAt: baseNow,
			Prompt:     "Summarize inbox.",
			Enabled:    true,
		})
		if err != nil {
			t.Fatalf("UpsertTimer: %v", err)
		}
		dueTimers, err := h.Store.ClaimDueTimers(ctx, "tw1", 10, 20*time.Second, baseNow)
		if err != nil || len(dueTimers) != 1 || dueTimers[0].ID != tm.ID {
			t.Fatalf("ClaimDueTimers = %+v, err = %v", dueTimers, err)
		}
		nextFire := baseNow.Add(24 * time.Hour)
		if err := h.Store.CompleteTimerFire(ctx, tm.ID, "tw1", baseNow, nextFire, true); err != nil {
			t.Fatalf("CompleteTimerFire: %v", err)
		}
		timers, err := h.Store.ListTimers(ctx, ownerA, sess.ID)
		if err != nil || len(timers) != 1 || timers[0].LastFiredAt == nil || !timers[0].NextFireAt.Equal(nextFire) {
			t.Fatalf("ListTimers = %+v, err = %v", timers, err)
		}
	})

	t.Run("ApprovalsAndHandTasks", func(t *testing.T) {
		h := open(t)
		ctx := context.Background()
		const (
			ownerA = domain.OwnerID("owner-a")
			ownerB = domain.OwnerID("owner-b")
		)

		agent, err := h.Store.CreateAgent(ctx, domain.Agent{OwnerID: ownerA, Name: "Operator"})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := h.Store.OpenDefaultSession(ctx, ownerA, agent.ID)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

		ap1, err := h.Store.CreateApproval(ctx, domain.Approval{
			OwnerID:        ownerA,
			SessionID:      sess.ID,
			RunID:          "run-1",
			MessageID:      "msg-1",
			ToolCallID:     "tc-1",
			ToolName:       "shell_exec",
			ActionSummary:  "Deploy staging",
			ArgumentsJSON:  `{"env":"staging"}`,
			ArgumentsHash:  "hash-1",
			RequesterActor: "actor-a",
		})
		if err != nil {
			t.Fatalf("CreateApproval: %v", err)
		}

		oldCard, newCard, err := h.Store.InvalidateAndReplaceApproval(ctx, ownerA, ap1.ID, domain.Approval{
			ToolCallID:    "tc-1",
			ToolName:      "shell_exec",
			ActionSummary: "Deploy canary",
			ArgumentsJSON: `{"env":"canary"}`,
			ArgumentsHash: "hash-2",
		}, now.Add(time.Minute))
		if err != nil {
			t.Fatalf("InvalidateAndReplaceApproval: %v", err)
		}
		if oldCard.Status != domain.ApprovalInvalidated || oldCard.ReplacedBy == nil || *oldCard.ReplacedBy != newCard.ID {
			t.Fatalf("oldCard = %+v, want invalidated -> %s", oldCard, newCard.ID)
		}
		if newCard.Status != domain.ApprovalPending {
			t.Fatalf("newCard status = %s, want pending", newCard.Status)
		}

		if _, err := h.Store.DecideApproval(ctx, ownerA, oldCard.ID, domain.ApprovalApproved, "actor-a", now.Add(2*time.Minute)); !errors.Is(err, domain.ErrInvalidTransition) {
			t.Fatalf("deciding invalidated card err = %v, want ErrInvalidTransition", err)
		}
		if _, err := h.Store.DecideApproval(ctx, ownerB, newCard.ID, domain.ApprovalApproved, "actor-b", now.Add(2*time.Minute)); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-tenant DecideApproval err = %v, want ErrNotFound", err)
		}

		approved, err := h.Store.DecideApproval(ctx, ownerA, newCard.ID, domain.ApprovalApproved, "actor-a", now.Add(2*time.Minute))
		if err != nil || approved.Status != domain.ApprovalApproved || approved.DecidedBy != "actor-a" || approved.DecidedAt == nil {
			t.Fatalf("DecideApproval approved = %+v, err = %v", approved, err)
		}
		executed, err := h.Store.DecideApproval(ctx, ownerA, newCard.ID, domain.ApprovalExecuted, "actor-a", now.Add(3*time.Minute))
		if err != nil || executed.Status != domain.ApprovalExecuted {
			t.Fatalf("DecideApproval executed = %+v, err = %v", executed, err)
		}

		list, err := h.Store.ListApprovals(ctx, ownerA, sess.ID)
		if err != nil || len(list) != 2 {
			t.Fatalf("ListApprovals = %+v, err = %v", list, err)
		}

		ht, err := h.Store.UpsertHandTask(ctx, domain.HandTask{
			OwnerID:        ownerA,
			SessionID:      sess.ID,
			RunID:          "run-1",
			Slot:           "coding",
			Driver:         "local-sandbox",
			ExternalTaskID: "ext-1",
			Status:         domain.HandTaskRunning,
			Summary:        "Running unit tests",
		})
		if err != nil {
			t.Fatalf("UpsertHandTask: %v", err)
		}
		ht.Status = domain.HandTaskCompleted
		ht.LastCursor = "c-42"
		ht.ResultJSON = `{"passed":true}`
		ht, err = h.Store.UpsertHandTask(ctx, ht)
		if err != nil || ht.Status != domain.HandTaskCompleted || ht.LastCursor != "c-42" {
			t.Fatalf("UpsertHandTask update = %+v, err = %v", ht, err)
		}
		if _, err := h.Store.GetHandTask(ctx, ownerB, ht.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-tenant GetHandTask err = %v", err)
		}
		tasks, err := h.Store.ListHandTasks(ctx, ownerA, sess.ID)
		if err != nil || len(tasks) != 1 {
			t.Fatalf("ListHandTasks = %+v, err = %v", tasks, err)
		}
	})

	t.Run("MemoryLayersPathSafetyAndHybridRRFSearch", func(t *testing.T) {
		h := open(t)
		ctx := context.Background()
		const (
			ownerA = domain.OwnerID("owner-a")
			ownerB = domain.OwnerID("owner-b")
		)

		agentA, err := h.Store.CreateAgent(ctx, domain.Agent{OwnerID: ownerA, Name: "Scholar"})
		if err != nil {
			t.Fatal(err)
		}
		agentA2, err := h.Store.CreateAgent(ctx, domain.Agent{OwnerID: ownerA, Name: "OtherAgent"})
		if err != nil {
			t.Fatal(err)
		}
		agentB, err := h.Store.CreateAgent(ctx, domain.Agent{OwnerID: ownerB, Name: "TenantB"})
		if err != nil {
			t.Fatal(err)
		}

		for _, badPath := range []string{"/memories/../etc/passwd", "/memories-evil/a.md", "/memories/", `C:\memories\a.md`} {
			if _, err := h.Store.PutMemoryFile(ctx, domain.MemoryFile{
				Path:    badPath,
				OwnerID: ownerA,
				AgentID: agentA.ID,
				Layer:   domain.MemorySemantic,
				Content: "bad",
			}); !errors.Is(err, domain.ErrInvalidInput) {
				t.Fatalf("bad path %q err = %v, want ErrInvalidInput", badPath, err)
			}
		}

		mf1, err := h.Store.PutMemoryFile(ctx, domain.MemoryFile{
			Path:    "/memories//facts/database.md",
			OwnerID: ownerA,
			AgentID: agentA.ID,
			Layer:   domain.MemorySemantic,
			Content: "v1",
		})
		if err != nil || mf1.Path != "/memories/facts/database.md" || mf1.Version != 1 {
			t.Fatalf("PutMemoryFile v1 = %+v, err = %v", mf1, err)
		}
		mf2, err := h.Store.PutMemoryFile(ctx, domain.MemoryFile{
			Path:    "/memories/facts/database.md",
			OwnerID: ownerA,
			AgentID: agentA.ID,
			Layer:   domain.MemorySemantic,
			Content: "v2",
		})
		if err != nil || mf2.Version != 2 {
			t.Fatalf("PutMemoryFile v2 = %+v, err = %v", mf2, err)
		}
		if _, err := h.Store.PutMemoryFile(ctx, domain.MemoryFile{
			Path:    "/memories/working/scratch.md",
			OwnerID: ownerA,
			AgentID: agentA.ID,
			Layer:   domain.MemoryWorking,
			Content: "active task",
		}); err != nil {
			t.Fatal(err)
		}

		semanticFiles, err := h.Store.ListMemoryFiles(ctx, ownerA, agentA.ID, domain.MemorySemantic)
		if err != nil || len(semanticFiles) != 1 || semanticFiles[0].Version != 2 {
			t.Fatalf("ListMemoryFiles semantic = %+v, err = %v", semanticFiles, err)
		}

		chunks := []domain.MemoryChunk{
			{
				ID:            "chunk-both",
				ChunkIndex:    0,
				ContextPrefix: "Architecture preferences",
				Content:       "Postgres pgvector replication and WAL durability",
				Embedding:     []float32{1.0, 0.0, 0.0, 0.0, 0.0},
			},
			{
				ID:            "chunk-vec-only",
				ChunkIndex:    1,
				ContextPrefix: "Storage engine",
				Content:       "B-tree pages and MVCC snapshots",
				Embedding:     []float32{0.92, 0.39, 0.0, 0.0, 0.0},
			},
			{
				ID:            "chunk-lex-only",
				ChunkIndex:    2,
				ContextPrefix: "Ops runbook",
				Content:       "Postgres backup verification checklist",
				Embedding:     []float32{0.0, 1.0, 0.0, 0.0, 0.0},
			},
		}
		if err := h.Store.ReplaceMemoryChunksForFile(ctx, ownerA, agentA.ID, "/memories/facts/database.md", domain.MemorySemantic, chunks); err != nil {
			t.Fatalf("ReplaceMemoryChunksForFile: %v", err)
		}

		if err := h.Store.ReplaceMemoryChunksForFile(ctx, ownerB, agentB.ID, "/memories/facts/database.md", domain.MemorySemantic, []domain.MemoryChunk{
			{
				ID:        "chunk-tenant-b",
				Content:   "Postgres pgvector replication secret tenant B",
				Embedding: []float32{1.0, 0.0, 0.0, 0.0, 0.0},
			},
		}); err != nil {
			t.Fatal(err)
		}

		adversarialQuery := `"unclosed * NEAR/3 (OR AND NOT) col:val ^boost -neg ??? :: Postgres replication`
		lexHits, err := h.Store.SearchMemoryChunks(ctx, ownerA, agentA.ID, adversarialQuery, nil, 10)
		if err != nil {
			t.Fatalf("adversarial lexical SearchMemoryChunks failed: %v", err)
		}
		if len(lexHits) < 2 || lexHits[0].Chunk.ID != "chunk-both" {
			t.Fatalf("expected chunk-both top lexical match, got %+v", lexHits)
		}

		punctHits, err := h.Store.SearchMemoryChunks(ctx, ownerA, agentA.ID, "*** ::: ??? ()", nil, 10)
		if err != nil || len(punctHits) != 0 {
			t.Fatalf("punctuation-only SearchMemoryChunks = %+v, err = %v", punctHits, err)
		}

		hybridHits, err := h.Store.SearchMemoryChunks(ctx, ownerA, agentA.ID, "Postgres replication", []float32{1.0, 0.0, 0.0, 0.0, 0.0}, 10)
		if err != nil {
			t.Fatalf("hybrid SearchMemoryChunks: %v", err)
		}
		if len(hybridHits) != 3 {
			t.Fatalf("expected 3 hybrid hits, got %d: %+v", len(hybridHits), hybridHits)
		}
		top := hybridHits[0]
		if top.Chunk.ID != "chunk-both" || top.LexicalRank != 1 || top.VectorRank != 1 {
			t.Fatalf("unexpected top hybrid hit: %+v", top)
		}
		wantRRF := 2.0 / 61.0
		if math.Abs(top.RRFScore-wantRRF) > 1e-9 {
			t.Fatalf("top RRFScore = %v, want %v", top.RRFScore, wantRRF)
		}

		isolatedHits, err := h.Store.SearchMemoryChunks(ctx, ownerA, agentA2.ID, "Postgres replication", []float32{1.0, 0.0, 0.0, 0.0, 0.0}, 10)
		if err != nil || len(isolatedHits) != 0 {
			t.Fatalf("cross-agent search leaked hits: %+v err=%v", isolatedHits, err)
		}

		if err := h.Store.DeleteMemoryFile(ctx, ownerA, agentA.ID, "/memories/facts/database.md"); err != nil {
			t.Fatalf("DeleteMemoryFile: %v", err)
		}
		afterDeleteHits, err := h.Store.SearchMemoryChunks(ctx, ownerA, agentA.ID, "Postgres", []float32{1.0, 0.0, 0.0, 0.0, 0.0}, 10)
		if err != nil || len(afterDeleteHits) != 0 {
			t.Fatalf("deleted file chunks still searchable: %+v err=%v", afterDeleteHits, err)
		}
	})
}

func RunLeaseAppendBenchmark(b *testing.B, st store.Store) {
	b.Helper()
	ctx := context.Background()
	const owner = domain.OwnerID("bench-owner")

	agent, err := st.CreateAgent(ctx, domain.Agent{OwnerID: owner, Name: "BenchAgent"})
	if err != nil {
		b.Fatal(err)
	}
	sess, err := st.OpenDefaultSession(ctx, owner, agent.ID)
	if err != nil {
		b.Fatal(err)
	}

	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	lease, err := st.ClaimSessionLease(ctx, sess.ID, "bench-worker", "bench-run", time.Hour, now)
	if err != nil {
		b.Fatal(err)
	}
	parts := []domain.ContentPart{{Kind: domain.ContentText, Text: "benchmark turn payload"}}
	eventPayload := []byte(`{"delta":"ok"}`)

	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		tick := now.Add(time.Duration(i) * time.Millisecond)
		if _, err := st.RenewSessionLease(ctx, sess.ID, "bench-worker", lease.Epoch, time.Hour, tick); err != nil {
			b.Fatal(err)
		}
		if _, err := st.AcceptUserMessage(ctx, store.AcceptMessageParams{
			OwnerID:        owner,
			SessionID:      sess.ID,
			IdempotencyKey: "bench-idem-" + strconv.Itoa(i),
			PayloadHash:    "fixed-bench-hash",
			Parts:          parts,
		}); err != nil {
			b.Fatal(err)
		}
		if _, err := st.AppendBusinessEvent(ctx, owner, sess.ID, "run.step", eventPayload); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()

	finalSess, err := st.GetSession(ctx, owner, sess.ID)
	if err != nil {
		b.Fatal(err)
	}
	if wantHW := int64(2 * b.N); finalSess.HighWater != wantHW {
		b.Fatalf("final HighWater = %d, want %d", finalSess.HighWater, wantHW)
	}
}
