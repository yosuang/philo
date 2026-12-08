package runtime

import (
	"context"
	"time"

	"github.com/yosuang/philo/server/internal/store"
)

func (r *Runtime) RecoverOrphans(ctx context.Context) (store.OrphanRecoveryResult, error) {
	res, err := r.store.RecoverOrphans(ctx, time.Now().UTC())
	if err != nil {
		return store.OrphanRecoveryResult{}, err
	}
	if r.hub != nil {
		for _, rec := range res.Messages {
			r.hub.Publish(string(rec.Message.SessionID), map[string]any{
				"type":      "message.error",
				"cursor":    rec.Event.Cursor,
				"sessionId": rec.Message.SessionID,
				"message":   rec.Message,
			})
		}
	}
	if res.ReclaimedInboxEvents > 0 {
		r.Notify()
	}
	if res.ReclaimedTimers > 0 {
		r.NotifyTimer()
	}
	return res, nil
}

func (r *Runtime) recoveryLoop(ctx context.Context) {
	defer r.wg.Done()
	ticker := time.NewTicker(r.cfg.RecoveryInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = r.RecoverOrphans(ctx)
		}
	}
}
