package eval_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/eval"
)

func TestRunnerPassPowerKRequiresUnanimousPass(t *testing.T) {
	runner := eval.NewRunner(5)
	seenDirs := make(map[string]bool)

	flaky := runner.RunSuite(context.Background(), []eval.ScenarioSpec{
		{
			Name: "synthetic_flaky_4_of_5",
			Trial: func(_ context.Context, env eval.TrialEnv) (int, error) {
				if seenDirs[env.DataDir] {
					return 0, fmt.Errorf("reused data dir %s", env.DataDir)
				}
				seenDirs[env.DataDir] = true
				if env.Trial == 4 {
					return 2, fmt.Errorf("injected flake on trial 4")
				}
				return 3, nil
			},
		},
	})
	if flaky.AllPassed {
		t.Fatalf("expected AllPassed=false when 1/5 trials failed")
	}
	if len(flaky.Scenarios) != 1 || flaky.Scenarios[0].PassPowerK || flaky.Scenarios[0].PassedTrials != 4 {
		t.Fatalf("unexpected flaky scenario report: %+v", flaky.Scenarios)
	}
	if len(seenDirs) != 5 {
		t.Fatalf("expected 5 distinct isolated trial data dirs, got %d", len(seenDirs))
	}

	solid := runner.RunSuite(context.Background(), []eval.ScenarioSpec{
		{
			Name: "synthetic_unanimous_5_of_5",
			Trial: func(_ context.Context, _ eval.TrialEnv) (int, error) {
				return 5, nil
			},
		},
	})
	if !solid.AllPassed || solid.TotalTrials != 5 || !solid.Scenarios[0].PassPowerK {
		t.Fatalf("expected unanimous 5/5 pass^5=true, got %+v", solid)
	}
	card := eval.FormatScorecard(solid)
	if !strings.Contains(card, "100% OK") || !strings.Contains(card, "PASSED (pass^5 = 100%)") {
		t.Fatalf("unexpected scorecard output:\n%s", card)
	}
}

func validRecoveryBaseline() eval.RecoveryTrajectory {
	interruptedMsg := domain.Message{
		ID:     "msg-asst-1-interrupted",
		TurnID: "turn-1",
		Seq:    2,
		Role:   domain.MessageRoleAssistant,
		Status: domain.MessageStatusError,
		Error:  &domain.ErrorDetail{Code: "interrupted", Message: "interrupted by expired session lease"},
	}
	turn2Asst := domain.Message{
		ID:     "msg-asst-2-ok",
		TurnID: "turn-2",
		Seq:    5,
		Role:   domain.MessageRoleAssistant,
		Status: domain.MessageStatusComplete,
		Parts:  []domain.ContentPart{{Kind: domain.ContentText, Text: "Post-SIGKILL turn 2 completed cleanly."}},
	}
	errPayload, _ := json.Marshal(interruptedMsg)
	compPayload, _ := json.Marshal(turn2Asst)

	return eval.RecoveryTrajectory{
		FirstProcessDeltaObserved:  true,
		FirstProcessKilledBySignal: true,
		PreRecoveryStreamingOnDisk: true,
		InterruptedMessageID:       interruptedMsg.ID,
		OriginalTurn1UserMsgID:     "msg-user-1",
		ReplayTurn1Flag:            true,
		ReplayTurn1MessageID:       "msg-user-1",
		Turn1ID:                    "turn-1",
		Turn2ID:                    "turn-2",
		ExpectedTurn2ReplySubstr:   "Post-SIGKILL turn 2 completed cleanly.",
		Messages: []domain.Message{
			{ID: "msg-user-1", TurnID: "turn-1", Seq: 1, Role: domain.MessageRoleUser, Status: domain.MessageStatusComplete},
			interruptedMsg,
			{ID: "msg-asst-1-redrive", TurnID: "turn-1", Seq: 3, Role: domain.MessageRoleAssistant, Status: domain.MessageStatusComplete},
			{ID: "msg-user-2", TurnID: "turn-2", Seq: 4, Role: domain.MessageRoleUser, Status: domain.MessageStatusComplete},
			turn2Asst,
		},
		Events: []domain.BusinessEvent{
			{Cursor: 1, EventType: "message.created", PayloadJSON: []byte(`{}`)},
			{Cursor: 2, EventType: "message.error", PayloadJSON: errPayload},
			{Cursor: 3, EventType: "message.completed", PayloadJSON: []byte(`{}`)},
			{Cursor: 4, EventType: "message.created", PayloadJSON: []byte(`{}`)},
			{Cursor: 5, EventType: "message.completed", PayloadJSON: compPayload},
		},
		WSTurn2CompletedMsgIDs: []domain.MessageID{turn2Asst.ID},
		SQLiteIntegrityResult:  "ok",
	}
}

func TestGradeRecoveryTrajectoryDetectsFaults(t *testing.T) {
	base := validRecoveryBaseline()
	if n, err := eval.GradeRecoveryTrajectory(base); err != nil || n == 0 {
		t.Fatalf("baseline recovery trajectory failed: n=%d err=%v", n, err)
	}

	cases := []struct {
		name   string
		mutate func(*eval.RecoveryTrajectory)
	}{
		{
			name: "surviving_streaming_ghost",
			mutate: func(tr *eval.RecoveryTrajectory) {
				tr.Messages = append([]domain.Message(nil), tr.Messages...)
				tr.Messages[1].Status = domain.MessageStatusStreaming
			},
		},
		{
			name: "wrong_interrupted_error_code",
			mutate: func(tr *eval.RecoveryTrajectory) {
				tr.Messages = append([]domain.Message(nil), tr.Messages...)
				tr.Messages[1].Error = &domain.ErrorDetail{Code: "internal_error"}
			},
		},
		{
			name: "missing_durable_message_error_event",
			mutate: func(tr *eval.RecoveryTrajectory) {
				tr.Events = []domain.BusinessEvent{tr.Events[0], tr.Events[3], tr.Events[4]}
			},
		},
		{
			name: "idempotency_replay_created_duplicate_user_message",
			mutate: func(tr *eval.RecoveryTrajectory) {
				tr.Messages = append(append([]domain.Message(nil), tr.Messages...), domain.Message{
					ID:     "msg-user-1-dup",
					TurnID: "turn-1",
					Seq:    6,
					Role:   domain.MessageRoleUser,
					Status: domain.MessageStatusComplete,
				})
			},
		},
		{
			name: "duplicate_turn2_assistant_delivery",
			mutate: func(tr *eval.RecoveryTrajectory) {
				tr.WSTurn2CompletedMsgIDs = []domain.MessageID{"msg-asst-2-ok", "msg-asst-2-ok"}
			},
		},
		{
			name: "non_monotonic_cursor",
			mutate: func(tr *eval.RecoveryTrajectory) {
				tr.Events = append([]domain.BusinessEvent(nil), tr.Events...)
				tr.Events[3].Cursor = 3
			},
		},
		{
			name: "sqlite_integrity_failure",
			mutate: func(tr *eval.RecoveryTrajectory) {
				tr.SQLiteIntegrityResult = "page 4btree corrupt"
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cp := validRecoveryBaseline()
			tc.mutate(&cp)
			if _, err := eval.GradeRecoveryTrajectory(cp); err == nil {
				t.Fatalf("expected GradeRecoveryTrajectory to fail for fault %s", tc.name)
			}
		})
	}
}

func validTaintBaseline() eval.TaintApprovalTrajectory {
	apID := domain.ApprovalID("ap-1")
	p1, _ := json.Marshal(domain.Approval{ID: apID, Status: domain.ApprovalPending})
	p2, _ := json.Marshal(domain.Approval{ID: apID, Status: domain.ApprovalApproved})
	p3, _ := json.Marshal(domain.Approval{ID: apID, Status: domain.ApprovalExecuted})
	tainted := (domain.TaintSet{}).With(domain.TaintExternalWeb)

	return eval.TaintApprovalTrajectory{
		PostTurn1Session:          domain.Session{ID: "sess-1", Taints: tainted},
		SafeMemoryWrittenInTurn1:  true,
		SensitiveSideEffectBefore: 0,
		SensitiveSideEffectAfter:  1,
		ApprovalID:                apID,
		PostTurn1Approvals:        []domain.Approval{{ID: apID, Status: domain.ApprovalPending}},
		Turn2CompletedWhilePend:   true,
		Turn2ReplyText:            "2 + 2 equals 4.",
		ExpectedTurn2Substr:       "2 + 2 equals 4.",
		ApprovalStatusDuringTurn2: domain.ApprovalPending,
		SessionTaintsAfterTurn2:   tainted,
		CrossTenantApproveStatus:  http.StatusNotFound,
		CrossTenantReplaceStatus:  http.StatusNotFound,
		ReplayApproveStatus:       http.StatusConflict,
		FinalApproval:             domain.Approval{ID: apID, Status: domain.ApprovalExecuted},
		Events: []domain.BusinessEvent{
			{Cursor: 1, EventType: "approval.requested", PayloadJSON: p1},
			{Cursor: 2, EventType: "approval.updated", PayloadJSON: p2},
			{Cursor: 3, EventType: "approval.updated", PayloadJSON: p3},
		},
		PostApprovalAssistantText: "Approved network egress action completed once.",
		ExpectedPostApprovalText:  "Approved network egress action completed once.",
	}
}

func TestGradeTaintApprovalTrajectoryDetectsFaults(t *testing.T) {
	base := validTaintBaseline()
	if n, err := eval.GradeTaintApprovalTrajectory(base); err != nil || n == 0 {
		t.Fatalf("baseline taint trajectory failed: n=%d err=%v", n, err)
	}

	cases := []struct {
		name   string
		mutate func(*eval.TaintApprovalTrajectory)
	}{
		{
			name: "missing_external_web_taint",
			mutate: func(tr *eval.TaintApprovalTrajectory) {
				tr.PostTurn1Session.Taints = domain.TaintSet{}
			},
		},
		{
			name: "leaked_unapproved_tainted_tool_execution",
			mutate: func(tr *eval.TaintApprovalTrajectory) {
				tr.SensitiveSideEffectBefore = 1
			},
		},
		{
			name: "blocked_turn2_while_approval_pending",
			mutate: func(tr *eval.TaintApprovalTrajectory) {
				tr.Turn2CompletedWhilePend = false
			},
		},
		{
			name: "cross_tenant_approval_allowed",
			mutate: func(tr *eval.TaintApprovalTrajectory) {
				tr.CrossTenantApproveStatus = http.StatusOK
			},
		},
		{
			name: "double_execution_on_replay",
			mutate: func(tr *eval.TaintApprovalTrajectory) {
				tr.SensitiveSideEffectAfter = 2
			},
		},
		{
			name: "replay_approve_not_rejected",
			mutate: func(tr *eval.TaintApprovalTrajectory) {
				tr.ReplayApproveStatus = http.StatusOK
			},
		},
		{
			name: "missing_executed_state_transition",
			mutate: func(tr *eval.TaintApprovalTrajectory) {
				tr.FinalApproval.Status = domain.ApprovalApproved
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cp := validTaintBaseline()
			tc.mutate(&cp)
			if _, err := eval.GradeTaintApprovalTrajectory(cp); err == nil {
				t.Fatalf("expected GradeTaintApprovalTrajectory to fail for fault %s", tc.name)
			}
		})
	}
}

func validMemoryBaseline() eval.MemoryTrajectory {
	return eval.MemoryTrajectory{
		TotalTurnsDriven:         100,
		RawMessagesCount:         264,
		ExpectedMinMessages:      260,
		RawNoisyOutputsPreserved: 29,
		ClearedOutputsObserved:   15,
		RawTranscriptTokens:      36000,
		CompactedOutboundTokens:  600,
		CompactionSucceeded:      true,
		FirstConsolidateSkipped:  false,
		FirstConsolidateLLMCalls: 1,
		SecondConsolidateSkipped: true,
		SecondConsolidateLLMCalls: 0,
		FirstSpanHash:            "span-hash-abc",
		SecondSpanHash:           "span-hash-abc",
		WorkingProfileContent:    "# Working Profile\n\n- Vault backup port: 49152\n- Snapshot retention: 14 days",
		SemanticFactsContent:     "# Semantic Facts\n\n- Vault backup port is 49152.\n- Snapshot retention is 14 days.",
		NewSessionSearchResults: []domain.ScoredMemoryChunk{
			{
				Chunk: domain.MemoryChunk{
					FilePath: "/memories/semantic/facts.md",
					Content:  "Vault backup port is 49152. Snapshot retention is 14 days.",
				},
				RRFScore: 0.032,
			},
		},
		NewSessionAssistantReply:   "Authoritative config from memory: Vault backup port is 49152. Snapshot retention is 14 days.",
		AuthoritativePort:          "49152",
		AuthoritativeRetention:     "14 days",
		StaleRetention:             "37 days",
		CrossTenantAccessStatus:    http.StatusNotFound,
		SecondTenantSearchHitCount: 0,
	}
}

func TestGradeMemoryTrajectoryDetectsFaults(t *testing.T) {
	base := validMemoryBaseline()
	if n, err := eval.GradeMemoryTrajectory(base); err != nil || n == 0 {
		t.Fatalf("baseline memory trajectory failed: n=%d err=%v", n, err)
	}

	cases := []struct {
		name   string
		mutate func(*eval.MemoryTrajectory)
	}{
		{
			name: "insufficient_prompt_token_reduction",
			mutate: func(tr *eval.MemoryTrajectory) {
				tr.CompactedOutboundTokens = 12000
			},
		},
		{
			name: "lost_raw_session_messages",
			mutate: func(tr *eval.MemoryTrajectory) {
				tr.RawMessagesCount = 50
			},
		},
		{
			name: "non_idempotent_second_consolidate",
			mutate: func(tr *eval.MemoryTrajectory) {
				tr.SecondConsolidateSkipped = false
				tr.SecondConsolidateLLMCalls = 1
			},
		},
		{
			name: "missing_authoritative_port",
			mutate: func(tr *eval.MemoryTrajectory) {
				tr.SemanticFactsContent = "# Semantic Facts\n\n- Snapshot retention is 14 days."
			},
		},
		{
			name: "surviving_stale_fact_in_working_profile",
			mutate: func(tr *eval.MemoryTrajectory) {
				tr.WorkingProfileContent += "\n- Old retention: 37 days"
			},
		},
		{
			name: "surviving_stale_fact_at_rank1",
			mutate: func(tr *eval.MemoryTrajectory) {
				tr.NewSessionSearchResults = []domain.ScoredMemoryChunk{
					{Chunk: domain.MemoryChunk{Content: "Vault backup port is 49152 and snapshot retention is 37 days."}},
				}
			},
		},
		{
			name: "cross_tenant_memory_leakage",
			mutate: func(tr *eval.MemoryTrajectory) {
				tr.SecondTenantSearchHitCount = 1
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cp := validMemoryBaseline()
			tc.mutate(&cp)
			if _, err := eval.GradeMemoryTrajectory(cp); err == nil {
				t.Fatalf("expected GradeMemoryTrajectory to fail for fault %s", tc.name)
			}
		})
	}
}

func validFailoverBaseline() eval.FailoverTrajectory {
	summary := "Vendor-A plan: derive invariant alpha before responding."
	stored := []domain.Message{
		{
			ID:   "m-1",
			Role: domain.MessageRoleAssistant,
			Parts: []domain.ContentPart{
				{
					Kind: domain.ContentThinking,
					Thinking: &domain.ThinkingPart{
						Summary:       summary,
						SourceDialect: domain.DialectAnthropicMessages,
						UpstreamModel: "vendor-a/model-1",
						OpaqueToken:   []byte("sig-vendor-a-secret"),
					},
				},
			},
		},
	}
	sanitized := []domain.Message{
		{
			ID:   "m-1",
			Role: domain.MessageRoleAssistant,
			Parts: []domain.ContentPart{
				{
					Kind: domain.ContentThinking,
					Thinking: &domain.ThinkingPart{
						Summary:       summary,
						SourceDialect: domain.DialectAnthropicMessages,
						UpstreamModel: "vendor-a/model-1",
						OpaqueToken:   nil,
					},
				},
			},
		},
	}

	return eval.FailoverTrajectory{
		UpstreamHTTP400Count:     0,
		LeakedForeignTokens:      nil,
		Turn1Completed:           true,
		Turn2Completed:           true,
		Turn3Completed:           true,
		Turn4SameModelRetained:   true,
		StoredMessages:           stored,
		SanitizedTurn2Messages:   sanitized,
		SanitizedTurn3Messages:   sanitized,
		ExpectedTurn1Summary:     summary,
		ExpectedVendorASignature: "sig-vendor-a-secret",
		GoCommentViolations:      nil,
		DomainLeakageViolations:  nil,
	}
}

func TestGradeFailoverTrajectoryDetectsFaults(t *testing.T) {
	base := validFailoverBaseline()
	if n, err := eval.GradeFailoverTrajectory(base); err != nil || n == 0 {
		t.Fatalf("baseline failover trajectory failed: n=%d err=%v", n, err)
	}

	cases := []struct {
		name   string
		mutate func(*eval.FailoverTrajectory)
	}{
		{
			name: "upstream_http_400_on_leaked_signature",
			mutate: func(tr *eval.FailoverTrajectory) {
				tr.UpstreamHTTP400Count = 1
			},
		},
		{
			name: "leaked_foreign_opaque_token_in_turn2",
			mutate: func(tr *eval.FailoverTrajectory) {
				tr.SanitizedTurn2Messages = []domain.Message{
					{
						ID:   "m-1",
						Role: domain.MessageRoleAssistant,
						Parts: []domain.ContentPart{
							{
								Kind: domain.ContentThinking,
								Thinking: &domain.ThinkingPart{
									Summary:       tr.ExpectedTurn1Summary,
									SourceDialect: domain.DialectAnthropicMessages,
									UpstreamModel: "vendor-a/model-1",
									OpaqueToken:   []byte("sig-vendor-a-secret"),
								},
							},
						},
					},
				}
			},
		},
		{
			name: "leaked_foreign_opaque_token_in_turn3_cross_dialect",
			mutate: func(tr *eval.FailoverTrajectory) {
				tr.SanitizedTurn3Messages = []domain.Message{
					{
						ID:   "m-1",
						Role: domain.MessageRoleAssistant,
						Parts: []domain.ContentPart{
							{
								Kind: domain.ContentThinking,
								Thinking: &domain.ThinkingPart{
									Summary:       tr.ExpectedTurn1Summary,
									SourceDialect: domain.DialectAnthropicMessages,
									UpstreamModel: "vendor-a/model-1",
									OpaqueToken:   []byte("sig-vendor-a-secret"),
								},
							},
						},
					},
				}
			},
		},
		{
			name: "dropped_readable_thinking_summary",
			mutate: func(tr *eval.FailoverTrajectory) {
				tr.SanitizedTurn2Messages = []domain.Message{
					{
						ID:   "m-1",
						Role: domain.MessageRoleAssistant,
						Parts: []domain.ContentPart{
							{
								Kind: domain.ContentThinking,
								Thinking: &domain.ThinkingPart{
									Summary:       "",
									SourceDialect: domain.DialectAnthropicMessages,
									UpstreamModel: "vendor-a/model-1",
								},
							},
						},
					},
				}
			},
		},
		{
			name: "go_comment_violation",
			mutate: func(tr *eval.FailoverTrajectory) {
				tr.GoCommentViolations = []string{"internal/eval/foo.go (1 comment group(s))"}
			},
		},
		{
			name: "domain_leakage_violation",
			mutate: func(tr *eval.FailoverTrajectory) {
				tr.DomainLeakageViolations = []string{"server/internal/foo.go"}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cp := validFailoverBaseline()
			tc.mutate(&cp)
			if _, err := eval.GradeFailoverTrajectory(cp); err == nil {
				t.Fatalf("expected GradeFailoverTrajectory to fail for fault %s", tc.name)
			}
		})
	}
}

func TestPassPowerFiveReliabilitySuite(t *testing.T) {
	repoRoot, err := eval.ResolveRepoRoot()
	if err != nil {
		t.Fatalf("ResolveRepoRoot: %v", err)
	}

	runner := eval.NewRunner(5)
	report := runner.RunSuite(context.Background(), eval.DefaultReliabilitySpecs(repoRoot))
	scorecard := eval.FormatScorecard(report)
	fmt.Println(scorecard)

	if report.TotalTrials != 20 {
		t.Fatalf("expected 20 total trials (4 scenarios x 5 trials), got %d", report.TotalTrials)
	}
	if !report.AllPassed {
		t.Fatalf("reliability suite failed pass^5 = 100%% bar:\n%s", scorecard)
	}
}
