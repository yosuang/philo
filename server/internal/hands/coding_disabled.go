package hands

import (
	"context"
	"fmt"

	"github.com/yosuang/philo/server/internal/domain"
)

type DisabledCodingHand struct{}

func NewDisabledCodingHand() *DisabledCodingHand {
	return &DisabledCodingHand{}
}

func (h *DisabledCodingHand) Driver() string {
	return DriverCodingDisabled
}

func (h *DisabledCodingHand) SubmitTask(_ context.Context, _ CodingTaskRequest) (CodingTaskSnapshot, error) {
	return CodingTaskSnapshot{}, fmt.Errorf("%w: coding hand driver is disabled", domain.ErrForbidden)
}

func (h *DisabledCodingHand) GetTask(_ context.Context, _ string) (CodingTaskSnapshot, error) {
	return CodingTaskSnapshot{}, fmt.Errorf("%w: coding hand driver is disabled", domain.ErrForbidden)
}

func (h *DisabledCodingHand) StreamTaskEvents(_ context.Context, _, _ string, _ func(CodingTaskEvent) error) error {
	return fmt.Errorf("%w: coding hand driver is disabled", domain.ErrForbidden)
}

func (h *DisabledCodingHand) CancelTask(_ context.Context, _ string) error {
	return fmt.Errorf("%w: coding hand driver is disabled", domain.ErrForbidden)
}
