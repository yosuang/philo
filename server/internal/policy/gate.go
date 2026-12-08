package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/idempotency"
)

const maxSymlinkHops = 40

type DecisionKind string

const (
	DecisionAllow         DecisionKind = "allow"
	DecisionDeny          DecisionKind = "deny"
	DecisionDeferApproval DecisionKind = "defer_approval"
)

type ToolInvocation struct {
	SessionTaints domain.TaintSet
	ToolCallID    string
	ToolName      string
	Class         ToolClass
	SourceTaint   domain.TaintFlag
	ArgumentsJSON string
	TargetPath    string
	WorkspaceRoot string
	TargetHost    string
	AllowedHosts  []string
}

type Decision struct {
	Kind          DecisionKind
	UpdatedTaints domain.TaintSet
	SourceTaint   domain.TaintFlag
	Reason        string
	ActionSummary string
	ArgumentsHash string
}

type Gate struct {
	classifier *Classifier
}

var emptyArgsHash = mustEmptyArgsHash()

func mustEmptyArgsHash() string {
	h, err := idempotency.Hash(map[string]any{})
	if err != nil {
		sum := sha256.Sum256([]byte("{}"))
		return hex.EncodeToString(sum[:])
	}
	return h
}

func NewGate(classifier *Classifier) *Gate {
	if classifier == nil {
		classifier = DefaultClassifier()
	}
	return &Gate{classifier: classifier}
}

func (g *Gate) Evaluate(inv ToolInvocation) Decision {
	classifier := DefaultClassifier()
	if g != nil && g.classifier != nil {
		classifier = g.classifier
	}

	class := inv.Class
	if class == "" {
		class = classifier.Classify(inv.ToolName)
	} else if !class.IsValid() {
		class = ClassHostMutate
	}

	argsHash := hashArguments(inv.ArgumentsJSON)
	summary := buildActionSummary(inv.ToolName, class, inv.TargetPath, inv.TargetHost)

	if class == ClassSafeRead || class == ClassWorkspaceWrite {
		if strings.ContainsRune(inv.TargetPath, 0) {
			return Decision{
				Kind:          DecisionDeny,
				UpdatedTaints: inv.SessionTaints,
				Reason:        "target path contains null byte",
				ActionSummary: summary,
				ArgumentsHash: argsHash,
			}
		}
		if inv.WorkspaceRoot != "" && inv.TargetPath != "" {
			if _, err := VerifyWorkspacePath(inv.WorkspaceRoot, inv.TargetPath); err != nil {
				return Decision{
					Kind:          DecisionDeny,
					UpdatedTaints: inv.SessionTaints,
					Reason:        err.Error(),
					ActionSummary: summary,
					ArgumentsHash: argsHash,
				}
			}
		}
	}

	var resolvedSource domain.TaintFlag
	if class == ClassExternalIngest {
		resolvedSource = classifier.SourceTaint(inv.ToolName, inv.SourceTaint)
	}
	updatedTaints, appliedTaint := PropagateTaints(inv.SessionTaints, class, resolvedSource)

	switch class {
	case ClassCredentialAccess:
		return Decision{
			Kind:          DecisionDeferApproval,
			UpdatedTaints: updatedTaints,
			SourceTaint:   appliedTaint,
			Reason:        "credential access requires explicit approval",
			ActionSummary: summary,
			ArgumentsHash: argsHash,
		}
	case ClassHostMutate:
		return Decision{
			Kind:          DecisionDeferApproval,
			UpdatedTaints: updatedTaints,
			SourceTaint:   appliedTaint,
			Reason:        "host mutation requires explicit approval",
			ActionSummary: summary,
			ArgumentsHash: argsHash,
		}
	case ClassNetworkEgress:
		if isHostAllowed(inv.TargetHost, inv.AllowedHosts) {
			return Decision{
				Kind:          DecisionAllow,
				UpdatedTaints: updatedTaints,
				SourceTaint:   appliedTaint,
				Reason:        "network egress host is in allow-list",
				ActionSummary: summary,
				ArgumentsHash: argsHash,
			}
		}
		if updatedTaints.IsTainted() {
			return Decision{
				Kind:          DecisionDeferApproval,
				UpdatedTaints: updatedTaints,
				SourceTaint:   appliedTaint,
				Reason:        "tainted session network egress requires approval",
				ActionSummary: summary,
				ArgumentsHash: argsHash,
			}
		}
		if len(inv.AllowedHosts) > 0 {
			return Decision{
				Kind:          DecisionDeferApproval,
				UpdatedTaints: updatedTaints,
				SourceTaint:   appliedTaint,
				Reason:        "network egress target host is not in allowed hosts",
				ActionSummary: summary,
				ArgumentsHash: argsHash,
			}
		}
		return Decision{
			Kind:          DecisionAllow,
			UpdatedTaints: updatedTaints,
			SourceTaint:   appliedTaint,
			Reason:        "untainted session network egress allowed",
			ActionSummary: summary,
			ArgumentsHash: argsHash,
		}
	case ClassCodingDelegation:
		if updatedTaints.IsTainted() {
			return Decision{
				Kind:          DecisionDeferApproval,
				UpdatedTaints: updatedTaints,
				SourceTaint:   appliedTaint,
				Reason:        "tainted session coding delegation requires approval",
				ActionSummary: summary,
				ArgumentsHash: argsHash,
			}
		}
		return Decision{
			Kind:          DecisionAllow,
			UpdatedTaints: updatedTaints,
			SourceTaint:   appliedTaint,
			Reason:        "untainted session coding delegation allowed",
			ActionSummary: summary,
			ArgumentsHash: argsHash,
		}
	case ClassSafeRead, ClassWorkspaceWrite, ClassExternalIngest:
		return Decision{
			Kind:          DecisionAllow,
			UpdatedTaints: updatedTaints,
			SourceTaint:   appliedTaint,
			Reason:        "allowed within policy boundary",
			ActionSummary: summary,
			ArgumentsHash: argsHash,
		}
	default:
		return Decision{
			Kind:          DecisionDeferApproval,
			UpdatedTaints: updatedTaints,
			SourceTaint:   appliedTaint,
			Reason:        "unrecognized tool class requires explicit approval",
			ActionSummary: summary,
			ArgumentsHash: argsHash,
		}
	}
}

func VerifyWorkspacePath(workspaceRoot, candidate string) (string, error) {
	if strings.TrimSpace(workspaceRoot) == "" || strings.ContainsRune(workspaceRoot, 0) {
		return "", fmt.Errorf("%w: invalid workspace root", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(candidate) == "" || strings.ContainsRune(candidate, 0) {
		return "", fmt.Errorf("%w: invalid target path", domain.ErrInvalidInput)
	}

	absRoot, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return "", fmt.Errorf("%w: %v", domain.ErrInvalidInput, err)
	}
	resolvedRoot, err := resolvePathAncestors(absRoot, 0)
	if err != nil {
		return "", err
	}

	var absCandidate string
	if filepath.IsAbs(candidate) {
		absCandidate = filepath.Clean(candidate)
	} else {
		absCandidate = filepath.Join(resolvedRoot, candidate)
	}

	resolvedCandidate, err := resolvePathAncestors(absCandidate, 0)
	if err != nil {
		return "", err
	}

	if !isWithinRoot(resolvedRoot, resolvedCandidate) {
		return "", fmt.Errorf("%w: path %q escapes workspace", domain.ErrForbidden, candidate)
	}
	return resolvedCandidate, nil
}

func resolvePathAncestors(absPath string, hops int) (string, error) {
	if hops > maxSymlinkHops {
		return "", fmt.Errorf("%w: too many symlink levels", domain.ErrForbidden)
	}
	cur := filepath.Clean(absPath)
	var tail []string

	for {
		info, err := os.Lstat(cur)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				target, linkErr := os.Readlink(cur)
				if linkErr != nil {
					return "", fmt.Errorf("%w: %v", domain.ErrForbidden, linkErr)
				}
				if !filepath.IsAbs(target) {
					resolvedParent, parentErr := resolvePathAncestors(filepath.Dir(cur), hops+1)
					if parentErr != nil {
						return "", parentErr
					}
					target = filepath.Join(resolvedParent, target)
				}
				next := appendReversedTail(filepath.Clean(target), tail)
				return resolvePathAncestors(next, hops+1)
			}
			resolvedBase, evalErr := filepath.EvalSymlinks(cur)
			if evalErr != nil {
				return "", fmt.Errorf("%w: %v", domain.ErrForbidden, evalErr)
			}
			return appendReversedTail(resolvedBase, tail), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: %v", domain.ErrForbidden, err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return appendReversedTail(cur, tail), nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func appendReversedTail(base string, tail []string) string {
	out := base
	for i := len(tail) - 1; i >= 0; i-- {
		out = filepath.Join(out, tail[i])
	}
	return out
}

func isWithinRoot(root, target string) bool {
	if target == root {
		return true
	}
	if root == string(filepath.Separator) {
		return strings.HasPrefix(target, root)
	}
	return strings.HasPrefix(target, root+string(filepath.Separator))
}

func hashArguments(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return emptyArgsHash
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

func buildActionSummary(toolName string, class ToolClass, targetPath, targetHost string) string {
	name := strings.TrimSpace(toolName)
	if name == "" {
		name = "unknown_tool"
	}
	if strings.TrimSpace(targetPath) != "" {
		return fmt.Sprintf("%s [%s] path=%s", name, class, strings.TrimSpace(targetPath))
	}
	if strings.TrimSpace(targetHost) != "" {
		return fmt.Sprintf("%s [%s] host=%s", name, class, strings.TrimSpace(targetHost))
	}
	return fmt.Sprintf("%s [%s]", name, class)
}

func isHostAllowed(targetHost string, allowedHosts []string) bool {
	targetFull, targetHostOnly := normalizeHost(targetHost)
	if targetFull == "" {
		return false
	}
	for _, entry := range allowedHosts {
		allowedFull, allowedHostOnly := normalizeHost(entry)
		if allowedFull == "" {
			continue
		}
		if allowedFull == targetFull {
			return true
		}
		if allowedFull == allowedHostOnly && allowedHostOnly == targetHostOnly {
			return true
		}
	}
	return false
}

func normalizeHost(raw string) (string, string) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return "", ""
	}
	if host, _, err := net.SplitHostPort(trimmed); err == nil {
		host = strings.Trim(host, "[]")
		return trimmed, host
	}
	stripped := strings.Trim(trimmed, "[]")
	return stripped, stripped
}
