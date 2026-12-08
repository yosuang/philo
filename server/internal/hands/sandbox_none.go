package hands

import (
	"context"
	"fmt"

	"github.com/yosuang/philo/server/internal/domain"
)

type NoneSandboxHand struct{}

func NewNoneSandboxHand() *NoneSandboxHand {
	return &NoneSandboxHand{}
}

func (h *NoneSandboxHand) Driver() string {
	return DriverSandboxNone
}

func (h *NoneSandboxHand) Exec(_ context.Context, _ ExecRequest) (ExecResult, error) {
	return ExecResult{}, fmt.Errorf("%w: sandbox hand driver is none", domain.ErrForbidden)
}

func (h *NoneSandboxHand) ReadFile(_ context.Context, _, _ string, _ int) ([]byte, error) {
	return nil, fmt.Errorf("%w: sandbox hand driver is none", domain.ErrForbidden)
}

func (h *NoneSandboxHand) WriteFile(_ context.Context, _, _ string, _ []byte) error {
	return fmt.Errorf("%w: sandbox hand driver is none", domain.ErrForbidden)
}
