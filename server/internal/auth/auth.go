package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"strings"

	"github.com/yosuang/philo/server/internal/domain"
)

var ErrUnauthenticated = errors.New("authentication required")

type Principal struct {
	ActorID domain.ActorID
	OwnerID domain.OwnerID
}

type Credential struct {
	Token   string
	ActorID domain.ActorID
	OwnerID domain.OwnerID
}

type storedCredential struct {
	tokenHash [sha256.Size]byte
	principal Principal
}

type Authenticator struct {
	entries []storedCredential
}

func New(creds []Credential) Authenticator {
	entries := make([]storedCredential, 0, len(creds))
	indexByToken := make(map[string]int, len(creds))
	for _, cred := range creds {
		if !validTokenField(cred.Token) || !validTokenField(string(cred.ActorID)) || !validTokenField(string(cred.OwnerID)) {
			continue
		}
		entry := storedCredential{
			tokenHash: sha256.Sum256([]byte(cred.Token)),
			principal: Principal{ActorID: cred.ActorID, OwnerID: cred.OwnerID},
		}
		if idx, exists := indexByToken[cred.Token]; exists {
			entries[idx] = entry
			continue
		}
		indexByToken[cred.Token] = len(entries)
		entries = append(entries, entry)
	}
	return Authenticator{entries: entries}
}

func (a Authenticator) Authenticate(header string) (Principal, error) {
	token, ok := bearerToken(header)
	if !ok || len(a.entries) == 0 {
		return Principal{}, ErrUnauthenticated
	}
	candidate := sha256.Sum256([]byte(token))
	var matched Principal
	found := 0
	for _, entry := range a.entries {
		if subtle.ConstantTimeCompare(candidate[:], entry.tokenHash[:]) == 1 {
			matched = entry.principal
			found = 1
		}
	}
	if found == 0 {
		return Principal{}, ErrUnauthenticated
	}
	return matched, nil
}

func ParseCredentials(raw string) ([]Credential, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]Credential, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		fields := strings.Split(part, "|")
		if len(fields) != 3 || !validTokenField(fields[0]) || !validTokenField(fields[1]) || !validTokenField(fields[2]) {
			return nil, errors.New("PHILO_AUTH_CREDENTIALS entries must be token|actor|owner without whitespace")
		}
		out = append(out, Credential{
			Token:   fields[0],
			ActorID: domain.ActorID(fields[1]),
			OwnerID: domain.OwnerID(fields[2]),
		})
	}
	if len(out) == 0 {
		return nil, errors.New("PHILO_AUTH_CREDENTIALS entries must be token|actor|owner without whitespace")
	}
	return out, nil
}

func bearerToken(header string) (string, bool) {
	header = strings.TrimSpace(header)
	const prefix = "Bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	token := header[len(prefix):]
	if !validTokenField(token) {
		return "", false
	}
	return token, true
}

func validTokenField(s string) bool {
	return s != "" && !strings.ContainsAny(s, " \t\r\n")
}
