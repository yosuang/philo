package llm

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/yosuang/philo/server/internal/domain"
)

const philoUserAgent = "philo/0.2.0"

type authMode uint8

const (
	authModeBearer authMode = iota
	authModeAnthropic
	authModeCatalog
)

func authModeForDialect(d domain.DialectKind) authMode {
	if d == domain.DialectAnthropicMessages {
		return authModeAnthropic
	}
	return authModeBearer
}

func hasHeaderInjection(s string) bool {
	return strings.ContainsAny(s, "\r\n\x00")
}

func isValidHeaderKey(k string) bool {
	if k == "" || hasHeaderInjection(k) {
		return false
	}
	for i := 0; i < len(k); i++ {
		ch := k[i]
		if ch <= ' ' || ch >= 0x7f || ch == ':' {
			return false
		}
	}
	return true
}

func parseAndValidateBaseURL(raw string, allowPlainHTTP bool) (*url.URL, error) {
	if hasHeaderInjection(raw) {
		return nil, fmt.Errorf("%w: base url contains control characters", domain.ErrInvalidInput)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: base url is empty", domain.ErrInvalidInput)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid base url: %v", domain.ErrInvalidInput, err)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("%w: base url missing host", domain.ErrInvalidInput)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
		return u, nil
	case "http":
		if !allowPlainHTTP {
			return nil, fmt.Errorf("%w: plain http endpoint requires allowPlainHttp", domain.ErrInvalidInput)
		}
		return u, nil
	default:
		return nil, fmt.Errorf("%w: unsupported url scheme %q", domain.ErrInvalidInput, u.Scheme)
	}
}

func validateEndpointHeaders(ep domain.ModelEndpoint, sessionID domain.SessionID) error {
	for k, v := range ep.StaticHeaders {
		if !isValidHeaderKey(k) || hasHeaderInjection(v) {
			return fmt.Errorf("%w: invalid static header %q", domain.ErrInvalidInput, k)
		}
	}
	if ep.SessionHeaderName != "" && !isValidHeaderKey(ep.SessionHeaderName) {
		return fmt.Errorf("%w: invalid session header name", domain.ErrInvalidInput)
	}
	if hasHeaderInjection(string(sessionID)) {
		return fmt.Errorf("%w: invalid session id header value", domain.ErrInvalidInput)
	}
	return nil
}

func normalizeAnthropicBaseURL(raw string, allowPlainHTTP bool) (string, error) {
	u, err := parseAndValidateBaseURL(raw, allowPlainHTTP)
	if err != nil {
		return "", err
	}
	p := strings.TrimRight(u.Path, "/")
	if p == "/v1" {
		p = ""
	} else if strings.HasSuffix(p, "/v1") {
		p = strings.TrimSuffix(p, "/v1")
	}
	u.Path = p + "/"
	u.RawPath = ""
	return u.String(), nil
}

func normalizeOpenAIV1URL(raw string, allowPlainHTTP bool) (string, error) {
	u, err := parseAndValidateBaseURL(raw, allowPlainHTTP)
	if err != nil {
		return "", err
	}
	p := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(p, "/v1") {
		p += "/v1"
	}
	u.Path = p + "/"
	u.RawPath = ""
	return u.String(), nil
}

func (c *Client) httpClientForEndpoint(ctx context.Context, ep domain.ModelEndpoint, sessionID domain.SessionID, mode authMode) (*http.Client, error) {
	if _, err := parseAndValidateBaseURL(ep.BaseURL, ep.AllowPlainHTTP); err != nil {
		return nil, err
	}
	if err := validateEndpointHeaders(ep, sessionID); err != nil {
		return nil, err
	}
	var secret string
	if ep.APIKeySecretID != "" {
		if c.secrets == nil {
			return nil, fmt.Errorf("%w: secret lookup not configured", domain.ErrInvalidInput)
		}
		raw, err := c.secrets(ctx, ep.OwnerID, ep.APIKeySecretID)
		if err != nil {
			return nil, err
		}
		secret = string(raw)
		if hasHeaderInjection(secret) {
			return nil, fmt.Errorf("%w: resolved secret contains newline", domain.ErrInvalidInput)
		}
	}
	baseTransport := http.DefaultTransport
	var timeout = http.Client{}.Timeout
	var checkRedirect func(*http.Request, []*http.Request) error
	var jar http.CookieJar
	if c.baseHTTP != nil {
		if c.baseHTTP.Transport != nil {
			baseTransport = c.baseHTTP.Transport
		}
		timeout = c.baseHTTP.Timeout
		checkRedirect = c.baseHTTP.CheckRedirect
		jar = c.baseHTTP.Jar
	}
	staticCopy := make(map[string]string, len(ep.StaticHeaders))
	for k, v := range ep.StaticHeaders {
		staticCopy[k] = v
	}
	rt := &endpointRoundTripper{
		base:              baseTransport,
		mode:              mode,
		dialect:           ep.Dialect,
		secret:            secret,
		staticHeaders:     staticCopy,
		sessionHeaderName: ep.SessionHeaderName,
		sessionID:         string(sessionID),
		allowPlainHTTP:    ep.AllowPlainHTTP,
	}
	return &http.Client{
		Transport:     rt,
		Timeout:       timeout,
		CheckRedirect: checkRedirect,
		Jar:           jar,
	}, nil
}

type endpointRoundTripper struct {
	base              http.RoundTripper
	mode              authMode
	dialect           domain.DialectKind
	secret            string
	staticHeaders     map[string]string
	sessionHeaderName string
	sessionID         string
	allowPlainHTTP    bool
}

func (rt *endpointRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil {
		return nil, fmt.Errorf("%w: request missing url", domain.ErrInvalidInput)
	}
	scheme := strings.ToLower(req.URL.Scheme)
	if scheme != "https" && (scheme != "http" || !rt.allowPlainHTTP) {
		return nil, fmt.Errorf("%w: disallowed scheme %q", domain.ErrInvalidInput, req.URL.Scheme)
	}
	cloned := req.Clone(req.Context())
	cloned.Header.Set("User-Agent", philoUserAgent)
	switch rt.mode {
	case authModeAnthropic:
		if rt.secret != "" {
			cloned.Header.Set("x-api-key", rt.secret)
		}
		if cloned.Header.Get("anthropic-version") == "" {
			cloned.Header.Set("anthropic-version", "2023-06-01")
		}
	case authModeBearer:
		if rt.secret != "" {
			cloned.Header.Set("Authorization", "Bearer "+rt.secret)
		}
	case authModeCatalog:
		if rt.secret != "" {
			cloned.Header.Set("Authorization", "Bearer "+rt.secret)
			if rt.dialect == domain.DialectAnthropicMessages {
				cloned.Header.Set("x-api-key", rt.secret)
				if cloned.Header.Get("anthropic-version") == "" {
					cloned.Header.Set("anthropic-version", "2023-06-01")
				}
			}
		}
	}
	for k, v := range rt.staticHeaders {
		cloned.Header.Set(k, v)
	}
	if rt.sessionHeaderName != "" && rt.sessionID != "" {
		cloned.Header.Set(rt.sessionHeaderName, rt.sessionID)
	}
	return rt.base.RoundTrip(cloned)
}

type sseReader struct {
	scn     *bufio.Scanner
	isError bool
	dataBuf []byte
}

func newSSEReader(r io.Reader) *sseReader {
	scn := bufio.NewScanner(r)
	scn.Buffer(make([]byte, 0, 16*1024), 32*1024*1024)
	return &sseReader{
		scn:     scn,
		dataBuf: make([]byte, 0, 1024),
	}
}

func (s *sseReader) next() (data []byte, isErrorEvent bool, ok bool) {
	s.isError = false
	s.dataBuf = s.dataBuf[:0]
	hasData := false

	for s.scn.Scan() {
		line := s.scn.Bytes()
		if len(line) == 0 {
			if !hasData {
				s.isError = false
				continue
			}
			return s.dataBuf, s.isError, true
		}
		if line[0] == ':' {
			continue
		}
		name, val, found := bytes.Cut(line, []byte(":"))
		if !found {
			continue
		}
		if len(val) > 0 && val[0] == ' ' {
			val = val[1:]
		}
		if len(name) == 5 && name[0] == 'e' && string(name) == "event" {
			s.isError = len(val) == 5 && string(val) == "error"
		} else if len(name) == 4 && name[0] == 'd' && string(name) == "data" {
			if hasData {
				s.dataBuf = append(s.dataBuf, '\n')
			}
			s.dataBuf = append(s.dataBuf, val...)
			hasData = true
		}
	}
	if s.scn.Err() == nil && hasData {
		return s.dataBuf, s.isError, true
	}
	return nil, false, false
}

func (s *sseReader) err() error {
	return s.scn.Err()
}

