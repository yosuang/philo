package runtime

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	pctx "github.com/yosuang/philo/server/internal/context"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/hands"
	"github.com/yosuang/philo/server/internal/hub"
	"github.com/yosuang/philo/server/internal/llm"
	"github.com/yosuang/philo/server/internal/memory"
	"github.com/yosuang/philo/server/internal/policy"
	"github.com/yosuang/philo/server/internal/store"
)

const (
	DefaultLeaseTTL          = 30 * time.Second
	DefaultInboxPollInterval = 500 * time.Millisecond
	DefaultTimerPollInterval = 500 * time.Millisecond
	DefaultMaxConcurrentRuns = 32
	DefaultMaxToolIterations = 12
	leaseContentionRetry     = 20 * time.Millisecond
)

type Config struct {
	WorkerID             string
	LeaseTTL             time.Duration
	InboxPollInterval    time.Duration
	TimerPollInterval    time.Duration
	RecoveryInterval     time.Duration
	MaxConcurrentRuns    int
	MaxToolIterations    int
	WorkspaceBaseDir     string
	AllowPrivateWebFetch bool
	WebFetchHTTPClient   *http.Client
	Budget               pctx.BudgetConfig
}

func (c Config) withDefaults() Config {
	if strings.TrimSpace(c.WorkerID) == "" {
		c.WorkerID = "worker-" + uuid.NewString()
	}
	if c.LeaseTTL <= 0 {
		c.LeaseTTL = DefaultLeaseTTL
	}
	if c.InboxPollInterval <= 0 {
		c.InboxPollInterval = DefaultInboxPollInterval
	}
	if c.TimerPollInterval <= 0 {
		c.TimerPollInterval = DefaultTimerPollInterval
	}
	if c.RecoveryInterval <= 0 {
		c.RecoveryInterval = max(c.LeaseTTL/2, 50*time.Millisecond)
	}
	if c.MaxConcurrentRuns <= 0 {
		c.MaxConcurrentRuns = DefaultMaxConcurrentRuns
	}
	if c.MaxToolIterations <= 0 {
		c.MaxToolIterations = DefaultMaxToolIterations
	}
	if strings.TrimSpace(c.WorkspaceBaseDir) == "" {
		c.WorkspaceBaseDir = filepath.Join(os.TempDir(), "philo-workspaces")
	}
	return c
}

type Dependencies struct {
	Store      store.Store
	LLMClient  *llm.Client
	RoleRouter *llm.RoleRouter
	Hands      *hands.Registry
	Gate       *policy.Gate
	Memory     *memory.Engine
	Hub        *hub.Hub
}

type activeRunHandle struct {
	runID  domain.RunID
	cancel context.CancelFunc
}

type Runtime struct {
	cfg        Config
	store      store.Store
	llmClient  *llm.Client
	router     *llm.RoleRouter
	hands      *hands.Registry
	gate       *policy.Gate
	memory     *memory.Engine
	hub        *hub.Hub
	webClient  *http.Client

	inboxWake chan struct{}
	timerWake chan struct{}
	sem       chan struct{}

	started  atomic.Bool
	bgCtx    context.Context
	bgCancel context.CancelFunc
	wg       sync.WaitGroup

	activeMu   sync.Mutex
	activeRuns map[domain.SessionID]activeRunHandle
}

func New(deps Dependencies, cfg Config) *Runtime {
	cfg = cfg.withDefaults()
	gate := deps.Gate
	if gate == nil {
		gate = policy.NewGate(nil)
	}
	handsReg := deps.Hands
	if handsReg == nil {
		handsReg = hands.NewDefaultRegistry()
	}
	webClient := cfg.WebFetchHTTPClient
	if webClient == nil {
		webClient = newWebFetchClient(cfg.AllowPrivateWebFetch)
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	return &Runtime{
		cfg:        cfg,
		store:      deps.Store,
		llmClient:  deps.LLMClient,
		router:     deps.RoleRouter,
		hands:      handsReg,
		gate:       gate,
		memory:     deps.Memory,
		hub:        deps.Hub,
		webClient:  webClient,
		inboxWake:  make(chan struct{}, 1),
		timerWake:  make(chan struct{}, 1),
		sem:        make(chan struct{}, cfg.MaxConcurrentRuns),
		bgCtx:      bgCtx,
		bgCancel:   bgCancel,
		activeRuns: make(map[domain.SessionID]activeRunHandle),
	}
}

func (r *Runtime) Start(ctx context.Context) {
	if r == nil || r.store == nil {
		return
	}
	if !r.started.CompareAndSwap(false, true) {
		return
	}
	r.bgCancel()
	r.bgCtx, r.bgCancel = context.WithCancel(ctx)

	_, _ = r.RecoverOrphans(ctx)

	r.wg.Add(3)
	go r.recoveryLoop(r.bgCtx)
	go r.inboxLoop(r.bgCtx)
	go r.timerLoop(r.bgCtx)
}

func (r *Runtime) Wait() {
	if r == nil {
		return
	}
	r.wg.Wait()
}

func (r *Runtime) Notify() {
	if r == nil {
		return
	}
	select {
	case r.inboxWake <- struct{}{}:
	default:
	}
}

func (r *Runtime) NotifyTimer() {
	if r == nil {
		return
	}
	select {
	case r.timerWake <- struct{}{}:
	default:
	}
}

func (r *Runtime) CancelSession(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) (bool, error) {
	if _, err := r.store.GetSession(ctx, ownerID, sessionID); err != nil {
		return false, err
	}
	r.activeMu.Lock()
	handle, ok := r.activeRuns[sessionID]
	r.activeMu.Unlock()
	if ok && handle.cancel != nil {
		handle.cancel()
		return true, nil
	}
	return false, nil
}

func (r *Runtime) inboxLoop(ctx context.Context) {
	defer r.wg.Done()
	ticker := time.NewTicker(r.cfg.InboxPollInterval)
	defer ticker.Stop()

	r.dispatchDueInbox(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-r.inboxWake:
			r.dispatchDueInbox(ctx)
		case <-ticker.C:
			r.dispatchDueInbox(ctx)
		}
	}
}

func (r *Runtime) dispatchDueInbox(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	avail := cap(r.sem) - len(r.sem)
	if avail <= 0 {
		return
	}
	now := time.Now().UTC()
	claimed, err := r.store.ClaimDueInboxEvents(ctx, r.cfg.WorkerID, avail, r.cfg.LeaseTTL, now)
	if err != nil || len(claimed) == 0 {
		return
	}

	seenSession := make(map[domain.SessionID]bool, len(claimed))
	for _, evt := range claimed {
		if ctx.Err() != nil {
			_ = r.store.ReleaseInboxEvent(context.Background(), evt.ID, r.cfg.WorkerID, time.Now().UTC())
			continue
		}
		if seenSession[evt.SessionID] || r.isSessionLocallyActive(evt.SessionID) {
			r.rescheduleInboxEvent(evt.ID)
			continue
		}
		select {
		case r.sem <- struct{}{}:
			seenSession[evt.SessionID] = true
			r.wg.Add(1)
			go func(ev domain.InboxEvent) {
				defer r.wg.Done()
				defer func() { <-r.sem }()
				r.processInboxEvent(ctx, ev)
			}(evt)
		default:
			r.rescheduleInboxEvent(evt.ID)
		}
	}
}

func (r *Runtime) isSessionLocallyActive(sessionID domain.SessionID) bool {
	r.activeMu.Lock()
	_, ok := r.activeRuns[sessionID]
	r.activeMu.Unlock()
	return ok
}

func (r *Runtime) rescheduleInboxEvent(eventID domain.InboxEventID) {
	retryAt := time.Now().UTC().Add(leaseContentionRetry)
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = r.store.ReleaseInboxEvent(cleanupCtx, eventID, r.cfg.WorkerID, retryAt)
	cancel()
	time.AfterFunc(leaseContentionRetry+2*time.Millisecond, r.Notify)
}

func (r *Runtime) processInboxEvent(parentCtx context.Context, evt domain.InboxEvent) {
	now := time.Now().UTC()
	runID := domain.RunID(uuid.NewString())

	lease, err := r.store.ClaimSessionLease(parentCtx, evt.SessionID, r.cfg.WorkerID, runID, r.cfg.LeaseTTL, now)
	if err != nil {
		if errors.Is(err, domain.ErrLeaseHeld) {
			r.rescheduleInboxEvent(evt.ID)
			return
		}
		if errors.Is(err, domain.ErrNotFound) {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = r.store.CompleteInboxEvent(cleanupCtx, evt.ID, r.cfg.WorkerID)
			cancel()
		}
		return
	}

	runCtx, runCancel := context.WithCancel(parentCtx)
	r.activeMu.Lock()
	r.activeRuns[evt.SessionID] = activeRunHandle{runID: runID, cancel: runCancel}
	r.activeMu.Unlock()

	heartbeatStop := make(chan struct{})
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		interval := max(r.cfg.LeaseTTL/3, 25*time.Millisecond)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-heartbeatStop:
				return
			case <-runCtx.Done():
				return
			case <-ticker.C:
				renewCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				_, rErr := r.store.RenewSessionLease(renewCtx, evt.SessionID, r.cfg.WorkerID, lease.Epoch, r.cfg.LeaseTTL, time.Now().UTC())
				cancel()
				if errors.Is(rErr, domain.ErrLeaseHeld) {
					runCancel()
					return
				}
			}
		}
	}()

	defer func() {
		close(heartbeatStop)
		<-heartbeatDone
		runCancel()

		r.activeMu.Lock()
		if cur, ok := r.activeRuns[evt.SessionID]; ok && cur.runID == runID {
			delete(r.activeRuns, evt.SessionID)
		}
		r.activeMu.Unlock()

		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = r.store.ReleaseSessionLease(cleanupCtx, evt.SessionID, r.cfg.WorkerID, lease.Epoch)
		cancel()
		if parentCtx.Err() == nil {
			r.Notify()
		}
	}()

	run, err := r.store.CreateRun(runCtx, domain.Run{
		ID:             runID,
		OwnerID:        evt.OwnerID,
		SessionID:      evt.SessionID,
		TriggerEventID: evt.ID,
		State:          domain.RunQueued,
	})
	if err != nil {
		return
	}

	completed := r.executeRunForEvent(runCtx, evt, run)
	if completed {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = r.store.CompleteInboxEvent(cleanupCtx, evt.ID, r.cfg.WorkerID)
		cancel()
	}
}
