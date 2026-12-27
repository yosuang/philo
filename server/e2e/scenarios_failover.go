package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yosuang/philo/server/internal/auth"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/llm"
	"github.com/yosuang/philo/server/internal/runtime"
)

const ScenarioNameFailover = "cross_model_failover_signature_sanitization_and_zero_leakage"

type FailoverTrajectory struct {
	UpstreamHTTP400Count     int
	LeakedForeignTokens      []string
	Turn1Completed           bool
	Turn2Completed           bool
	Turn3Completed           bool
	Turn4SameModelRetained   bool
	StoredMessages           []domain.Message
	SanitizedTurn2Messages   []domain.Message
	SanitizedTurn3Messages   []domain.Message
	ExpectedTurn1Summary     string
	ExpectedVendorASignature string
	GoCommentViolations      []string
	DomainLeakageViolations  []string
}

func GradeFailoverTrajectory(tr FailoverTrajectory) (int, error) {
	var ac assertionCounter

	if err := ac.require(tr.Turn1Completed && tr.Turn2Completed && tr.Turn3Completed, "failover turns incomplete (t1=%t t2=%t t3=%t)", tr.Turn1Completed, tr.Turn2Completed, tr.Turn3Completed); err != nil {
		return ac.count, err
	}
	if err := ac.require(tr.UpstreamHTTP400Count == 0, "strict upstream rejected %d request(s) with HTTP 400 due to leaked signature", tr.UpstreamHTTP400Count); err != nil {
		return ac.count, err
	}
	if err := ac.require(len(tr.LeakedForeignTokens) == 0, "foreign opaque thinking token bytes leaked on wire: %v", tr.LeakedForeignTokens); err != nil {
		return ac.count, err
	}
	if err := ac.require(tr.Turn4SameModelRetained, "matching vendor-a/model-1 opaque thinking signature was unexpectedly stripped on same-model return"); err != nil {
		return ac.count, err
	}

	var storedHasTurn1SummaryAndSig bool
	for _, m := range tr.StoredMessages {
		for _, p := range m.Parts {
			if p.Thinking != nil && p.Thinking.Summary == tr.ExpectedTurn1Summary && string(p.Thinking.OpaqueToken) == tr.ExpectedVendorASignature {
				storedHasTurn1SummaryAndSig = true
			}
		}
	}
	if err := ac.require(storedHasTurn1SummaryAndSig, "stored session messages lost Turn 1 thinking summary or signature"); err != nil {
		return ac.count, err
	}

	var turn2PreservedSummary bool
	for _, m := range tr.SanitizedTurn2Messages {
		for _, p := range m.Parts {
			if p.Thinking == nil {
				continue
			}
			if p.Thinking.Summary == tr.ExpectedTurn1Summary {
				turn2PreservedSummary = true
			}
			if p.Thinking.UpstreamModel != "vendor-b/model-2" || p.Thinking.SourceDialect != domain.DialectAnthropicMessages {
				if err := ac.require(len(p.Thinking.OpaqueToken) == 0, "SanitizedTurn2Messages leaked foreign OpaqueToken %q from (%s, %s)", string(p.Thinking.OpaqueToken), p.Thinking.SourceDialect, p.Thinking.UpstreamModel); err != nil {
					return ac.count, err
				}
			}
		}
	}
	if err := ac.require(turn2PreservedSummary, "SanitizedTurn2Messages dropped readable Turn 1 thinking summary"); err != nil {
		return ac.count, err
	}

	var turn3PreservedSummary bool
	for _, m := range tr.SanitizedTurn3Messages {
		for _, p := range m.Parts {
			if p.Thinking == nil {
				continue
			}
			if p.Thinking.Summary == tr.ExpectedTurn1Summary {
				turn3PreservedSummary = true
			}
			if p.Thinking.SourceDialect != domain.DialectOpenAIResponses || p.Thinking.UpstreamModel != "vendor-c/o3-pro" {
				if err := ac.require(len(p.Thinking.OpaqueToken) == 0, "SanitizedTurn3Messages leaked foreign OpaqueToken %q from (%s, %s)", string(p.Thinking.OpaqueToken), p.Thinking.SourceDialect, p.Thinking.UpstreamModel); err != nil {
					return ac.count, err
				}
			}
		}
	}
	if err := ac.require(turn3PreservedSummary, "SanitizedTurn3Messages dropped readable Turn 1 thinking summary"); err != nil {
		return ac.count, err
	}

	if err := ac.require(len(tr.GoCommentViolations) == 0, "found Go comments in server/: %v", tr.GoCommentViolations); err != nil {
		return ac.count, err
	}
	if err := ac.require(len(tr.DomainLeakageViolations) == 0, "found forbidden legacy brand leakage: %v", tr.DomainLeakageViolations); err != nil {
		return ac.count, err
	}

	return ac.count, nil
}

func NewFailoverSanitizationScenarioSpec(repoRoot string) ScenarioSpec {
	return ScenarioSpec{
		Name: ScenarioNameFailover,
		Trial: func(ctx context.Context, env TrialEnv) (int, error) {
			return runFailoverSanitizationTrial(ctx, repoRoot, env)
		},
	}
}

func runFailoverSanitizationTrial(ctx context.Context, repoRoot string, env TrialEnv) (int, error) {
	const (
		tokOwner       = "tok-failover-owner"
		sigVendorA     = "sig-vendor-a-secret"
		sigVendorB     = "sig-vendor-b-secret"
		encOpenAI      = "enc-openai-secret"
		turn1ThinkText = "Vendor-A plan: derive invariant alpha before responding."
	)

	root := strings.TrimSpace(repoRoot)
	if root == "" {
		var err error
		root, err = ResolveRepoRoot()
		if err != nil {
			return 0, err
		}
	}

	var (
		http400Count          atomic.Int32
		sameModelRetainedOnT4 atomic.Bool
		leakMu                sync.Mutex
		leakedTokens          []string
	)

	recordLeak := func(label string) {
		leakMu.Lock()
		leakedTokens = append(leakedTokens, label)
		leakMu.Unlock()
	}

	gatewaySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/messages":
			var reqPayload struct {
				Model string `json:"model"`
			}
			_ = json.Unmarshal(rawBody, &reqPayload)
			targetModel := strings.TrimSpace(reqPayload.Model)

			if targetModel != "vendor-a/model-1" && bodyContainsTokenOrBase64(rawBody, sigVendorA) {
				http400Count.Add(1)
				recordLeak(fmt.Sprintf("%s->%s", sigVendorA, targetModel))
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"invalid thinking signature for target model"}}`))
				return
			}
			if targetModel != "vendor-b/model-2" && bodyContainsTokenOrBase64(rawBody, sigVendorB) {
				http400Count.Add(1)
				recordLeak(fmt.Sprintf("%s->%s", sigVendorB, targetModel))
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"invalid thinking signature for target model"}}`))
				return
			}
			if bodyContainsTokenOrBase64(rawBody, encOpenAI) {
				http400Count.Add(1)
				recordLeak(fmt.Sprintf("%s->%s", encOpenAI, targetModel))
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"invalid thinking signature for target model"}}`))
				return
			}

			if targetModel == "vendor-a/model-1" && bytes.Contains(rawBody, []byte(sigVendorA)) {
				sameModelRetainedOnT4.Store(true)
			}

			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if targetModel == "vendor-a/model-1" {
				streamAnthropicSignedTurn(w, "vendor-a/model-1", turn1ThinkText, sigVendorA, "Vendor-A response delivered.")
			} else {
				streamAnthropicSignedTurn(w, targetModel, "Vendor-B plan: sanitized failover succeeded.", sigVendorB, "Vendor-B failover response delivered.")
			}
			return

		case r.Method == http.MethodPost && r.URL.Path == "/v1/responses":
			for _, foreign := range []string{sigVendorA, sigVendorB} {
				if bodyContainsTokenOrBase64(rawBody, foreign) {
					http400Count.Add(1)
					recordLeak(fmt.Sprintf("%s->openai-responses", foreign))
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"invalid thinking signature for target model"}}`))
					return
				}
			}

			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			streamOpenAIResponsesEncryptedTurn(w, "vendor-c/o3-pro", "OpenAI-Responses plan: cross-dialect sanitized.", encOpenAI, "OpenAI-Responses turn 3 delivered.")
			return

		default:
			http.NotFound(w, r)
		}
	}))
	defer gatewaySrv.Close()

	svc, err := startLiveEvalService(
		env.DataDir,
		[]auth.Credential{
			{Token: tokOwner, ActorID: "actor-failover", OwnerID: "owner-failover"},
		},
		runtime.Config{
			LeaseTTL:          2 * time.Second,
			InboxPollInterval: 10 * time.Millisecond,
		},
	)
	if err != nil {
		return 0, err
	}
	defer svc.Close()

	client := newEvalHTTPClient(svc.baseURL)
	if status, raw, err := client.doJSON(ctx, http.MethodPost, "/v1/model-endpoints", tokOwner, nil, map[string]any{
		"id":             "ep-anth",
		"label":          "Strict Anthropic Gateway",
		"dialect":        "anthropic-messages",
		"baseUrl":        gatewaySrv.URL + "/v1",
		"allowPlainHttp": true,
	}, nil); err != nil || status != http.StatusCreated {
		return 0, fmt.Errorf("create ep-anth status=%d err=%w body=%s", status, err, string(raw))
	}

	if status, raw, err := client.doJSON(ctx, http.MethodPost, "/v1/model-endpoints", tokOwner, nil, map[string]any{
		"id":             "ep-resp",
		"label":          "Strict OpenAI Responses Gateway",
		"dialect":        "openai-responses",
		"baseUrl":        gatewaySrv.URL,
		"allowPlainHttp": true,
	}, nil); err != nil || status != http.StatusCreated {
		return 0, fmt.Errorf("create ep-resp status=%d err=%w body=%s", status, err, string(raw))
	}

	if status, raw, err := client.doJSON(ctx, http.MethodPut, "/v1/role-bindings/brain.primary", tokOwner, nil, map[string]any{
		"endpointId": "ep-anth",
		"modelId":    "vendor-a/model-1",
	}, nil); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("bind vendor-a status=%d err=%w body=%s", status, err, string(raw))
	}

	var agent domain.Agent
	if status, raw, err := client.doJSON(ctx, http.MethodPost, "/v1/agents", tokOwner, nil, map[string]any{
		"name":         "FailoverEvalAgent",
		"instructions": "Reason step by step across model and dialect failovers.",
	}, &agent); err != nil || status != http.StatusCreated {
		return 0, fmt.Errorf("create agent status=%d err=%w body=%s", status, err, string(raw))
	}

	var sess domain.Session
	if status, raw, err := client.doJSON(ctx, http.MethodPost, fmt.Sprintf("/v1/agents/%s/sessions", agent.ID), tokOwner, nil, map[string]any{}, &sess); err != nil || status != http.StatusCreated {
		return 0, fmt.Errorf("create session status=%d err=%w body=%s", status, err, string(raw))
	}

	ws, err := client.dialAndSubscribeWS(tokOwner, sess.ID)
	if err != nil {
		return 0, fmt.Errorf("subscribe ws: %w", err)
	}
	defer ws.Close()

	_, asst1, err1 := client.postMessageAndWaitTurn(ctx, ws, tokOwner, sess.ID, "idem-fo-1", "Turn 1 on vendor-a/model-1.", 5*time.Second)
	turn1OK := err1 == nil && strings.Contains(extractMessageText(asst1), "Vendor-A response delivered.")

	if status, raw, err := client.doJSON(ctx, http.MethodPut, "/v1/role-bindings/brain.primary", tokOwner, nil, map[string]any{
		"endpointId": "ep-anth",
		"modelId":    "vendor-b/model-2",
	}, nil); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("failover to vendor-b status=%d err=%w body=%s", status, err, string(raw))
	}

	_, asst2, err2 := client.postMessageAndWaitTurn(ctx, ws, tokOwner, sess.ID, "idem-fo-2", "Turn 2 after cross-vendor failover.", 5*time.Second)
	turn2OK := err2 == nil && strings.Contains(extractMessageText(asst2), "Vendor-B failover response delivered.")

	if status, raw, err := client.doJSON(ctx, http.MethodPut, "/v1/role-bindings/brain.primary", tokOwner, nil, map[string]any{
		"endpointId": "ep-resp",
		"modelId":    "vendor-c/o3-pro",
	}, nil); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("switch dialect to ep-resp status=%d err=%w body=%s", status, err, string(raw))
	}

	_, asst3, err3 := client.postMessageAndWaitTurn(ctx, ws, tokOwner, sess.ID, "idem-fo-3", "Turn 3 after dialect switch to openai-responses.", 5*time.Second)
	turn3OK := err3 == nil && strings.Contains(extractMessageText(asst3), "OpenAI-Responses turn 3 delivered.")

	if status, raw, err := client.doJSON(ctx, http.MethodPut, "/v1/role-bindings/brain.primary", tokOwner, nil, map[string]any{
		"endpointId": "ep-anth",
		"modelId":    "vendor-a/model-1",
	}, nil); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("restore vendor-a status=%d err=%w body=%s", status, err, string(raw))
	}
	if _, _, err4 := client.postMessageAndWaitTurn(ctx, ws, tokOwner, sess.ID, "idem-fo-4", "Turn 4 back on vendor-a/model-1.", 5*time.Second); err4 != nil {
		return 0, fmt.Errorf("turn 4 on vendor-a failed: %w", err4)
	}

	var msgsResp struct {
		Messages []domain.Message `json:"messages"`
	}
	if status, raw, err := client.doJSON(ctx, http.MethodGet, fmt.Sprintf("/v1/sessions/%s/messages?limit=500", sess.ID), tokOwner, nil, nil, &msgsResp); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("list messages status=%d err=%w body=%s", status, err, string(raw))
	}

	sanitizedTurn2 := llm.SanitizeMessagesForTarget(msgsResp.Messages, domain.DialectAnthropicMessages, "vendor-b/model-2")
	sanitizedTurn3 := llm.SanitizeMessagesForTarget(msgsResp.Messages, domain.DialectOpenAIResponses, "vendor-c/o3-pro")

	commentViolations, err := ScanServerGoComments(filepath.Join(root, "server"))
	if err != nil {
		return 0, fmt.Errorf("scan server go comments: %w", err)
	}
	leakageViolations, err := ScanForbiddenDomainWord(root)
	if err != nil {
		return 0, fmt.Errorf("scan forbidden domain leakage: %w", err)
	}

	leakMu.Lock()
	leaksCopy := append([]string(nil), leakedTokens...)
	leakMu.Unlock()

	return GradeFailoverTrajectory(FailoverTrajectory{
		UpstreamHTTP400Count:     int(http400Count.Load()),
		LeakedForeignTokens:      leaksCopy,
		Turn1Completed:           turn1OK,
		Turn2Completed:           turn2OK,
		Turn3Completed:           turn3OK,
		Turn4SameModelRetained:   sameModelRetainedOnT4.Load(),
		StoredMessages:           msgsResp.Messages,
		SanitizedTurn2Messages:   sanitizedTurn2,
		SanitizedTurn3Messages:   sanitizedTurn3,
		ExpectedTurn1Summary:     turn1ThinkText,
		ExpectedVendorASignature: sigVendorA,
		GoCommentViolations:      commentViolations,
		DomainLeakageViolations:  leakageViolations,
	})
}

func bodyContainsTokenOrBase64(rawBody []byte, secret string) bool {
	if secret == "" {
		return false
	}
	if bytes.Contains(rawBody, []byte(secret)) {
		return true
	}
	b64 := base64.StdEncoding.EncodeToString([]byte(secret))
	return bytes.Contains(rawBody, []byte(b64))
}

func writeNamedSSE(w http.ResponseWriter, eventName string, payload string) {
	if eventName != "" {
		_, _ = fmt.Fprintf(w, "event: %s\n", eventName)
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func streamAnthropicSignedTurn(w http.ResponseWriter, modelID string, thinking string, signature string, replyText string) {
	writeNamedSSE(w, "message_start", fmt.Sprintf(`{"type":"message_start","message":{"id":"msg_fo","type":"message","role":"assistant","model":%q,"content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":30,"output_tokens":1}}}`, modelID))
	writeNamedSSE(w, "content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`)
	writeNamedSSE(w, "content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":%q}}`, thinking))
	writeNamedSSE(w, "content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":%q}}`, signature))
	writeNamedSSE(w, "content_block_stop", `{"type":"content_block_stop","index":0}`)
	writeNamedSSE(w, "content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`)
	writeNamedSSE(w, "content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":%q}}`, replyText))
	writeNamedSSE(w, "content_block_stop", `{"type":"content_block_stop","index":1}`)
	writeNamedSSE(w, "message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":16}}`)
	writeNamedSSE(w, "message_stop", `{"type":"message_stop"}`)
}

func streamOpenAIResponsesEncryptedTurn(w http.ResponseWriter, modelID string, summary string, encrypted string, replyText string) {
	writeNamedSSE(w, "response.created", fmt.Sprintf(`{"type":"response.created","sequence_number":1,"response":{"id":"resp_fo","object":"response","model":%q,"status":"in_progress","output":[]}}`, modelID))
	writeNamedSSE(w, "response.output_item.added", `{"type":"response.output_item.added","sequence_number":2,"output_index":0,"item":{"id":"rs_fo","type":"reasoning","summary":[]}}`)
	writeNamedSSE(w, "response.reasoning_summary_text.delta", fmt.Sprintf(`{"type":"response.reasoning_summary_text.delta","sequence_number":3,"item_id":"rs_fo","output_index":0,"summary_index":0,"delta":%q}`, summary))
	writeNamedSSE(w, "response.output_item.done", fmt.Sprintf(`{"type":"response.output_item.done","sequence_number":4,"output_index":0,"item":{"id":"rs_fo","type":"reasoning","summary":[{"type":"summary_text","text":%q}],"encrypted_content":%q}}`, summary, encrypted))
	writeNamedSSE(w, "response.output_text.delta", fmt.Sprintf(`{"type":"response.output_text.delta","sequence_number":5,"item_id":"msg_fo","output_index":1,"content_index":0,"delta":%q}`, replyText))
	writeNamedSSE(w, "response.completed", fmt.Sprintf(`{"type":"response.completed","sequence_number":6,"response":{"id":"resp_fo","object":"response","model":%q,"status":"completed","output":[],"usage":{"input_tokens":40,"output_tokens":18,"total_tokens":58,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0},"output_tokens_details":{"reasoning_tokens":6}}}}`, modelID))
}

func ScanServerGoComments(serverDir string) ([]string, error) {
	fset := token.NewFileSet()
	var violations []string
	err := filepath.WalkDir(serverDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "vendor", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		parsed, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		if isGeneratedGoFile(parsed) {
			return nil
		}
		nonDirectiveGroups := 0
		for _, cg := range parsed.Comments {
			hasNonDirective := false
			for _, c := range cg.List {
				if !strings.HasPrefix(c.Text, "//go:") {
					hasNonDirective = true
					break
				}
			}
			if hasNonDirective {
				nonDirectiveGroups++
			}
		}
		if nonDirectiveGroups > 0 {
			rel, relErr := filepath.Rel(serverDir, path)
			if relErr != nil {
				rel = path
			}
			violations = append(violations, fmt.Sprintf("%s (%d comment group(s))", rel, nonDirectiveGroups))
		}
		return nil
	})
	return violations, err
}

func isGeneratedGoFile(file *ast.File) bool {
	for _, cg := range file.Comments {
		for _, c := range cg.List {
			if strings.HasPrefix(c.Text, "// Code generated ") && strings.Contains(c.Text, "DO NOT EDIT.") {
				return true
			}
		}
	}
	return false
}

func ScanForbiddenDomainWord(repoRoot string) ([]string, error) {
	forbidden := []byte(strings.ToLower("mag" + "pie"))
	var violations []string

	for _, sub := range []string{"server", "desktop"} {
		base := filepath.Join(repoRoot, sub)
		if _, err := os.Stat(base); errors.Is(err, os.ErrNotExist) {
			continue
		}
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if errors.Is(walkErr, os.ErrNotExist) {
					return nil
				}
				return walkErr
			}
			if d.IsDir() {
				switch d.Name() {
				case ".git", "node_modules", "target", "dist", "out", "release", ".vite", ".turbo", ".next", "coverage":
					return filepath.SkipDir
				}
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			}
			if !info.Mode().IsRegular() || info.Size() > 4<<20 {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			}
			if bytes.IndexByte(data, 0) >= 0 {
				return nil
			}
			if bytes.Contains(bytes.ToLower(data), forbidden) {
				rel, relErr := filepath.Rel(repoRoot, path)
				if relErr != nil {
					rel = path
				}
				violations = append(violations, rel)
			}
			return nil
		})
		if err != nil {
			return violations, err
		}
	}
	return violations, nil
}
