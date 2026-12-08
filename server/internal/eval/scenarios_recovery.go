package eval

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	stdruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	_ "modernc.org/sqlite"

	"github.com/yosuang/philo/server/internal/domain"
)

const ScenarioNameRecovery = "sigkill_crash_recovery_and_single_delivery"

type RecoveryTrajectory struct {
	FirstProcessDeltaObserved  bool
	FirstProcessKilledBySignal bool
	PreRecoveryStreamingOnDisk bool
	InterruptedMessageID       domain.MessageID
	OriginalTurn1UserMsgID     domain.MessageID
	ReplayTurn1Flag            bool
	ReplayTurn1MessageID       domain.MessageID
	Turn1ID                    domain.TurnID
	Turn2ID                    domain.TurnID
	ExpectedTurn2ReplySubstr   string
	Messages                   []domain.Message
	Events                     []domain.BusinessEvent
	WSTurn2CompletedMsgIDs     []domain.MessageID
	SQLiteIntegrityResult      string
}

func GradeRecoveryTrajectory(tr RecoveryTrajectory) (int, error) {
	var ac assertionCounter

	if err := ac.require(tr.FirstProcessDeltaObserved, "process #1 did not stream message.delta before crash"); err != nil {
		return ac.count, err
	}
	if err := ac.require(tr.FirstProcessKilledBySignal, "process #1 was not terminated by SIGKILL"); err != nil {
		return ac.count, err
	}
	if err := ac.require(tr.PreRecoveryStreamingOnDisk, "crashed streaming message was not persisted in SQLite WAL before process #2 boot"); err != nil {
		return ac.count, err
	}
	if err := ac.require(tr.InterruptedMessageID != "", "missing interrupted assistant message id"); err != nil {
		return ac.count, err
	}

	var (
		foundInterruptedMsg bool
		turn1UserCount      int
		turn2UserCount      int
		turn2AsstComplete   []domain.Message
	)

	for _, m := range tr.Messages {
		if err := ac.require(m.Status != domain.MessageStatusStreaming, "stuck streaming ghost message remained: id=%s", m.ID); err != nil {
			return ac.count, err
		}
		if m.ID == tr.InterruptedMessageID {
			foundInterruptedMsg = true
			if err := ac.require(m.Role == domain.MessageRoleAssistant, "interrupted message %s has role %s, want assistant", m.ID, m.Role); err != nil {
				return ac.count, err
			}
			if err := ac.require(m.Status == domain.MessageStatusError, "interrupted message %s has status %s, want error", m.ID, m.Status); err != nil {
				return ac.count, err
			}
			errCode := ""
			if m.Error != nil {
				errCode = m.Error.Code
			}
			if err := ac.require(errCode == "interrupted", "interrupted message %s error code = %q, want interrupted", m.ID, errCode); err != nil {
				return ac.count, err
			}
		}
		if m.TurnID == tr.Turn1ID && m.Role == domain.MessageRoleUser {
			turn1UserCount++
		}
		if m.TurnID == tr.Turn2ID && m.Role == domain.MessageRoleUser {
			turn2UserCount++
		}
		if m.TurnID == tr.Turn2ID && m.Role == domain.MessageRoleAssistant && m.Status == domain.MessageStatusComplete {
			turn2AsstComplete = append(turn2AsstComplete, m)
		}
	}

	if err := ac.require(foundInterruptedMsg, "interrupted message %s missing from session transcript", tr.InterruptedMessageID); err != nil {
		return ac.count, err
	}
	if err := ac.require(tr.ReplayTurn1Flag, "replaying Idempotency-Key idem-crash-1 did not return replayed=true"); err != nil {
		return ac.count, err
	}
	if err := ac.require(tr.OriginalTurn1UserMsgID != "" && tr.ReplayTurn1MessageID == tr.OriginalTurn1UserMsgID, "replayed message id %q != original %q", tr.ReplayTurn1MessageID, tr.OriginalTurn1UserMsgID); err != nil {
		return ac.count, err
	}
	if err := ac.require(turn1UserCount == 1, "expected 1 user message for turn 1 after idempotency replay, got %d", turn1UserCount); err != nil {
		return ac.count, err
	}
	if err := ac.require(turn2UserCount == 1, "expected 1 user message for turn 2, got %d", turn2UserCount); err != nil {
		return ac.count, err
	}
	if err := ac.require(len(turn2AsstComplete) == 1, "expected 1 completed assistant message for turn 2, got %d", len(turn2AsstComplete)); err != nil {
		return ac.count, err
	}

	turn2Text := extractMessageText(turn2AsstComplete[0])
	if err := ac.require(strings.Contains(turn2Text, tr.ExpectedTurn2ReplySubstr), "turn 2 reply %q missing substring %q", turn2Text, tr.ExpectedTurn2ReplySubstr); err != nil {
		return ac.count, err
	}

	if err := ac.require(len(tr.Events) > 0, "session business events list is empty"); err != nil {
		return ac.count, err
	}

	var (
		prevCursor              int64
		foundInterruptedErrEvt  bool
		turn2CompletedEvtMsgIDs []domain.MessageID
	)

	for i, ev := range tr.Events {
		if err := ac.require(ev.Cursor > 0, "event[%d] has non-positive cursor %d", i, ev.Cursor); err != nil {
			return ac.count, err
		}
		if i > 0 {
			if err := ac.require(ev.Cursor > prevCursor, "non-monotonic event cursor at index %d: %d after %d", i, ev.Cursor, prevCursor); err != nil {
				return ac.count, err
			}
		}
		prevCursor = ev.Cursor

		if ev.EventType == "message.error" {
			var payloadMsg domain.Message
			if json.Unmarshal(ev.PayloadJSON, &payloadMsg) == nil && payloadMsg.ID == tr.InterruptedMessageID {
				if payloadMsg.Error != nil && payloadMsg.Error.Code == "interrupted" {
					foundInterruptedErrEvt = true
				}
			}
		}
		if ev.EventType == "message.completed" {
			var payloadMsg domain.Message
			if json.Unmarshal(ev.PayloadJSON, &payloadMsg) == nil {
				if payloadMsg.Role == domain.MessageRoleAssistant && payloadMsg.TurnID == tr.Turn2ID {
					turn2CompletedEvtMsgIDs = append(turn2CompletedEvtMsgIDs, payloadMsg.ID)
				}
			}
		}
	}

	if err := ac.require(foundInterruptedErrEvt, "missing durable message.error business event for interrupted message %s", tr.InterruptedMessageID); err != nil {
		return ac.count, err
	}
	if err := ac.require(len(turn2CompletedEvtMsgIDs) == 1, "expected 1 durable message.completed event for turn 2 assistant, got %d", len(turn2CompletedEvtMsgIDs)); err != nil {
		return ac.count, err
	}
	if err := ac.require(len(tr.WSTurn2CompletedMsgIDs) == 1, "expected 1 websocket message.completed delivery for turn 2, got %d", len(tr.WSTurn2CompletedMsgIDs)); err != nil {
		return ac.count, err
	}
	if err := ac.require(tr.WSTurn2CompletedMsgIDs[0] == turn2AsstComplete[0].ID, "websocket completed message id %s != transcript id %s", tr.WSTurn2CompletedMsgIDs[0], turn2AsstComplete[0].ID); err != nil {
		return ac.count, err
	}

	integrity := strings.ToLower(strings.TrimSpace(tr.SQLiteIntegrityResult))
	if err := ac.require(integrity == "ok", "SQLite PRAGMA integrity_check = %q, want ok", tr.SQLiteIntegrityResult); err != nil {
		return ac.count, err
	}

	return ac.count, nil
}

func NewRecoveryScenarioSpec(repoRoot string) ScenarioSpec {
	var binPath string
	return ScenarioSpec{
		Name: ScenarioNameRecovery,
		Setup: func(ctx context.Context) (func(), error) {
			root := strings.TrimSpace(repoRoot)
			if root == "" {
				var err error
				root, err = ResolveRepoRoot()
				if err != nil {
					return nil, err
				}
			}
			goBin, err := resolveGoBinary()
			if err != nil {
				return nil, err
			}
			binDir, err := os.MkdirTemp("", "philo-eval-server-bin-*")
			if err != nil {
				return nil, err
			}
			cleanup := func() {
				_ = os.RemoveAll(binDir)
			}
			target := filepath.Join(binDir, "philo-server")
			buildCmd := exec.CommandContext(ctx, goBin, "build", "-o", target, ".")
			buildCmd.Dir = filepath.Join(root, "server")
			buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
			out, err := buildCmd.CombinedOutput()
			if err != nil {
				return cleanup, fmt.Errorf("build philo-server: %w (%s)", err, strings.TrimSpace(string(out)))
			}
			binPath = target
			return cleanup, nil
		},
		Trial: func(ctx context.Context, env TrialEnv) (int, error) {
			return runRecoveryTrial(ctx, binPath, env)
		},
	}
}

func runRecoveryTrial(ctx context.Context, binPath string, env TrialEnv) (int, error) {
	const (
		authToken        = "tok-recovery-owner"
		authCreds        = authToken + "|actor-recovery|owner-recovery"
		turn1Prompt      = "CRASH_TURN_1: begin operational checkpoint report"
		turn2Prompt      = "FOLLOWUP_TURN_2: verify single delivery after SIGKILL"
		expectedTurn2Txt = "Post-SIGKILL turn 2 completed cleanly."
	)

	trialStop := make(chan struct{})
	var closeStopOnce sync.Once
	stopUpstreamHang := func() {
		closeStopOnce.Do(func() {
			close(trialStop)
		})
	}
	defer stopUpstreamHang()

	var crashTurnAttempts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)
			return
		}
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		lastUser := extractLastOpenAIChatUserText(rawBody)
		if strings.Contains(lastUser, "CRASH_TURN_1") {
			attempt := crashTurnAttempts.Add(1)
			if attempt == 1 {
				w.Header().Set("Content-Type", "text/event-stream")
				flusher, _ := w.(http.Flusher)
				chunk, _ := json.Marshal(map[string]any{
					"model": "recovery-mock-1",
					"choices": []map[string]any{
						{"index": 0, "delta": map[string]any{"content": "Streaming partial chunk before SIGKILL..."}},
					},
				})
				_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
				if flusher != nil {
					flusher.Flush()
				}
				select {
				case <-r.Context().Done():
				case <-trialStop:
				}
				return
			}
			writeOpenAIChatTextSSE(w, "recovery-mock-1", "Redriven turn 1 completed after orphan recovery.")
			return
		}
		writeOpenAIChatTextSSE(w, "recovery-mock-1", expectedTurn2Txt)
	}))
	defer upstream.Close()

	proc1, err := startPhiloChildProcess(ctx, binPath, env.DataDir, authCreds)
	if err != nil {
		return 0, fmt.Errorf("start philo-server #1: %w", err)
	}
	defer proc1.forceKillAndWait()

	client1 := newEvalHTTPClient(proc1.baseURL)
	if status, raw, err := client1.doJSON(ctx, http.MethodPost, "/v1/model-endpoints", authToken, nil, map[string]any{
		"id":             "ep-recovery",
		"label":          "Recovery Upstream",
		"dialect":        "openai-chat",
		"baseUrl":        upstream.URL + "/v1",
		"allowPlainHttp": true,
	}, nil); err != nil || status != http.StatusCreated {
		return 0, fmt.Errorf("create endpoint (#1) status=%d err=%v body=%s", status, err, string(raw))
	}

	if status, raw, err := client1.doJSON(ctx, http.MethodPut, "/v1/role-bindings/brain.primary", authToken, nil, map[string]any{
		"endpointId": "ep-recovery",
		"modelId":    "recovery-mock-1",
	}, nil); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("bind brain.primary (#1) status=%d err=%v body=%s", status, err, string(raw))
	}

	var createdAgent domain.Agent
	if status, raw, err := client1.doJSON(ctx, http.MethodPost, "/v1/agents", authToken, nil, map[string]any{
		"name":         "RecoveryEvalAgent",
		"instructions": "Respond deterministically.",
	}, &createdAgent); err != nil || status != http.StatusCreated {
		return 0, fmt.Errorf("create agent (#1) status=%d err=%v body=%s", status, err, string(raw))
	}

	var sess domain.Session
	if status, raw, err := client1.doJSON(ctx, http.MethodPost, fmt.Sprintf("/v1/agents/%s/sessions", createdAgent.ID), authToken, nil, map[string]any{}, &sess); err != nil || status != http.StatusCreated {
		return 0, fmt.Errorf("create session (#1) status=%d err=%v body=%s", status, err, string(raw))
	}

	ws1, err := client1.dialAndSubscribeWS(authToken, sess.ID)
	if err != nil {
		return 0, fmt.Errorf("subscribe ws (#1): %w", err)
	}
	defer ws1.Close()

	var post1 postMessageResponseDTO
	if status, raw, err := client1.doJSON(
		ctx,
		http.MethodPost,
		fmt.Sprintf("/v1/sessions/%s/messages", sess.ID),
		authToken,
		map[string]string{"Idempotency-Key": "idem-crash-1"},
		map[string]any{"content": turn1Prompt},
		&post1,
	); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("post message 1 (#1) status=%d err=%v body=%s", status, err, string(raw))
	}

	var interruptedMsgID domain.MessageID
	deltaEv, err := waitWSEvent(ws1, 4*time.Second, func(ev map[string]any) bool {
		t, _ := ev["type"].(string)
		td, _ := ev["textDelta"].(string)
		mid, _ := ev["messageId"].(string)
		if t == "message.delta" && td != "" && mid != "" {
			interruptedMsgID = domain.MessageID(mid)
			return true
		}
		return false
	})
	firstDeltaObserved := err == nil && deltaEv != nil && interruptedMsgID != ""
	if !firstDeltaObserved {
		return 0, fmt.Errorf("wait for mid-stream message.delta before SIGKILL: %w", err)
	}

	killedBySig, err := proc1.killWithSIGKILLAndWait()
	if err != nil {
		return 0, fmt.Errorf("SIGKILL philo-server #1: %w", err)
	}
	_ = ws1.Close()
	stopUpstreamHang()

	dbPath := filepath.Join(env.DataDir, "philo.db")
	preRecoveryStreaming, err := verifyStreamingAndExpireDeadLeases(ctx, dbPath, interruptedMsgID)
	if err != nil {
		return 0, fmt.Errorf("inspect crashed sqlite state: %w", err)
	}

	proc2, err := startPhiloChildProcess(ctx, binPath, env.DataDir, authCreds)
	if err != nil {
		return 0, fmt.Errorf("start philo-server #2: %w", err)
	}
	defer proc2.forceKillAndWait()

	client2 := newEvalHTTPClient(proc2.baseURL)
	if err := waitForBootRecoveryAndSettledTurn1(ctx, client2, authToken, sess.ID, interruptedMsgID, post1.TurnID, 5*time.Second); err != nil {
		return 0, err
	}

	var replay1 postMessageResponseDTO
	if status, raw, err := client2.doJSON(
		ctx,
		http.MethodPost,
		fmt.Sprintf("/v1/sessions/%s/messages", sess.ID),
		authToken,
		map[string]string{"Idempotency-Key": "idem-crash-1"},
		map[string]any{"content": turn1Prompt},
		&replay1,
	); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("replay idem-crash-1 (#2) status=%d err=%v body=%s", status, err, string(raw))
	}

	ws2, err := client2.dialAndSubscribeWS(authToken, sess.ID)
	if err != nil {
		return 0, fmt.Errorf("subscribe ws (#2): %w", err)
	}
	defer ws2.Close()

	var post2 postMessageResponseDTO
	if status, raw, err := client2.doJSON(
		ctx,
		http.MethodPost,
		fmt.Sprintf("/v1/sessions/%s/messages", sess.ID),
		authToken,
		map[string]string{"Idempotency-Key": "idem-followup-2"},
		map[string]any{"content": turn2Prompt},
		&post2,
	); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("post message 2 (#2) status=%d err=%v body=%s", status, err, string(raw))
	}

	wsTurn2CompletedIDs, err := collectTurn2WSCompletions(ws2, post2.TurnID, 4*time.Second)
	if err != nil {
		return 0, fmt.Errorf("await turn 2 ws completion: %w", err)
	}
	_ = ws2.Close()

	var msgsResp struct {
		Messages []domain.Message `json:"messages"`
	}
	if status, raw, err := client2.doJSON(ctx, http.MethodGet, fmt.Sprintf("/v1/sessions/%s/messages?limit=500", sess.ID), authToken, nil, nil, &msgsResp); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("list messages (#2) status=%d err=%v body=%s", status, err, string(raw))
	}

	var evtsResp struct {
		Events []domain.BusinessEvent `json:"events"`
	}
	if status, raw, err := client2.doJSON(ctx, http.MethodGet, fmt.Sprintf("/v1/sessions/%s/events?after=0&limit=500", sess.ID), authToken, nil, nil, &evtsResp); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("list events (#2) status=%d err=%v body=%s", status, err, string(raw))
	}

	if err := proc2.terminateGracefully(3 * time.Second); err != nil {
		return 0, fmt.Errorf("shutdown philo-server #2: %w", err)
	}

	integrity, err := runSQLiteIntegrityCheck(ctx, dbPath)
	if err != nil {
		return 0, fmt.Errorf("sqlite integrity_check: %w", err)
	}

	return GradeRecoveryTrajectory(RecoveryTrajectory{
		FirstProcessDeltaObserved:  firstDeltaObserved,
		FirstProcessKilledBySignal: killedBySig,
		PreRecoveryStreamingOnDisk: preRecoveryStreaming,
		InterruptedMessageID:       interruptedMsgID,
		OriginalTurn1UserMsgID:     post1.Message.ID,
		ReplayTurn1Flag:            replay1.Replayed,
		ReplayTurn1MessageID:       replay1.Message.ID,
		Turn1ID:                    post1.TurnID,
		Turn2ID:                    post2.TurnID,
		ExpectedTurn2ReplySubstr:   expectedTurn2Txt,
		Messages:                   msgsResp.Messages,
		Events:                     evtsResp.Events,
		WSTurn2CompletedMsgIDs:     wsTurn2CompletedIDs,
		SQLiteIntegrityResult:      integrity,
	})
}

type philoChildProcess struct {
	baseURL string
	cmd     *exec.Cmd
	doneCh  chan error
	stderr  *bytes.Buffer

	mu       sync.Mutex
	waited   bool
	finalErr error
}

func startPhiloChildProcess(ctx context.Context, binPath string, dataDir string, authCreds string) (*philoChildProcess, error) {
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		addr, err := reserveEphemeralLoopbackAddr()
		if err != nil {
			return nil, err
		}
		stderr := &bytes.Buffer{}
		cmd := exec.Command(binPath)
		cmd.Env = []string{
			"PATH=/usr/bin:/bin:/usr/sbin:/sbin",
			"HOME=" + dataDir,
			"PHILO_DATA_DIR=" + dataDir,
			"PHILO_HTTP_ADDR=" + addr,
			"PHILO_AUTH_CREDENTIALS=" + authCreds,
		}
		cmd.Stdout = io.Discard
		cmd.Stderr = stderr

		if err := cmd.Start(); err != nil {
			return nil, err
		}
		p := &philoChildProcess{
			baseURL: "http://" + addr,
			cmd:     cmd,
			doneCh:  make(chan error, 1),
			stderr:  stderr,
		}
		go func() {
			p.doneCh <- cmd.Wait()
		}()

		if err := p.waitUntilHealthy(ctx, 3*time.Second); err == nil {
			return p, nil
		} else {
			lastErr = fmt.Errorf("%w (stderr=%s)", err, strings.TrimSpace(stderr.String()))
			p.forceKillAndWait()
		}
	}
	return nil, lastErr
}

func (p *philoChildProcess) waitResult() error {
	p.mu.Lock()
	if p.waited {
		err := p.finalErr
		p.mu.Unlock()
		return err
	}
	p.mu.Unlock()

	err := <-p.doneCh

	p.mu.Lock()
	if !p.waited {
		p.waited = true
		p.finalErr = err
	}
	out := p.finalErr
	p.mu.Unlock()
	return out
}

func (p *philoChildProcess) waitUntilHealthy(ctx context.Context, timeout time.Duration) error {
	hc := &http.Client{Timeout: 400 * time.Millisecond}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case err := <-p.doneCh:
			p.mu.Lock()
			p.waited = true
			p.finalErr = err
			p.mu.Unlock()
			return fmt.Errorf("process exited before health ready: %v", err)
		default:
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/v1/health", nil)
		if err != nil {
			return err
		}
		resp, err := hc.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(8 * time.Millisecond)
	}
	return errors.New("timed out waiting for /v1/health")
}

func (p *philoChildProcess) killWithSIGKILLAndWait() (bool, error) {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return false, errors.New("child process not running")
	}
	if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return false, err
	}
	waitErr := p.waitResult()
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() && ws.Signal() == syscall.SIGKILL {
			return true, nil
		}
	}
	if waitErr != nil {
		return true, nil
	}
	return false, errors.New("expected non-zero signal termination from SIGKILL")
}

func (p *philoChildProcess) terminateGracefully(timeout time.Duration) error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	p.mu.Lock()
	alreadyDone := p.waited
	p.mu.Unlock()
	if alreadyDone {
		return nil
	}

	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case err := <-p.doneCh:
		p.mu.Lock()
		p.waited = true
		p.finalErr = err
		p.mu.Unlock()
		return nil
	case <-timer.C:
		_ = p.cmd.Process.Kill()
		_ = p.waitResult()
		return errors.New("timed out waiting for graceful SIGTERM shutdown")
	}
}

func (p *philoChildProcess) forceKillAndWait() {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return
	}
	p.mu.Lock()
	alreadyDone := p.waited
	p.mu.Unlock()
	if alreadyDone {
		return
	}
	_ = p.cmd.Process.Kill()
	_ = p.waitResult()
}

func reserveEphemeralLoopbackAddr() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr, nil
}

func resolveGoBinary() (string, error) {
	candidates := []string{
		filepath.Join(stdruntime.GOROOT(), "bin", "go"),
	}
	if home := strings.TrimSpace(os.Getenv("HOME")); home != "" {
		candidates = append(candidates, filepath.Join(home, ".local", "share", "mise", "installs", "go", "1.27.3", "bin", "go"))
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return c, nil
		}
	}
	if p, err := exec.LookPath("go"); err == nil {
		return p, nil
	}
	return "", errors.New("go toolchain binary not found")
}

func sqliteFileDSN(dbPath string, queryParams string) (string, error) {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return "", err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(absPath)}
	if queryParams == "" {
		return u.String(), nil
	}
	return u.String() + "?" + queryParams, nil
}

func verifyStreamingAndExpireDeadLeases(ctx context.Context, dbPath string, interruptedMsgID domain.MessageID) (bool, error) {
	dsn, err := sqliteFileDSN(dbPath, "_busy_timeout=5000&_foreign_keys=1&_journal_mode=WAL&_synchronous=NORMAL&_txlock=immediate")
	if err != nil {
		return false, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return false, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	var status string
	if err := db.QueryRowContext(ctx, `SELECT status FROM messages WHERE id = ?`, string(interruptedMsgID)).Scan(&status); err != nil {
		return false, err
	}
	wasStreaming := status == string(domain.MessageStatusStreaming)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return wasStreaming, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `UPDATE session_leases SET expires_at = 1 WHERE holder_id <> ''`); err != nil {
		return wasStreaming, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE inbox_events SET claim_expires_at = 1 WHERE status = 'claimed'`); err != nil {
		return wasStreaming, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE timers SET claim_expires_at = 1 WHERE claimed_by <> ''`); err != nil {
		return wasStreaming, err
	}
	if err := tx.Commit(); err != nil {
		return wasStreaming, err
	}
	return wasStreaming, db.Close()
}

func runSQLiteIntegrityCheck(ctx context.Context, dbPath string) (string, error) {
	dsn, err := sqliteFileDSN(dbPath, "_busy_timeout=5000&_query_only=1")
	if err != nil {
		return "", err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return "", err
	}
	defer db.Close()

	rows, err := db.QueryContext(ctx, `PRAGMA integrity_check`)
	if err != nil {
		return "", err
	}
	defer rows.Close()

	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return "", err
		}
		lines = append(lines, strings.TrimSpace(line))
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return strings.Join(lines, "; "), nil
}

func waitForBootRecoveryAndSettledTurn1(
	ctx context.Context,
	client *evalHTTPClient,
	token string,
	sessionID domain.SessionID,
	interruptedMsgID domain.MessageID,
	turn1ID domain.TurnID,
	timeout time.Duration,
) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var msgsResp struct {
			Messages []domain.Message `json:"messages"`
		}
		status, _, err := client.doJSON(ctx, http.MethodGet, fmt.Sprintf("/v1/sessions/%s/messages?limit=500", sessionID), token, nil, nil, &msgsResp)
		if err == nil && status == http.StatusOK {
			var (
				interruptedRecovered bool
				anyStreaming         bool
				turn1RedriveDone     bool
			)
			for _, m := range msgsResp.Messages {
				if m.Status == domain.MessageStatusStreaming {
					anyStreaming = true
				}
				if m.ID == interruptedMsgID && m.Status == domain.MessageStatusError && m.Error != nil && m.Error.Code == "interrupted" {
					interruptedRecovered = true
				}
				if m.TurnID == turn1ID && m.Role == domain.MessageRoleAssistant && m.Status == domain.MessageStatusComplete {
					turn1RedriveDone = true
				}
			}
			if interruptedRecovered && !anyStreaming && turn1RedriveDone {
				return nil
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	return errors.New("timed out waiting for boot-time RecoverOrphans and reclaimed turn 1 settlement")
}

func collectTurn2WSCompletions(conn *websocket.Conn, turn2ID domain.TurnID, timeout time.Duration) ([]domain.MessageID, error) {
	var completedIDs []domain.MessageID
	_, err := waitWSEvent(conn, timeout, func(ev map[string]any) bool {
		t, _ := ev["type"].(string)
		if t != "message.completed" {
			return false
		}
		msgObj, ok := ev["message"]
		if !ok || msgObj == nil {
			return false
		}
		raw, err := json.Marshal(msgObj)
		if err != nil {
			return false
		}
		var msg domain.Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			return false
		}
		if msg.Role == domain.MessageRoleAssistant && msg.TurnID == turn2ID && !messageHasToolCall(msg) {
			completedIDs = append(completedIDs, msg.ID)
			return true
		}
		return false
	})
	if err != nil {
		return nil, err
	}

	drainDeadline := time.Now().Add(20 * time.Millisecond)
	for time.Now().Before(drainDeadline) {
		_ = conn.SetReadDeadline(drainDeadline)
		_, raw, rErr := conn.ReadMessage()
		if rErr != nil {
			break
		}
		var ev map[string]any
		if json.Unmarshal(raw, &ev) != nil {
			continue
		}
		if t, _ := ev["type"].(string); t == "message.completed" {
			if rawMsg, mErr := json.Marshal(ev["message"]); mErr == nil {
				var msg domain.Message
				if json.Unmarshal(rawMsg, &msg) == nil && msg.Role == domain.MessageRoleAssistant && msg.TurnID == turn2ID && !messageHasToolCall(msg) {
					completedIDs = append(completedIDs, msg.ID)
				}
			}
		}
	}
	return completedIDs, nil
}

func extractLastOpenAIChatUserText(rawBody []byte) string {
	var payload struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(rawBody, &payload) != nil {
		return ""
	}
	for i := len(payload.Messages) - 1; i >= 0; i-- {
		m := payload.Messages[i]
		if m.Role != "user" {
			continue
		}
		var s string
		if json.Unmarshal(m.Content, &s) == nil {
			return s
		}
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(m.Content, &parts) == nil {
			var b strings.Builder
			for _, p := range parts {
				if p.Text != "" {
					b.WriteString(p.Text)
				}
			}
			return b.String()
		}
	}
	return ""
}
