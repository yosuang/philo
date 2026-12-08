package hands_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/hands"
)

func TestRegistryOrthogonalityAndDisabledHands(t *testing.T) {
	t.Parallel()

	reg := hands.NewDefaultRegistry()
	if got := reg.SandboxDrivers(); !slices.Equal(got, []string{"local-os-sandbox", "none"}) {
		t.Fatalf("default SandboxDrivers = %v", got)
	}
	if got := reg.CodingDrivers(); !slices.Equal(got, []string{"disabled"}) {
		t.Fatalf("default CodingDrivers = %v", got)
	}

	if _, err := reg.Sandbox("unknown"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unknown sandbox driver, got %v", err)
	}
	if _, err := reg.Coding("unknown"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unknown coding driver, got %v", err)
	}

	noneHand, err := reg.Sandbox(hands.DriverSandboxNone)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := noneHand.Exec(ctx, hands.ExecRequest{WorkDir: t.TempDir(), Program: "true"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("none sandbox Exec err = %v, want ErrForbidden", err)
	}
	if _, err := noneHand.ReadFile(ctx, t.TempDir(), "a.txt", 64); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("none sandbox ReadFile err = %v, want ErrForbidden", err)
	}
	if err := noneHand.WriteFile(ctx, t.TempDir(), "a.txt", []byte("x")); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("none sandbox WriteFile err = %v, want ErrForbidden", err)
	}

	disabledCoding, err := reg.Coding(hands.DriverCodingDisabled)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := disabledCoding.SubmitTask(ctx, hands.CodingTaskRequest{Prompt: "fix bug"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("disabled coding SubmitTask err = %v, want ErrForbidden", err)
	}
	if _, err := disabledCoding.GetTask(ctx, "t1"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("disabled coding GetTask err = %v, want ErrForbidden", err)
	}
	if err := disabledCoding.StreamTaskEvents(ctx, "t1", "", func(hands.CodingTaskEvent) error { return nil }); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("disabled coding StreamTaskEvents err = %v, want ErrForbidden", err)
	}
	if err := disabledCoding.CancelTask(ctx, "t1"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("disabled coding CancelTask err = %v, want ErrForbidden", err)
	}

	regCodingOnly := hands.NewDefaultRegistry(hands.DefaultRegistryConfig{
		RemoteCoding: &hands.RemoteEndpointConfig{BaseURL: "http://127.0.0.1:9999"},
	})
	if got := regCodingOnly.SandboxDrivers(); !slices.Equal(got, []string{"local-os-sandbox", "none"}) {
		t.Fatalf("SandboxDrivers mutated when configuring RemoteCoding: %v", got)
	}
	if got := regCodingOnly.CodingDrivers(); !slices.Equal(got, []string{"disabled", "remote-coding-task"}) {
		t.Fatalf("CodingDrivers = %v, want [disabled remote-coding-task]", got)
	}
}

func TestLocalOSSandboxIsolationEnvStrippingAndSeatbeltEnforcement(t *testing.T) {
	t.Setenv("PHILO_VAULT_KEY", "secret-must-not-leak")
	t.Setenv("PHILO_AUTH_CREDENTIALS", "owner:super-secret-token")

	workDir := t.TempDir()
	outsideDir, err := os.MkdirTemp("", "outside-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(outsideDir)
	})

	hand := hands.NewLocalOSSandboxHand(hands.LocalOSSandboxConfig{})
	ctx := context.Background()

	res, err := hand.Exec(ctx, hands.ExecRequest{
		WorkDir: workDir,
		Program: "/bin/sh",
		Args:    []string{"-c", "/usr/bin/env && printf 'sandbox-ok' > ok.txt"},
	})
	if err != nil {
		t.Fatalf("Exec inside workspace failed: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", res.ExitCode, res.Stderr)
	}
	if strings.Contains(res.Stdout, "PHILO_VAULT_KEY") || strings.Contains(res.Stdout, "secret-must-not-leak") || strings.Contains(res.Stdout, "PHILO_AUTH_CREDENTIALS") {
		t.Fatalf("host secret leaked into sandbox env:\n%s", res.Stdout)
	}
	if !strings.Contains(res.Stdout, "TMPDIR=") || !strings.Contains(res.Stdout, ".philo-tmp") {
		t.Fatalf("expected isolated TMPDIR inside workspace, got:\n%s", res.Stdout)
	}

	written, err := os.ReadFile(filepath.Join(workDir, "ok.txt"))
	if err != nil {
		t.Fatalf("expected ok.txt inside workspace: %v", err)
	}
	if string(written) != "sandbox-ok" {
		t.Fatalf("ok.txt content = %q, want %q", string(written), "sandbox-ok")
	}

	tmpInfo, err := os.Lstat(filepath.Join(workDir, ".philo-tmp"))
	if err != nil {
		t.Fatalf("expected .philo-tmp dir: %v", err)
	}
	if tmpInfo.Mode().Perm() != 0o700 {
		t.Fatalf(".philo-tmp permissions = %o, want 0700", tmpInfo.Mode().Perm())
	}

	if runtime.GOOS == "darwin" {
		if _, statErr := os.Stat("/usr/bin/sandbox-exec"); statErr != nil {
			t.Fatalf("expected /usr/bin/sandbox-exec on darwin: %v", statErr)
		}
	}

	pwnFile := filepath.Join(outsideDir, "pwn.txt")
	escapeRes, err := hand.Exec(ctx, hands.ExecRequest{
		WorkDir: workDir,
		Program: "/bin/sh",
		Args:    []string{"-c", fmt.Sprintf("echo pwned > %q", pwnFile)},
	})
	if err != nil {
		t.Fatalf("Exec escape attempt returned unexpected error: %v", err)
	}
	if escapeRes.ExitCode == 0 {
		t.Fatalf("expected non-zero exit code when writing outside workspace, got 0")
	}
	if _, statErr := os.Stat(pwnFile); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("outside pwn.txt must not exist, statErr=%v", statErr)
	}

	escapeLink := filepath.Join(workDir, "escape_link")
	if err := os.Symlink(outsideDir, escapeLink); err != nil {
		t.Fatal(err)
	}
	symPwn := filepath.Join(outsideDir, "sym_pwn.txt")
	symRes, err := hand.Exec(ctx, hands.ExecRequest{
		WorkDir: workDir,
		Program: "/bin/sh",
		Args:    []string{"-c", "echo pwned > escape_link/sym_pwn.txt"},
	})
	if err != nil {
		t.Fatalf("Exec symlink escape attempt returned unexpected error: %v", err)
	}
	if symRes.ExitCode == 0 {
		t.Fatalf("expected non-zero exit code when writing through symlink outside workspace")
	}
	if _, statErr := os.Stat(symPwn); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("outside sym_pwn.txt must not exist, statErr=%v", statErr)
	}
}

func TestLocalOSSandboxNetworkGateAndAllowlistAndBounds(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	ctx := context.Background()
	hand := hands.NewLocalOSSandboxHand(hands.LocalOSSandboxConfig{})

	disallowedPrograms := []string{
		"../bin/sh",
		"sh;id",
		"/tmp/evil",
		"python3",
		"./script.sh",
	}
	for _, prog := range disallowedPrograms {
		if _, err := hand.Exec(ctx, hands.ExecRequest{WorkDir: workDir, Program: prog}); err == nil {
			t.Fatalf("expected error for disallowed program %q", prog)
		}
	}

	if _, err := hand.Exec(ctx, hands.ExecRequest{
		WorkDir: workDir,
		Program: "echo",
		Args:    []string{"bad\x00arg"},
	}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for null byte arg, got %v", err)
	}

	truncRes, err := hand.Exec(ctx, hands.ExecRequest{
		WorkDir:        workDir,
		Program:        "/bin/sh",
		Args:           []string{"-c", "head -c 2048 /dev/zero | tr '\\0' 'Z'"},
		MaxOutputBytes: 128,
	})
	if err != nil {
		t.Fatalf("bounded output Exec failed: %v", err)
	}
	if truncRes.ExitCode != 0 || !truncRes.Truncated || len(truncRes.Stdout) != 128 {
		t.Fatalf("expected truncated 128-byte stdout, got exit=%d truncated=%v len=%d", truncRes.ExitCode, truncRes.Truncated, len(truncRes.Stdout))
	}

	_, timeoutErr := hand.Exec(ctx, hands.ExecRequest{
		WorkDir: workDir,
		Program: "/bin/sh",
		Args:    []string{"-c", "sleep 5"},
		Timeout: 60 * time.Millisecond,
	})
	if !errors.Is(timeoutErr, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", timeoutErr)
	}

	if runtime.GOOS == "darwin" {
		if _, statErr := os.Stat("/usr/bin/nc"); statErr == nil {
			ln, listenErr := net.Listen("tcp", "127.0.0.1:0")
			if listenErr != nil {
				t.Fatal(listenErr)
			}
			defer ln.Close()
			go func() {
				for {
					conn, acceptErr := ln.Accept()
					if acceptErr != nil {
						return
					}
					_ = conn.Close()
				}
			}()

			_, port, _ := net.SplitHostPort(ln.Addr().String())
			netHand := hands.NewLocalOSSandboxHand(hands.LocalOSSandboxConfig{
				AllowedPrograms: []string{"nc"},
			})

			deniedNet, err := netHand.Exec(ctx, hands.ExecRequest{
				WorkDir:      workDir,
				Program:      "/usr/bin/nc",
				Args:         []string{"-z", "-w", "1", "127.0.0.1", port},
				AllowNetwork: false,
			})
			if err != nil {
				t.Fatal(err)
			}
			if deniedNet.ExitCode == 0 {
				t.Fatalf("expected network connection to be blocked when AllowNetwork=false")
			}

			allowedNet, err := netHand.Exec(ctx, hands.ExecRequest{
				WorkDir:      workDir,
				Program:      "/usr/bin/nc",
				Args:         []string{"-z", "-w", "1", "127.0.0.1", port},
				AllowNetwork: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			if allowedNet.ExitCode != 0 {
				t.Fatalf("expected network connection to succeed when AllowNetwork=true, stderr=%q", allowedNet.Stderr)
			}
		}
	}
}

func TestLocalOSSandboxReadWriteFileBlocksSymlinksAndTraversal(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	workDir := filepath.Join(parent, "ws")
	sibling := filepath.Join(parent, "ws-evil")
	outside := t.TempDir()

	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sibling, 0o700); err != nil {
		t.Fatal(err)
	}

	hand := hands.NewLocalOSSandboxHand(hands.LocalOSSandboxConfig{})
	ctx := context.Background()

	payload := []byte("hello safe workspace")
	if err := hand.WriteFile(ctx, workDir, "nested/dir/hello.txt", payload); err != nil {
		t.Fatalf("WriteFile valid failed: %v", err)
	}
	got, err := hand.ReadFile(ctx, workDir, "nested/dir/hello.txt", 1024)
	if err != nil {
		t.Fatalf("ReadFile valid failed: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("ReadFile content = %q, want %q", string(got), string(payload))
	}

	if _, err := hand.ReadFile(ctx, workDir, "nested/dir/hello.txt", 5); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput when file exceeds maxBytes, got %v", err)
	}

	outsideSecret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideSecret, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	extLink := filepath.Join(workDir, "ext_sym.txt")
	if err := os.Symlink(outsideSecret, extLink); err != nil {
		t.Fatal(err)
	}
	intLink := filepath.Join(workDir, "int_sym.txt")
	if err := os.Symlink(filepath.Join(workDir, "nested/dir/hello.txt"), intLink); err != nil {
		t.Fatal(err)
	}

	badPaths := []string{
		"../ws-evil/escape.txt",
		"../../outside.txt",
		"ext_sym.txt",
		"int_sym.txt",
	}
	for _, p := range badPaths {
		if _, err := hand.ReadFile(ctx, workDir, p, 1024); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("ReadFile(%q) err = %v, want ErrForbidden", p, err)
		}
		if err := hand.WriteFile(ctx, workDir, p, []byte("overwrite")); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("WriteFile(%q) err = %v, want ErrForbidden", p, err)
		}
	}
}

func TestRemoteSandboxHandHTTPAdapter(t *testing.T) {
	t.Parallel()

	const token = "sandbox-bearer-secret"
	files := make(map[string][]byte)
	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/sandbox/exec":
			var req hands.ExecRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(hands.ExecResult{
				ExitCode: 0,
				Stdout:   req.Program + ":" + strings.Join(req.Args, ","),
			})
		case "/v1/sandbox/files/write":
			var req hands.RemoteWriteFileRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			files[req.WorkDir+":"+req.Path] = req.Content
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case "/v1/sandbox/files/read":
			var req hands.RemoteReadFileRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			data, ok := files[req.WorkDir+":"+req.Path]
			mu.Unlock()
			if !ok {
				http.Error(w, "missing", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(hands.RemoteReadFileResponse{Content: data})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	reg := hands.NewDefaultRegistry(hands.DefaultRegistryConfig{
		RemoteSandbox: &hands.RemoteEndpointConfig{
			BaseURL:     srv.URL,
			BearerToken: token,
			HTTPClient:  srv.Client(),
		},
	})

	hand, err := reg.Sandbox(hands.DriverSandboxRemote)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	execRes, err := hand.Exec(ctx, hands.ExecRequest{
		WorkDir: "/workspace",
		Program: "echo",
		Args:    []string{"hello", "remote"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if execRes.Stdout != "echo:hello,remote" {
		t.Fatalf("unexpected remote stdout: %q", execRes.Stdout)
	}

	if err := hand.WriteFile(ctx, "/workspace", "a.txt", []byte("remote-bytes")); err != nil {
		t.Fatal(err)
	}
	readBack, err := hand.ReadFile(ctx, "/workspace", "a.txt", 1024)
	if err != nil {
		t.Fatal(err)
	}
	if string(readBack) != "remote-bytes" {
		t.Fatalf("ReadFile = %q, want remote-bytes", string(readBack))
	}

	badAuthHand, err := hands.NewRemoteSandboxHand(hands.RemoteEndpointConfig{
		BaseURL:     srv.URL,
		BearerToken: "wrong-token",
		HTTPClient:  srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := badAuthHand.Exec(ctx, hands.ExecRequest{Program: "echo"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden on 401, got %v", err)
	}
}

func TestRemoteCodingHandIdempotentSubmitAndSSEReconnectResume(t *testing.T) {
	t.Parallel()

	const token = "coding-bearer-secret"

	var (
		mu             sync.Mutex
		idempotentSeen = make(map[string]hands.CodingTaskSnapshot)
		taskSeq        int
		canceled       = make(map[string]bool)
		streamCalls    atomic.Int32
	)

	allEvents := []hands.CodingTaskEvent{
		{Cursor: "cur-1", ExternalTaskID: "task-1", Type: "task.queued", Status: domain.HandTaskQueued, Summary: "queued"},
		{Cursor: "cur-2", ExternalTaskID: "task-1", Type: "task.running", Status: domain.HandTaskRunning, Summary: "editing files"},
		{Cursor: "cur-3", ExternalTaskID: "task-1", Type: "task.progress", Status: domain.HandTaskRunning, Summary: "running tests"},
		{Cursor: "cur-4", ExternalTaskID: "task-1", Type: "task.completed", Status: domain.HandTaskCompleted, Summary: "done"},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/coding/tasks":
			idemKey := r.Header.Get("Idempotency-Key")
			if idemKey == "" {
				http.Error(w, "missing Idempotency-Key", http.StatusBadRequest)
				return
			}
			var req hands.CodingTaskRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			snap, exists := idempotentSeen[idemKey]
			if !exists {
				taskSeq++
				snap = hands.CodingTaskSnapshot{
					ExternalTaskID: fmt.Sprintf("task-%d", taskSeq),
					Status:         domain.HandTaskQueued,
					Summary:        req.Prompt,
				}
				idempotentSeen[idemKey] = snap
			}
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(snap)

		case r.Method == http.MethodGet && r.URL.Path == "/v1/coding/tasks/task-1":
			mu.Lock()
			isCanceled := canceled["task-1"]
			mu.Unlock()
			status := domain.HandTaskRunning
			if isCanceled {
				status = domain.HandTaskCanceled
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(hands.CodingTaskSnapshot{
				ExternalTaskID: "task-1",
				Status:         status,
				LastCursor:     "cur-2",
			})

		case r.Method == http.MethodPost && r.URL.Path == "/v1/coding/tasks/task-1/cancel":
			mu.Lock()
			canceled["task-1"] = true
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodGet && r.URL.Path == "/v1/coding/tasks/task-1/events":
			afterQuery := r.URL.Query().Get("after")
			lastEventHeader := r.Header.Get("Last-Event-ID")
			callNum := streamCalls.Add(1)

			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)

			if callNum == 1 {
				for _, ev := range allEvents[:2] {
					raw, _ := json.Marshal(ev)
					_, _ = fmt.Fprintf(w, ": keepalive\nid: %s\nevent: %s\ndata: %s\n\n", ev.Cursor, ev.Type, string(raw))
				}
				if flusher != nil {
					flusher.Flush()
				}
				return
			}

			if callNum == 2 {
				if afterQuery != "cur-2" || lastEventHeader != "cur-2" {
					http.Error(w, fmt.Sprintf("cursor mismatch after=%q header=%q", afterQuery, lastEventHeader), http.StatusBadRequest)
					return
				}
				for _, ev := range allEvents[1:3] {
					raw, _ := json.Marshal(ev)
					_, _ = fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", ev.Cursor, ev.Type, string(raw))
				}
				if flusher != nil {
					flusher.Flush()
				}
				if hj, ok := w.(http.Hijacker); ok {
					conn, _, hjErr := hj.Hijack()
					if hjErr == nil {
						_ = conn.Close()
						return
					}
				}
				return
			}

			if afterQuery != "cur-3" || lastEventHeader != "cur-3" {
				http.Error(w, fmt.Sprintf("reconnect cursor mismatch after=%q header=%q", afterQuery, lastEventHeader), http.StatusBadRequest)
				return
			}
			for _, ev := range allEvents[2:] {
				raw, _ := json.Marshal(ev)
				_, _ = fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", ev.Cursor, ev.Type, string(raw))
			}
			_, _ = fmt.Fprintf(w, "event: done\ndata: [DONE]\n\n")
			if flusher != nil {
				flusher.Flush()
			}

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	reg := hands.NewDefaultRegistry(hands.DefaultRegistryConfig{
		RemoteCoding: &hands.RemoteEndpointConfig{
			BaseURL:     srv.URL,
			BearerToken: token,
			HTTPClient:  srv.Client(),
		},
	})

	coding, err := reg.Coding(hands.DriverCodingRemoteTask)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	snap1, err := coding.SubmitTask(ctx, hands.CodingTaskRequest{
		IdempotencyKey: "idem-abc-1",
		RepoRef:        "github.com/yosuang/philo",
		Prompt:         "Implement feature X",
	})
	if err != nil {
		t.Fatal(err)
	}
	snap2, err := coding.SubmitTask(ctx, hands.CodingTaskRequest{
		IdempotencyKey: "idem-abc-1",
		RepoRef:        "github.com/yosuang/philo",
		Prompt:         "Implement feature X",
	})
	if err != nil {
		t.Fatal(err)
	}
	if snap1.ExternalTaskID != "task-1" || snap2.ExternalTaskID != "task-1" {
		t.Fatalf("idempotent SubmitTask returned %q and %q, want both task-1", snap1.ExternalTaskID, snap2.ExternalTaskID)
	}

	var received []string
	var lastCursor string
	err = coding.StreamTaskEvents(ctx, "task-1", "", func(ev hands.CodingTaskEvent) error {
		received = append(received, ev.Cursor)
		lastCursor = ev.Cursor
		return nil
	})
	if err != nil {
		t.Fatalf("first StreamTaskEvents failed: %v", err)
	}
	if !slices.Equal(received, []string{"cur-1", "cur-2"}) {
		t.Fatalf("after first stream got %v, want [cur-1 cur-2]", received)
	}

	err = coding.StreamTaskEvents(ctx, "task-1", lastCursor, func(ev hands.CodingTaskEvent) error {
		received = append(received, ev.Cursor)
		lastCursor = ev.Cursor
		return nil
	})
	if err != nil {
		t.Fatalf("resumed StreamTaskEvents failed: %v", err)
	}
	if !slices.Equal(received, []string{"cur-1", "cur-2", "cur-3", "cur-4"}) {
		t.Fatalf("full event sequence = %v, want [cur-1 cur-2 cur-3 cur-4] with zero duplicates", received)
	}

	if err := coding.CancelTask(ctx, "task-1"); err != nil {
		t.Fatalf("CancelTask failed: %v", err)
	}
	finalSnap, err := coding.GetTask(ctx, "task-1")
	if err != nil {
		t.Fatalf("GetTask failed: %v", err)
	}
	if finalSnap.Status != domain.HandTaskCanceled {
		t.Fatalf("GetTask status = %q, want %q", finalSnap.Status, domain.HandTaskCanceled)
	}
}

func BenchmarkLocalOSSandboxTrue(b *testing.B) {
	workDir := b.TempDir()
	hand := hands.NewLocalOSSandboxHand(hands.LocalOSSandboxConfig{})
	ctx := context.Background()
	req := hands.ExecRequest{
		WorkDir: workDir,
		Program: "/usr/bin/true",
	}

	warm, err := hand.Exec(ctx, req)
	if err != nil || warm.ExitCode != 0 {
		b.Fatalf("warmup Exec failed: err=%v exit=%d", err, warm.ExitCode)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, execErr := hand.Exec(ctx, req)
		if execErr != nil || res.ExitCode != 0 {
			b.Fatalf("Exec failed: err=%v exit=%d", execErr, res.ExitCode)
		}
	}
}
