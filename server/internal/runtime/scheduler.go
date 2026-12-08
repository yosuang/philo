package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/yosuang/philo/server/internal/domain"
)

type timerFiredPayload struct {
	TimerID string `json:"timerId"`
	Name    string `json:"name"`
	Prompt  string `json:"prompt"`
	FiredAt string `json:"firedAt"`
}

func (r *Runtime) timerLoop(ctx context.Context) {
	defer r.wg.Done()
	ticker := time.NewTicker(r.cfg.TimerPollInterval)
	defer ticker.Stop()

	r.processDueTimers(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-r.timerWake:
			r.processDueTimers(ctx)
		case <-ticker.C:
			r.processDueTimers(ctx)
		}
	}
}

func (r *Runtime) processDueTimers(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	now := time.Now().UTC()
	timers, err := r.store.ClaimDueTimers(ctx, r.cfg.WorkerID, 32, r.cfg.LeaseTTL, now)
	if err != nil || len(timers) == 0 {
		return
	}

	enqueuedAny := false
	for _, tm := range timers {
		if ctx.Err() != nil {
			return
		}
		payload, err := json.Marshal(timerFiredPayload{
			TimerID: string(tm.ID),
			Name:    tm.Name,
			Prompt:  tm.Prompt,
			FiredAt: now.Format(time.RFC3339Nano),
		})
		if err != nil {
			continue
		}
		dedupKey := fmt.Sprintf("timer:%s:%d", tm.ID, tm.NextFireAt.UTC().UnixNano())
		_, err = r.store.EnqueueInboxEvent(ctx, domain.InboxEvent{
			OwnerID:     tm.OwnerID,
			SessionID:   tm.SessionID,
			Kind:        "timer_fired",
			DedupKey:    dedupKey,
			PayloadJSON: payload,
			AvailableAt: now,
		})
		if err != nil {
			continue
		}
		ref := now
		if tm.NextFireAt.After(ref) {
			ref = tm.NextFireAt
		}
		nextFire, enabled, cronErr := ComputeNextFire(tm.CronExpr, ref)
		if cronErr != nil {
			nextFire = now
			enabled = false
		}
		if err := r.store.CompleteTimerFire(ctx, tm.ID, r.cfg.WorkerID, now, nextFire, enabled); err == nil {
			enqueuedAny = true
		}
	}
	if enqueuedAny {
		r.Notify()
	}
}
