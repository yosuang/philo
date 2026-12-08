package hands

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/yosuang/philo/server/internal/domain"
)

type RemoteEndpointConfig struct {
	BaseURL          string
	BearerToken      string
	HTTPClient       *http.Client
	MaxResponseBytes int64
	MaxReconnects    int
}

type DefaultRegistryConfig struct {
	LocalSandbox  LocalOSSandboxConfig
	RemoteSandbox *RemoteEndpointConfig
	RemoteCoding  *RemoteEndpointConfig
}

type Registry struct {
	mu      sync.RWMutex
	sandbox map[string]SandboxHand
	coding  map[string]CodingHand
}

func NewRegistry() *Registry {
	return &Registry{
		sandbox: make(map[string]SandboxHand),
		coding:  make(map[string]CodingHand),
	}
}

func NewDefaultRegistry(cfgs ...DefaultRegistryConfig) *Registry {
	var cfg DefaultRegistryConfig
	if len(cfgs) > 0 {
		cfg = cfgs[0]
	}

	reg := NewRegistry()
	reg.RegisterSandbox(NewNoneSandboxHand())
	reg.RegisterSandbox(NewLocalOSSandboxHand(cfg.LocalSandbox))

	if cfg.RemoteSandbox != nil && strings.TrimSpace(cfg.RemoteSandbox.BaseURL) != "" {
		if remoteSandbox, err := NewRemoteSandboxHand(*cfg.RemoteSandbox); err == nil {
			reg.RegisterSandbox(remoteSandbox)
		}
	}

	reg.RegisterCoding(NewDisabledCodingHand())

	if cfg.RemoteCoding != nil && strings.TrimSpace(cfg.RemoteCoding.BaseURL) != "" {
		if remoteCoding, err := NewRemoteCodingHand(*cfg.RemoteCoding); err == nil {
			reg.RegisterCoding(remoteCoding)
		}
	}

	return reg
}

func (r *Registry) RegisterSandbox(hand SandboxHand) {
	if r == nil || hand == nil {
		return
	}
	driver := strings.TrimSpace(hand.Driver())
	if driver == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sandbox == nil {
		r.sandbox = make(map[string]SandboxHand)
	}
	r.sandbox[driver] = hand
}

func (r *Registry) Sandbox(driver string) (SandboxHand, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: sandbox registry is nil", domain.ErrNotFound)
	}
	key := strings.TrimSpace(driver)
	r.mu.RLock()
	hand, ok := r.sandbox[key]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: unknown sandbox driver %q", domain.ErrNotFound, driver)
	}
	return hand, nil
}

func (r *Registry) SandboxDrivers() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	out := make([]string, 0, len(r.sandbox))
	for k := range r.sandbox {
		out = append(out, k)
	}
	r.mu.RUnlock()
	slices.Sort(out)
	return out
}

func (r *Registry) RegisterCoding(hand CodingHand) {
	if r == nil || hand == nil {
		return
	}
	driver := strings.TrimSpace(hand.Driver())
	if driver == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.coding == nil {
		r.coding = make(map[string]CodingHand)
	}
	r.coding[driver] = hand
}

func (r *Registry) Coding(driver string) (CodingHand, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: coding registry is nil", domain.ErrNotFound)
	}
	key := strings.TrimSpace(driver)
	r.mu.RLock()
	hand, ok := r.coding[key]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: unknown coding driver %q", domain.ErrNotFound, driver)
	}
	return hand, nil
}

func (r *Registry) CodingDrivers() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	out := make([]string, 0, len(r.coding))
	for k := range r.coding {
		out = append(out, k)
	}
	r.mu.RUnlock()
	slices.Sort(out)
	return out
}
