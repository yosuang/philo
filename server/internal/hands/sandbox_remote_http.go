package hands

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yosuang/philo/server/internal/domain"
)

type RemoteReadFileRequest struct {
	WorkDir  string `json:"workDir"`
	Path     string `json:"path"`
	MaxBytes int    `json:"maxBytes,omitempty"`
}

type RemoteReadFileResponse struct {
	Content []byte `json:"content"`
}

type RemoteWriteFileRequest struct {
	WorkDir string `json:"workDir"`
	Path    string `json:"path"`
	Content []byte `json:"content"`
}

type RemoteSandboxHand struct {
	baseURL          string
	bearerToken      string
	client           *http.Client
	maxResponseBytes int64
}

func NewRemoteSandboxHand(cfg RemoteEndpointConfig) (*RemoteSandboxHand, error) {
	cleanedURL, err := validateRemoteBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	maxBytes := cfg.MaxResponseBytes
	if maxBytes <= 0 {
		maxBytes = DefaultHTTPMaxBytes
	}
	return &RemoteSandboxHand{
		baseURL:          cleanedURL,
		bearerToken:      strings.TrimSpace(cfg.BearerToken),
		client:           client,
		maxResponseBytes: maxBytes,
	}, nil
}

func (h *RemoteSandboxHand) Driver() string {
	return DriverSandboxRemote
}

func (h *RemoteSandboxHand) Exec(ctx context.Context, req ExecRequest) (ExecResult, error) {
	if strings.TrimSpace(req.Program) == "" {
		return ExecResult{}, fmt.Errorf("%w: program is required", domain.ErrInvalidInput)
	}
	var out ExecResult
	if err := doRemoteJSON(ctx, h.client, http.MethodPost, h.baseURL+"/v1/sandbox/exec", h.bearerToken, nil, req, h.maxResponseBytes, &out); err != nil {
		return ExecResult{}, err
	}
	return out, nil
}

func (h *RemoteSandboxHand) ReadFile(ctx context.Context, workDir, relPath string, maxBytes int) ([]byte, error) {
	if strings.TrimSpace(relPath) == "" {
		return nil, fmt.Errorf("%w: file path is required", domain.ErrInvalidInput)
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileBytes
	}
	reqBody := RemoteReadFileRequest{
		WorkDir:  workDir,
		Path:     relPath,
		MaxBytes: maxBytes,
	}
	limit := int64(maxBytes)*2 + 4096
	if limit > h.maxResponseBytes {
		limit = h.maxResponseBytes
	}
	var resp RemoteReadFileResponse
	if err := doRemoteJSON(ctx, h.client, http.MethodPost, h.baseURL+"/v1/sandbox/files/read", h.bearerToken, nil, reqBody, limit, &resp); err != nil {
		return nil, err
	}
	if len(resp.Content) > maxBytes {
		return nil, fmt.Errorf("%w: remote file exceeds maxBytes (%d)", domain.ErrInvalidInput, maxBytes)
	}
	return resp.Content, nil
}

func (h *RemoteSandboxHand) WriteFile(ctx context.Context, workDir, relPath string, content []byte) error {
	if strings.TrimSpace(relPath) == "" {
		return fmt.Errorf("%w: file path is required", domain.ErrInvalidInput)
	}
	reqBody := RemoteWriteFileRequest{
		WorkDir: workDir,
		Path:    relPath,
		Content: content,
	}
	return doRemoteJSON(ctx, h.client, http.MethodPost, h.baseURL+"/v1/sandbox/files/write", h.bearerToken, nil, reqBody, h.maxResponseBytes, nil)
}

func validateRemoteBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: base URL is required", domain.ErrInvalidInput)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", fmt.Errorf("%w: base URL must be http or https with a valid host", domain.ErrInvalidInput)
	}
	return strings.TrimRight(trimmed, "/"), nil
}

func doRemoteJSON(
	ctx context.Context,
	client *http.Client,
	method string,
	endpoint string,
	bearerToken string,
	extraHeaders map[string]string,
	reqPayload any,
	maxBytes int64,
	respDest any,
) error {
	var bodyReader io.Reader
	if reqPayload != nil {
		encoded, err := json.Marshal(reqPayload)
		if err != nil {
			return fmt.Errorf("%w: %v", domain.ErrInvalidInput, err)
		}
		bodyReader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if reqPayload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	for k, v := range extraHeaders {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			req.Header.Set(k, v)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if maxBytes <= 0 {
		maxBytes = DefaultHTTPMaxBytes
	}
	rawBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if readErr != nil {
		return readErr
	}
	if int64(len(rawBody)) > maxBytes {
		return fmt.Errorf("%w: remote response exceeded %d bytes", domain.ErrInvalidInput, maxBytes)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mapRemoteHTTPError(resp.StatusCode, rawBody)
	}

	if respDest == nil || len(bytes.TrimSpace(rawBody)) == 0 {
		return nil
	}
	if err := json.Unmarshal(rawBody, respDest); err != nil {
		return fmt.Errorf("invalid remote JSON response: %w", err)
	}
	return nil
}

func mapRemoteHTTPError(status int, body []byte) error {
	snippet := strings.TrimSpace(string(body))
	if len(snippet) > 256 {
		snippet = snippet[:256]
	}
	switch status {
	case http.StatusBadRequest:
		return fmt.Errorf("%w: remote status %d: %s", domain.ErrInvalidInput, status, snippet)
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w: remote status %d: %s", domain.ErrForbidden, status, snippet)
	case http.StatusNotFound:
		return fmt.Errorf("%w: remote status %d: %s", domain.ErrNotFound, status, snippet)
	case http.StatusConflict:
		return fmt.Errorf("%w: remote status %d: %s", domain.ErrConflict, status, snippet)
	default:
		return fmt.Errorf("remote request failed with status %d: %s", status, snippet)
	}
}
