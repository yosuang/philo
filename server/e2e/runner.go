package e2e

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/yosuang/philo/server/internal/auth"
	"github.com/yosuang/philo/server/internal/config"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/events"
	"github.com/yosuang/philo/server/internal/hands"
	"github.com/yosuang/philo/server/internal/llm"
	"github.com/yosuang/philo/server/internal/memory"
	"github.com/yosuang/philo/server/internal/policy"
	"github.com/yosuang/philo/server/internal/runtime"
	"github.com/yosuang/philo/server/internal/server"
	"github.com/yosuang/philo/server/internal/store"
	"github.com/yosuang/philo/server/internal/vault"
)

const DefaultTrialsK = 5

type TrialOutcome struct {
	Trial         int           `json:"trial"`
	Passed        bool          `json:"passed"`
	Duration      time.Duration `json:"duration"`
	FailureReason string        `json:"failureReason,omitempty"`
	Assertions    int           `json:"assertions"`
}

type ScenarioReport struct {
	Name           string         `json:"name"`
	RequiredTrials int            `json:"requiredTrials"`
	PassedTrials   int            `json:"passedTrials"`
	PassPowerK     bool           `json:"passPowerK"`
	MedianDuration time.Duration  `json:"medianDuration"`
	MaxDuration    time.Duration  `json:"maxDuration"`
	Trials         []TrialOutcome `json:"trials"`
}

type SuiteReport struct {
	AllPassed     bool             `json:"allPassed"`
	TotalTrials   int              `json:"totalTrials"`
	TotalDuration time.Duration    `json:"totalDuration"`
	Scenarios     []ScenarioReport `json:"scenarios"`
}

type TrialEnv struct {
	Trial   int
	DataDir string
}

type TrialFunc func(ctx context.Context, env TrialEnv) (assertions int, err error)

type ScenarioSpec struct {
	Name  string
	Setup func(ctx context.Context) (cleanup func(), err error)
	Trial TrialFunc
}

type Runner struct {
	TrialsK int
}

func NewRunner(trialsK int) *Runner {
	if trialsK <= 0 {
		trialsK = DefaultTrialsK
	}
	return &Runner{TrialsK: trialsK}
}

func (r *Runner) effectiveK() int {
	if r == nil || r.TrialsK <= 0 {
		return DefaultTrialsK
	}
	return r.TrialsK
}

func (r *Runner) RunScenario(ctx context.Context, spec ScenarioSpec) ScenarioReport {
	k := r.effectiveK()
	report := ScenarioReport{
		Name:           spec.Name,
		RequiredTrials: k,
		Trials:         make([]TrialOutcome, 0, k),
	}

	if spec.Trial == nil {
		for trial := 1; trial <= k; trial++ {
			report.Trials = append(report.Trials, TrialOutcome{
				Trial:         trial,
				Passed:        false,
				FailureReason: "scenario trial function is nil",
			})
		}
		return report
	}

	if spec.Setup != nil {
		cleanup, err := spec.Setup(ctx)
		if cleanup != nil {
			defer cleanup()
		}
		if err != nil {
			reason := fmt.Sprintf("scenario setup failed: %v", err)
			for trial := 1; trial <= k; trial++ {
				report.Trials = append(report.Trials, TrialOutcome{
					Trial:         trial,
					Passed:        false,
					FailureReason: reason,
				})
			}
			return report
		}
	}

	durations := make([]time.Duration, 0, k)
	for trial := 1; trial <= k; trial++ {
		start := time.Now()
		dataDir, dirErr := os.MkdirTemp("", fmt.Sprintf("philo-eval-%s-t%d-*", sanitizeSlug(spec.Name), trial))
		if dirErr != nil {
			dur := time.Since(start)
			durations = append(durations, dur)
			report.Trials = append(report.Trials, TrialOutcome{
				Trial:         trial,
				Passed:        false,
				Duration:      dur,
				FailureReason: fmt.Sprintf("create isolated trial data dir: %v", dirErr),
			})
			continue
		}

		assertions, runErr := spec.Trial(ctx, TrialEnv{
			Trial:   trial,
			DataDir: dataDir,
		})
		_ = os.RemoveAll(dataDir)
		dur := time.Since(start)
		durations = append(durations, dur)

		outcome := TrialOutcome{
			Trial:      trial,
			Passed:     runErr == nil,
			Duration:   dur,
			Assertions: assertions,
		}
		if runErr != nil {
			outcome.FailureReason = runErr.Error()
		} else {
			report.PassedTrials++
		}
		report.Trials = append(report.Trials, outcome)
	}

	report.PassPowerK = k > 0 && report.PassedTrials == k
	report.MedianDuration, report.MaxDuration = summarizeDurations(durations)
	return report
}

func (r *Runner) RunSuite(ctx context.Context, specs []ScenarioSpec) SuiteReport {
	suiteStart := time.Now()
	out := SuiteReport{
		AllPassed: len(specs) > 0,
		Scenarios: make([]ScenarioReport, 0, len(specs)),
	}
	for _, spec := range specs {
		sc := r.RunScenario(ctx, spec)
		out.TotalTrials += len(sc.Trials)
		if !sc.PassPowerK {
			out.AllPassed = false
		}
		out.Scenarios = append(out.Scenarios, sc)
	}
	out.TotalDuration = time.Since(suiteStart)
	return out
}

func DefaultReliabilitySpecs(repoRoot string) []ScenarioSpec {
	if strings.TrimSpace(repoRoot) == "" {
		if resolved, err := ResolveRepoRoot(); err == nil {
			repoRoot = resolved
		}
	}
	return []ScenarioSpec{
		NewRecoveryScenarioSpec(repoRoot),
		NewTaintApprovalScenarioSpec(),
		NewMemoryCompactionScenarioSpec(),
		NewFailoverSanitizationScenarioSpec(repoRoot),
	}
}

func ResolveRepoRoot() (string, error) {
	_, file, _, ok := stdruntime.Caller(0)
	if !ok {
		return "", errors.New("unable to resolve caller path")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "server", "go.mod")); err != nil {
		return "", fmt.Errorf("resolved root %q missing server/go.mod: %w", root, err)
	}
	return root, nil
}

func FormatScorecard(report SuiteReport) string {
	var b strings.Builder
	passedTrials := 0
	totalAssertions := 0
	for _, sc := range report.Scenarios {
		passedTrials += sc.PassedTrials
		for _, tr := range sc.Trials {
			totalAssertions += tr.Assertions
		}
	}

	b.WriteString("====================================================================================================\n")
	b.WriteString("PHILO PERSONAL AGENT RELIABILITY SCORECARD (pass^k TRAJECTORY VERIFICATION)\n")
	b.WriteString("====================================================================================================\n")
	fmt.Fprintf(&b, "%-60s | %-7s | %-8s | %-9s | %-9s\n", "SCENARIO", "TRIALS", "PASS^K", "MEDIAN", "MAX")
	b.WriteString("----------------------------------------------------------------------------------------------------\n")
	for _, sc := range report.Scenarios {
		verdict := "FAIL"
		if sc.PassPowerK {
			verdict = "100% OK"
		}
		fmt.Fprintf(
			&b,
			"%-60s | %2d / %-2d | %-8s | %9s | %9s\n",
			sc.Name,
			sc.PassedTrials,
			sc.RequiredTrials,
			verdict,
			sc.MedianDuration.Round(time.Millisecond),
			sc.MaxDuration.Round(time.Millisecond),
		)
		for _, tr := range sc.Trials {
			if !tr.Passed {
				fmt.Fprintf(&b, "  -> trial %d FAILED (%s): %s\n", tr.Trial, tr.Duration.Round(time.Millisecond), tr.FailureReason)
			}
		}
	}
	b.WriteString("----------------------------------------------------------------------------------------------------\n")
	suiteVerdict := "FAILED"
	if report.AllPassed {
		suiteVerdict = "PASSED (pass^5 = 100%)"
	}
	fmt.Fprintf(
		&b,
		"TOTAL: %d/%d trials | %d assertions | wall=%s | status=%s\n",
		passedTrials,
		report.TotalTrials,
		totalAssertions,
		report.TotalDuration.Round(time.Millisecond),
		suiteVerdict,
	)
	b.WriteString("====================================================================================================")
	return b.String()
}

func summarizeDurations(durations []time.Duration) (median time.Duration, maxDur time.Duration) {
	if len(durations) == 0 {
		return 0, 0
	}
	sorted := slices.Clone(durations)
	slices.SortFunc(sorted, cmp.Compare[time.Duration])
	maxDur = sorted[len(sorted)-1]
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		median = sorted[mid]
	} else {
		median = (sorted[mid-1] + sorted[mid]) / 2
	}
	return median, maxDur
}

func sanitizeSlug(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw) && b.Len() < 24; i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
		} else {
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "scenario"
	}
	return b.String()
}

type assertionCounter struct {
	count int
}

func (a *assertionCounter) require(ok bool, format string, args ...any) error {
	if !ok {
		return fmt.Errorf(format, args...)
	}
	a.count++
	return nil
}

type liveEvalService struct {
	baseURL string
	wsURL   string
	workDir string
	store   store.Store
	runtime *runtime.Runtime
	httpSrv *http.Server
	cancel  context.CancelFunc
}

func startLiveEvalService(dataDir string, creds []auth.Credential, rtCfg runtime.Config) (*liveEvalService, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	key := bytes.Repeat([]byte{0x42}, vault.KeySize)
	v, err := vault.New(key)
	if err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dataDir, "philo.db")
	st, err := store.Open(context.Background(), config.DatabaseConfig{
		Driver:      config.DriverSQLite,
		DSN:         dbPath,
		AutoMigrate: true,
	})
	if err != nil {
		return nil, err
	}

	secrets := runtime.NewSecretBox(st, v)
	wsHub := events.NewHub(nil, nil)
	llmClient := llm.NewClient(nil, secrets.Get)
	resolver := runtime.ResolveRoleBinding(st)
	router := llm.NewRoleRouter(llmClient, resolver)
	emb, rer, sum := runtime.NewMemoryAdapters(router, resolver)
	memEngine := memory.NewEngine(st, emb, rer, sum)
	handsReg := hands.NewDefaultRegistry()

	if strings.TrimSpace(rtCfg.WorkspaceBaseDir) == "" {
		rtCfg.WorkspaceBaseDir = filepath.Join(dataDir, "workspaces")
	}
	if rtCfg.LeaseTTL <= 0 {
		rtCfg.LeaseTTL = 2 * time.Second
	}
	if rtCfg.InboxPollInterval <= 0 {
		rtCfg.InboxPollInterval = 15 * time.Millisecond
	}
	if rtCfg.TimerPollInterval <= 0 {
		rtCfg.TimerPollInterval = 50 * time.Millisecond
	}

	rt := runtime.New(runtime.Dependencies{
		Store:      st,
		LLMClient:  llmClient,
		RoleRouter: router,
		Hands:      handsReg,
		Gate:       policy.NewGate(nil),
		Memory:     memEngine,
		Hub:        wsHub,
	}, rtCfg)

	bgCtx, bgCancel := context.WithCancel(context.Background())
	rt.Start(bgCtx)

	svc := runtime.NewService(runtime.ServiceDependencies{
		Store:      st,
		Secrets:    secrets,
		LLMClient:  llmClient,
		RoleRouter: router,
		Hands:      handsReg,
		Memory:     memEngine,
		Hub:        wsHub,
		Runtime:    rt,
	})

	apiSrv := server.New(server.Dependencies{
		Service:     svc,
		StoreDriver: config.DriverSQLite,
		Auth:        auth.New(creds),
		Hub:         wsHub,
	}, server.Options{
		RateLimitPerSec: 20000,
		RateLimitBurst:  20000,
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		bgCancel()
		rt.Wait()
		_ = st.Close()
		return nil, err
	}

	httpSrv := &http.Server{
		Handler:           apiSrv,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = httpSrv.Serve(ln)
	}()

	addr := ln.Addr().String()
	return &liveEvalService{
		baseURL: "http://" + addr,
		wsURL:   "ws://" + addr + "/v1/events",
		workDir: rtCfg.WorkspaceBaseDir,
		store:   st,
		runtime: rt,
		httpSrv: httpSrv,
		cancel:  bgCancel,
	}, nil
}

func (s *liveEvalService) Close() {
	if s == nil {
		return
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = s.httpSrv.Shutdown(shutdownCtx)
	cancel()
	if s.cancel != nil {
		s.cancel()
	}
	if s.runtime != nil {
		s.runtime.Wait()
	}
	if s.store != nil {
		_ = s.store.Close()
	}
}

type evalHTTPClient struct {
	baseURL string
	wsURL   string
	hc      *http.Client
}

func newEvalHTTPClient(baseURL string) *evalHTTPClient {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	wsURL := "ws://" + strings.TrimPrefix(trimmed, "http://") + "/v1/events"
	return &evalHTTPClient{
		baseURL: trimmed,
		wsURL:   wsURL,
		hc:      &http.Client{Timeout: 10 * time.Second},
	}
}

func (c *evalHTTPClient) doJSON(
	ctx context.Context,
	method string,
	path string,
	token string,
	headers map[string]string,
	reqBody any,
	respOut any,
) (int, []byte, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return 0, nil, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return 0, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	rawResp, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if respOut != nil && len(bytes.TrimSpace(rawResp)) > 0 {
		if uErr := json.Unmarshal(rawResp, respOut); uErr != nil {
			return resp.StatusCode, rawResp, uErr
		}
	}
	return resp.StatusCode, rawResp, nil
}

func (c *evalHTTPClient) dialAndSubscribeWS(token string, sessionID domain.SessionID) (*websocket.Conn, error) {
	hdr := http.Header{}
	if token != "" {
		hdr.Set("Authorization", "Bearer "+token)
	}
	dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	conn, _, err := dialer.Dial(c.wsURL, hdr)
	if err != nil {
		return nil, err
	}
	if err := conn.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	subPayload, _ := json.Marshal(map[string]string{
		"type":      "subscribe",
		"sessionId": string(sessionID),
	})
	if err := conn.WriteMessage(websocket.TextMessage, subPayload); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_, err = waitWSEvent(conn, 3*time.Second, func(ev map[string]any) bool {
		t, _ := ev["type"].(string)
		sid, _ := ev["sessionId"].(string)
		return t == "subscribed" && sid == string(sessionID)
	})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func waitWSEvent(conn *websocket.Conn, timeout time.Duration, match func(ev map[string]any) bool) (map[string]any, error) {
	deadline := time.Now().Add(timeout)
	for {
		if err := conn.SetReadDeadline(deadline); err != nil {
			return nil, err
		}
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return nil, err
		}
		var ev map[string]any
		if err := json.Unmarshal(raw, &ev); err != nil {
			continue
		}
		if match(ev) {
			return ev, nil
		}
	}
}

type postMessageResponseDTO struct {
	TurnID   domain.TurnID  `json:"turnId"`
	Replayed bool           `json:"replayed"`
	Message  domain.Message `json:"message"`
	Cursor   int64          `json:"cursor"`
}

func (c *evalHTTPClient) postMessageAndWaitTurn(
	ctx context.Context,
	conn *websocket.Conn,
	token string,
	sessionID domain.SessionID,
	idemKey string,
	content string,
	timeout time.Duration,
) (postMessageResponseDTO, domain.Message, error) {
	var postRes postMessageResponseDTO
	status, raw, err := c.doJSON(
		ctx,
		http.MethodPost,
		fmt.Sprintf("/v1/sessions/%s/messages", sessionID),
		token,
		map[string]string{"Idempotency-Key": idemKey},
		map[string]any{"content": content},
		&postRes,
	)
	if err != nil {
		return postMessageResponseDTO{}, domain.Message{}, err
	}
	if status != http.StatusOK {
		return postMessageResponseDTO{}, domain.Message{}, fmt.Errorf("post message http %d: %s", status, string(raw))
	}

	asstMsg, err := waitTurnTerminalAssistantWS(conn, postRes.TurnID, timeout)
	if err != nil {
		return postRes, domain.Message{}, err
	}
	return postRes, asstMsg, nil
}

func waitTurnTerminalAssistantWS(conn *websocket.Conn, turnID domain.TurnID, timeout time.Duration) (domain.Message, error) {
	var terminal domain.Message
	_, err := waitWSEvent(conn, timeout, func(ev map[string]any) bool {
		evType, _ := ev["type"].(string)
		if evType != "message.completed" && evType != "message.error" && evType != "message.canceled" {
			return false
		}
		msgObj, ok := ev["message"]
		if !ok || msgObj == nil {
			return false
		}
		rawMsg, mErr := json.Marshal(msgObj)
		if mErr != nil {
			return false
		}
		var msg domain.Message
		if uErr := json.Unmarshal(rawMsg, &msg); uErr != nil {
			return false
		}
		if msg.Role != domain.MessageRoleAssistant || msg.TurnID != turnID {
			return false
		}
		if evType == "message.completed" && messageHasToolCall(msg) {
			return false
		}
		terminal = msg
		return true
	})
	if err != nil {
		return domain.Message{}, err
	}
	if terminal.Status != domain.MessageStatusComplete {
		errCode := ""
		if terminal.Error != nil {
			errCode = terminal.Error.Code + ": " + terminal.Error.Message
		}
		return terminal, fmt.Errorf("turn %s ended with status %s (%s)", turnID, terminal.Status, errCode)
	}
	return terminal, nil
}

func messageHasToolCall(msg domain.Message) bool {
	for _, p := range msg.Parts {
		if p.Kind == domain.ContentToolCall || p.ToolCall != nil {
			return true
		}
	}
	return false
}

func extractMessageText(msg domain.Message) string {
	var b strings.Builder
	for _, p := range msg.Parts {
		if p.Kind == domain.ContentText && p.Text != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

func writeOpenAIChatTextSSE(w http.ResponseWriter, model, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	chunk, _ := json.Marshal(map[string]any{
		"model": model,
		"choices": []map[string]any{
			{"index": 0, "delta": map[string]any{"content": text}},
		},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
	doneChunk, _ := json.Marshal(map[string]any{
		"model": model,
		"choices": []map[string]any{
			{"index": 0, "finish_reason": "stop", "delta": map[string]any{}},
		},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", doneChunk)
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
	chunk, _ := json.Marshal(map[string]any{
		"model": model,
		"choices": []map[string]any{
			{"index": 0, "delta": map[string]any{"tool_calls": wireCalls}},
		},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
	doneChunk, _ := json.Marshal(map[string]any{
		"model": model,
		"choices": []map[string]any{
			{"index": 0, "finish_reason": "tool_calls", "delta": map[string]any{}},
		},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", doneChunk)
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}
