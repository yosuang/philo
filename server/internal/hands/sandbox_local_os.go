package hands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/policy"
)

const darwinSandboxExecPath = "/usr/bin/sandbox-exec"

var defaultTrustedProgramDirs = []string{
	"/usr/bin",
	"/bin",
	"/usr/sbin",
	"/sbin",
}

var defaultAllowedProgramNames = []string{
	"awk",
	"bash",
	"cat",
	"cp",
	"cut",
	"diff",
	"echo",
	"env",
	"false",
	"find",
	"git",
	"go",
	"grep",
	"head",
	"jq",
	"ls",
	"mkdir",
	"mv",
	"printf",
	"pwd",
	"rg",
	"rm",
	"sed",
	"sh",
	"sort",
	"stat",
	"tail",
	"test",
	"touch",
	"tr",
	"true",
	"uniq",
	"wc",
}

type LocalOSSandboxConfig struct {
	AllowedPrograms    []string
	AllowedProgramDirs []string
	DefaultTimeout     time.Duration
	DefaultMaxOutput   int
}

type LocalOSSandboxHand struct {
	cfg                LocalOSSandboxConfig
	initOnce           sync.Once
	allowedPrograms    map[string]struct{}
	trustedDirs        []string
	defaultTimeout     time.Duration
	defaultMaxOutput   int
	darwinSandboxAvail bool
	linuxBwrapPath     string
	deniedReadSubpaths []string
}

func NewLocalOSSandboxHand(cfg LocalOSSandboxConfig) *LocalOSSandboxHand {
	h := &LocalOSSandboxHand{cfg: cfg}
	h.ensureInit()
	return h
}

func (h *LocalOSSandboxHand) Driver() string {
	return DriverSandboxLocalOS
}

func (h *LocalOSSandboxHand) ensureInit() {
	h.initOnce.Do(func() {
		names := defaultAllowedProgramNames
		if len(h.cfg.AllowedPrograms) > 0 {
			names = h.cfg.AllowedPrograms
		}
		h.allowedPrograms = make(map[string]struct{}, len(names))
		for _, n := range names {
			trimmed := strings.TrimSpace(n)
			if trimmed != "" {
				h.allowedPrograms[trimmed] = struct{}{}
			}
		}

		dirs := make([]string, 0, len(defaultTrustedProgramDirs)+len(h.cfg.AllowedProgramDirs))
		dirs = append(dirs, defaultTrustedProgramDirs...)
		for _, d := range h.cfg.AllowedProgramDirs {
			if cleaned := filepath.Clean(strings.TrimSpace(d)); filepath.IsAbs(cleaned) {
				dirs = append(dirs, cleaned)
			}
		}
		h.trustedDirs = dirs

		h.defaultTimeout = h.cfg.DefaultTimeout
		if h.defaultTimeout <= 0 {
			h.defaultTimeout = DefaultExecTimeout
		}
		h.defaultMaxOutput = h.cfg.DefaultMaxOutput
		if h.defaultMaxOutput <= 0 {
			h.defaultMaxOutput = DefaultMaxOutputBytes
		}

		switch runtime.GOOS {
		case "darwin":
			if info, err := os.Stat(darwinSandboxExecPath); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
				h.darwinSandboxAvail = true
			}
			if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
				resolvedHome := home
				if evalHome, evalErr := filepath.EvalSymlinks(home); evalErr == nil {
					resolvedHome = evalHome
				}
				for _, rel := range []string{".ssh", ".aws", ".gnupg", ".config/gcloud", ".kube"} {
					candidate := filepath.Join(resolvedHome, rel)
					if !containsControlOrNull(candidate) {
						h.deniedReadSubpaths = append(h.deniedReadSubpaths, candidate)
					}
				}
			}
		case "linux":
			if p, err := exec.LookPath("bwrap"); err == nil {
				h.linuxBwrapPath = p
			}
		}
	})
}

func (h *LocalOSSandboxHand) Exec(ctx context.Context, req ExecRequest) (ExecResult, error) {
	h.ensureInit()
	if err := ctx.Err(); err != nil {
		return ExecResult{}, err
	}

	resolvedWorkDir, err := resolveExistingWorkspaceDir(req.WorkDir)
	if err != nil {
		return ExecResult{}, err
	}
	if containsControlOrNull(resolvedWorkDir) {
		return ExecResult{}, fmt.Errorf("%w: workspace path contains control characters", domain.ErrInvalidInput)
	}

	tmpDir, err := ensureWorkspaceTempDir(resolvedWorkDir)
	if err != nil {
		return ExecResult{}, err
	}

	resolvedProgram, err := h.validateAndResolveProgram(req.Program)
	if err != nil {
		return ExecResult{}, err
	}
	for _, arg := range req.Args {
		if strings.ContainsRune(arg, 0) {
			return ExecResult{}, fmt.Errorf("%w: argument contains null byte", domain.ErrInvalidInput)
		}
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = h.defaultTimeout
	}
	maxOutput := req.MaxOutputBytes
	if maxOutput <= 0 {
		maxOutput = h.defaultMaxOutput
	}

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmdBin, cmdArgs := h.wrapCommandWithOSSandbox(resolvedWorkDir, resolvedProgram, req.Args, req.AllowNetwork)
	cmd := exec.CommandContext(execCtx, cmdBin, cmdArgs...)
	cmd.Dir = resolvedWorkDir
	cmd.Env = []string{
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin",
		"HOME=" + resolvedWorkDir,
		"TMPDIR=" + tmpDir,
		"LANG=C.UTF-8",
	}

	stdoutBuf := &limitedBuffer{limit: maxOutput}
	stderrBuf := &limitedBuffer{limit: maxOutput}
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	start := time.Now()
	runErr := cmd.Run()
	duration := time.Since(start)

	res := ExecResult{
		ExitCode:  0,
		Stdout:    stdoutBuf.String(),
		Stderr:    stderrBuf.String(),
		Truncated: stdoutBuf.truncated || stderrBuf.truncated,
		Duration:  duration,
	}

	if runErr == nil {
		return res, nil
	}
	if execCtx.Err() != nil {
		res.ExitCode = -1
		return res, execCtx.Err()
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
		return res, nil
	}
	return res, runErr
}

func (h *LocalOSSandboxHand) ReadFile(ctx context.Context, workDir, relPath string, maxBytes int) ([]byte, error) {
	h.ensureInit()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileBytes
	}

	resolvedRoot, lexicalTarget, err := resolveSafeFileTarget(workDir, relPath)
	if err != nil {
		return nil, err
	}
	if err := verifyNoSymlinkComponents(resolvedRoot, lexicalTarget); err != nil {
		return nil, err
	}

	f, err := os.OpenFile(lexicalTarget, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, fmt.Errorf("%w: symlink traversal denied", domain.ErrForbidden)
		}
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %v", domain.ErrNotFound, err)
		}
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: target is not a regular file", domain.ErrInvalidInput)
	}
	if info.Size() > int64(maxBytes) {
		return nil, fmt.Errorf("%w: file exceeds maxBytes (%d)", domain.ErrInvalidInput, maxBytes)
	}

	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBytes {
		return nil, fmt.Errorf("%w: file exceeds maxBytes (%d)", domain.ErrInvalidInput, maxBytes)
	}
	return data, nil
}

func (h *LocalOSSandboxHand) WriteFile(ctx context.Context, workDir, relPath string, content []byte) error {
	h.ensureInit()
	if err := ctx.Err(); err != nil {
		return err
	}

	resolvedRoot, lexicalTarget, err := resolveSafeFileTarget(workDir, relPath)
	if err != nil {
		return err
	}
	if err := ensureParentDirsNoSymlink(resolvedRoot, filepath.Dir(lexicalTarget)); err != nil {
		return err
	}

	if info, lstatErr := os.Lstat(lexicalTarget); lstatErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: refusing to write through symlink", domain.ErrForbidden)
		}
		if info.IsDir() {
			return fmt.Errorf("%w: target path is a directory", domain.ErrInvalidInput)
		}
	} else if !errors.Is(lstatErr, os.ErrNotExist) {
		return lstatErr
	}

	f, err := os.OpenFile(lexicalTarget, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return fmt.Errorf("%w: symlink traversal denied", domain.ErrForbidden)
		}
		return err
	}
	_, writeErr := f.Write(content)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func (h *LocalOSSandboxHand) validateAndResolveProgram(program string) (string, error) {
	trimmed := strings.TrimSpace(program)
	if trimmed == "" || trimmed != program {
		return "", fmt.Errorf("%w: invalid program name", domain.ErrInvalidInput)
	}
	if strings.Contains(program, "..") || !isCleanProgramToken(program) {
		return "", fmt.Errorf("%w: disallowed characters in program %q", domain.ErrForbidden, program)
	}

	if filepath.IsAbs(program) {
		if filepath.Clean(program) != program {
			return "", fmt.Errorf("%w: non-canonical program path %q", domain.ErrForbidden, program)
		}
		base := filepath.Base(program)
		_, allowFull := h.allowedPrograms[program]
		_, allowBase := h.allowedPrograms[base]
		if !allowFull && !allowBase {
			return "", fmt.Errorf("%w: program %q is not in allow-list", domain.ErrForbidden, program)
		}
		if !allowFull && !h.isInTrustedProgramDir(program) {
			return "", fmt.Errorf("%w: program directory is not trusted for %q", domain.ErrForbidden, program)
		}
		if err := checkExecutableRegularFile(program); err != nil {
			return "", err
		}
		return program, nil
	}

	if strings.ContainsRune(program, '/') || strings.ContainsRune(program, filepath.Separator) {
		return "", fmt.Errorf("%w: relative program paths are forbidden: %q", domain.ErrForbidden, program)
	}
	if _, ok := h.allowedPrograms[program]; !ok {
		return "", fmt.Errorf("%w: program %q is not in allow-list", domain.ErrForbidden, program)
	}

	for _, dir := range h.trustedDirs {
		candidate := filepath.Join(dir, program)
		if err := checkExecutableRegularFile(candidate); err == nil {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%w: allowed program %q not found in trusted system directories", domain.ErrNotFound, program)
}

func (h *LocalOSSandboxHand) isInTrustedProgramDir(absProgram string) bool {
	dir := filepath.Dir(absProgram)
	for _, trusted := range h.trustedDirs {
		if dir == trusted {
			return true
		}
	}
	return false
}

func (h *LocalOSSandboxHand) wrapCommandWithOSSandbox(resolvedWorkDir, resolvedProgram string, args []string, allowNetwork bool) (string, []string) {
	switch runtime.GOOS {
	case "darwin":
		if h.darwinSandboxAvail {
			profile := buildDarwinSeatbeltProfile(resolvedWorkDir, h.deniedReadSubpaths, allowNetwork)
			wrapped := make([]string, 0, 4+len(args))
			wrapped = append(wrapped, "-p", profile, "--", resolvedProgram)
			wrapped = append(wrapped, args...)
			return darwinSandboxExecPath, wrapped
		}
	case "linux":
		if h.linuxBwrapPath != "" {
			wrapped := make([]string, 0, 16+len(args))
			wrapped = append(wrapped,
				"--die-with-parent",
				"--ro-bind", "/", "/",
				"--dev", "/dev",
				"--proc", "/proc",
				"--bind", resolvedWorkDir, resolvedWorkDir,
				"--chdir", resolvedWorkDir,
			)
			if !allowNetwork {
				wrapped = append(wrapped, "--unshare-net")
			}
			wrapped = append(wrapped, "--", resolvedProgram)
			wrapped = append(wrapped, args...)
			return h.linuxBwrapPath, wrapped
		}
	}
	return resolvedProgram, args
}

func buildDarwinSeatbeltProfile(resolvedWorkDir string, deniedReadSubpaths []string, allowNetwork bool) string {
	var b strings.Builder
	b.Grow(640)
	b.WriteString("(version 1)\n")
	b.WriteString("(deny default)\n")
	b.WriteString("(allow process-exec)\n")
	b.WriteString("(allow process-fork)\n")
	b.WriteString("(allow process-info* (target same-sandbox))\n")
	b.WriteString("(allow signal (target same-sandbox))\n")
	b.WriteString("(allow sysctl-read)\n")
	b.WriteString("(allow mach-lookup)\n")
	b.WriteString("(allow ipc-posix-shm-read*)\n")
	b.WriteString("(allow file-read*)\n")
	if len(deniedReadSubpaths) > 0 {
		b.WriteString("(deny file-read*\n")
		for _, sub := range deniedReadSubpaths {
			b.WriteString("  (subpath \"")
			b.WriteString(escapeSBPLString(sub))
			b.WriteString("\")\n")
		}
		b.WriteString(")\n")
	}
	escWorkDir := escapeSBPLString(resolvedWorkDir)
	b.WriteString("(allow file-read* (subpath \"")
	b.WriteString(escWorkDir)
	b.WriteString("\"))\n")
	b.WriteString("(allow file-ioctl (literal \"/dev/null\") (literal \"/dev/zero\") (literal \"/dev/random\") (literal \"/dev/urandom\"))\n")
	b.WriteString("(deny file-write*)\n")
	b.WriteString("(allow file-write*\n")
	b.WriteString("  (subpath \"")
	b.WriteString(escWorkDir)
	b.WriteString("\")\n")
	b.WriteString("  (literal \"/dev/null\")\n")
	b.WriteString("  (literal \"/dev/zero\"))\n")
	if allowNetwork {
		b.WriteString("(allow network*)\n")
	} else {
		b.WriteString("(deny network*)\n")
	}
	return b.String()
}

func escapeSBPLString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

func resolveExistingWorkspaceDir(workDir string) (string, error) {
	resolved, err := policy.VerifyWorkspacePath(workDir, ".")
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: workspace directory does not exist", domain.ErrNotFound)
		}
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: workspace root must be a directory", domain.ErrInvalidInput)
	}
	return resolved, nil
}

func ensureWorkspaceTempDir(resolvedWorkDir string) (string, error) {
	tmpDir := filepath.Join(resolvedWorkDir, ".philo-tmp")
	info, err := os.Lstat(tmpDir)
	if errors.Is(err, os.ErrNotExist) {
		if mkErr := os.Mkdir(tmpDir, 0o700); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
			return "", mkErr
		}
		info, err = os.Lstat(tmpDir)
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", fmt.Errorf("%w: .philo-tmp must be a real directory", domain.ErrForbidden)
	}
	return tmpDir, nil
}

func resolveSafeFileTarget(workDir, relPath string) (string, string, error) {
	if strings.TrimSpace(relPath) == "" || strings.ContainsRune(relPath, 0) {
		return "", "", fmt.Errorf("%w: invalid file path", domain.ErrInvalidInput)
	}
	resolvedRoot, err := resolveExistingWorkspaceDir(workDir)
	if err != nil {
		return "", "", err
	}
	verified, err := policy.VerifyWorkspacePath(resolvedRoot, relPath)
	if err != nil {
		return "", "", err
	}
	if verified == resolvedRoot {
		return "", "", fmt.Errorf("%w: path refers to workspace root directory", domain.ErrInvalidInput)
	}

	var lexical string
	if filepath.IsAbs(relPath) {
		cleaned := filepath.Clean(relPath)
		rootPrefix := resolvedRoot + string(filepath.Separator)
		if strings.HasPrefix(cleaned, rootPrefix) {
			lexical = cleaned
		} else if absWorkDir, absErr := filepath.Abs(workDir); absErr == nil && strings.HasPrefix(cleaned, filepath.Clean(absWorkDir)+string(filepath.Separator)) {
			rel, relErr := filepath.Rel(filepath.Clean(absWorkDir), cleaned)
			if relErr != nil {
				return "", "", fmt.Errorf("%w: %v", domain.ErrForbidden, relErr)
			}
			lexical = filepath.Join(resolvedRoot, rel)
		} else {
			return "", "", fmt.Errorf("%w: absolute path outside workspace", domain.ErrForbidden)
		}
	} else {
		lexical = filepath.Join(resolvedRoot, filepath.Clean(relPath))
	}

	if lexical == resolvedRoot || !strings.HasPrefix(lexical, resolvedRoot+string(filepath.Separator)) {
		return "", "", fmt.Errorf("%w: path escapes workspace", domain.ErrForbidden)
	}
	return resolvedRoot, lexical, nil
}

func verifyNoSymlinkComponents(resolvedRoot, lexicalTarget string) error {
	rel, err := filepath.Rel(resolvedRoot, lexicalTarget)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("%w: invalid relative workspace path", domain.ErrForbidden)
	}
	parts := strings.Split(rel, string(filepath.Separator))
	cur := resolvedRoot
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		info, lstatErr := os.Lstat(cur)
		if lstatErr != nil {
			if errors.Is(lstatErr, os.ErrNotExist) {
				return nil
			}
			return lstatErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink traversal denied at %q", domain.ErrForbidden, part)
		}
	}
	return nil
}

func ensureParentDirsNoSymlink(resolvedRoot, parentDir string) error {
	if parentDir == resolvedRoot {
		return nil
	}
	rel, err := filepath.Rel(resolvedRoot, parentDir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("%w: parent directory escapes workspace", domain.ErrForbidden)
	}
	parts := strings.Split(rel, string(filepath.Separator))
	cur := resolvedRoot
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		info, lstatErr := os.Lstat(cur)
		if errors.Is(lstatErr, os.ErrNotExist) {
			if mkErr := os.Mkdir(cur, 0o700); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
				return mkErr
			}
			info, lstatErr = os.Lstat(cur)
		}
		if lstatErr != nil {
			return lstatErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("%w: workspace subdirectory %q must be a real directory", domain.ErrForbidden, part)
		}
	}
	return nil
}

func checkExecutableRegularFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: executable %q not found", domain.ErrNotFound, path)
		}
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return fmt.Errorf("%w: %q is not an executable regular file", domain.ErrForbidden, path)
	}
	return nil
}

func isCleanProgramToken(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		isPunct := c == '.' || c == '_' || c == '-' || c == '+' || c == '/'
		if !isAlpha && !isDigit && !isPunct {
			return false
		}
	}
	return len(s) > 0
}

func containsControlOrNull(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	total := len(p)
	if b.limit <= 0 || b.truncated {
		b.truncated = true
		return total, nil
	}
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		b.truncated = true
		return total, nil
	}
	if len(p) > remaining {
		_, _ = b.buf.Write(p[:remaining])
		b.truncated = true
		return total, nil
	}
	_, _ = b.buf.Write(p)
	return total, nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}
