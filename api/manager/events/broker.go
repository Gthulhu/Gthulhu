package events

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Gthulhu/api/manager/domain"
	"github.com/rs/xid"
)

const (
	defaultPollInterval      = 5 * time.Second
	defaultHeartbeatInterval = 15 * time.Second
	defaultRecheckInterval   = 60 * time.Second
	defaultMaxStreamDuration = 30 * time.Minute
	defaultPollTimeout       = 10 * time.Second
	defaultRecheckTimeout    = 10 * time.Second
	defaultWriteTimeout      = 10 * time.Second
	defaultQueueSize         = 64
)

// Source supplies one poll of the current cluster state.
type Source interface {
	PollEvents(ctx context.Context) PollData
}

// Options configures poller and stream timings. Zero values use the defaults.
type Options struct {
	PollInterval      time.Duration
	HeartbeatInterval time.Duration
	RecheckInterval   time.Duration
	MaxStreamDuration time.Duration
	PollTimeout       time.Duration
	RecheckTimeout    time.Duration
	WriteTimeout      time.Duration
	QueueSize         int
	Now               func() time.Time
}

func (o Options) withDefaults() Options {
	if o.PollInterval <= 0 {
		o.PollInterval = defaultPollInterval
	}
	if o.HeartbeatInterval <= 0 {
		o.HeartbeatInterval = defaultHeartbeatInterval
	}
	if o.RecheckInterval <= 0 {
		o.RecheckInterval = defaultRecheckInterval
	}
	if o.MaxStreamDuration <= 0 {
		o.MaxStreamDuration = defaultMaxStreamDuration
	}
	if o.PollTimeout <= 0 {
		o.PollTimeout = defaultPollTimeout
	}
	if o.RecheckTimeout <= 0 {
		o.RecheckTimeout = defaultRecheckTimeout
	}
	if o.WriteTimeout <= 0 {
		o.WriteTimeout = defaultWriteTimeout
	}
	if o.QueueSize <= 0 {
		o.QueueSize = defaultQueueSize
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o
}

func DefaultOptions() Options {
	return Options{}.withDefaults()
}

// RecheckResult is returned by Session.Recheck. Invalid sessions are closed.
type RecheckResult struct {
	Valid       bool
	Permissions map[domain.PermissionKey]bool
}

// Session describes the authenticated user and how to revalidate the stream.
type Session struct {
	Permissions map[domain.PermissionKey]bool
	Recheck     func(ctx context.Context) (RecheckResult, error)
}

type outboundEvent struct {
	event Event
	time  time.Time
}

type client struct {
	queue     chan outboundEvent
	done      chan struct{}
	closeOnce sync.Once
	permMu    sync.RWMutex
	perms     map[domain.PermissionKey]bool
}

func newClient(queueSize int, permissions map[domain.PermissionKey]bool) *client {
	return &client{
		queue: make(chan outboundEvent, queueSize),
		done:  make(chan struct{}),
		perms: copyPermissions(permissions),
	}
}

func (c *client) close() {
	c.closeOnce.Do(func() { close(c.done) })
}

func (c *client) allows(permission domain.PermissionKey) bool {
	if permission == "" {
		return true
	}
	c.permMu.RLock()
	allowed := c.perms[permission]
	c.permMu.RUnlock()
	return allowed
}

func (c *client) setPermissions(permissions map[domain.PermissionKey]bool) {
	copied := copyPermissions(permissions)
	c.permMu.Lock()
	c.perms = copied
	c.permMu.Unlock()
}

func (c *client) currentPermissions() map[domain.PermissionKey]bool {
	c.permMu.RLock()
	defer c.permMu.RUnlock()
	return copyPermissions(c.perms)
}

func copyPermissions(permissions map[domain.PermissionKey]bool) map[domain.PermissionKey]bool {
	copied := make(map[domain.PermissionKey]bool, len(permissions))
	for key, allowed := range permissions {
		if allowed {
			copied[key] = true
		}
	}
	return copied
}

// Broker owns the SSE hub, the shared poller and the per-client stream loop.
type Broker struct {
	source Source
	opts   Options

	prefix string
	seq    atomic.Uint64

	clientsMu sync.Mutex
	clients   map[*client]struct{}

	pollerMu sync.Mutex
	running  bool
	cancel   context.CancelFunc
	done     chan struct{}

	stateMu     sync.RWMutex
	generation  uint64
	initialized bool
	readyCh     chan struct{}
	tracker     *Tracker
	current     PollData

	shutdownCh   chan struct{}
	closeOnce    sync.Once
	shutdownOnce sync.Once
}

func NewBroker(source Source, options Options) *Broker {
	opts := options.withDefaults()
	return &Broker{
		source:     source,
		opts:       opts,
		prefix:     xid.New().String(),
		clients:    map[*client]struct{}{},
		readyCh:    make(chan struct{}),
		tracker:    NewTracker(),
		shutdownCh: make(chan struct{}),
	}
}

// Close closes every open stream and stops the poller. It is idempotent.
func (b *Broker) Close() {
	if b == nil {
		return
	}
	b.closeOnce.Do(func() {
		b.shutdownOnce.Do(func() { close(b.shutdownCh) })
		b.clientsMu.Lock()
		for c := range b.clients {
			c.close()
			delete(b.clients, c)
		}
		b.clientsMu.Unlock()
		b.stopPollerForce()
	})
}

func (b *Broker) isShutdown() bool {
	select {
	case <-b.shutdownCh:
		return true
	default:
		return false
	}
}

// Publish broadcasts an event to every subscribed client whose permissions
// match. It never blocks on a slow client: a full queue disconnects that
// client so it will reconnect and receive a fresh snapshot.
func (b *Broker) Publish(event Event) {
	if b == nil || event.Type == "" {
		return
	}
	if b.isShutdown() {
		return
	}
	out := outboundEvent{event: event, time: b.opts.Now()}
	shouldStop := false
	b.clientsMu.Lock()
	for c := range b.clients {
		if !c.allows(event.Permission) {
			continue
		}
		select {
		case c.queue <- out:
		default:
			c.close()
			delete(b.clients, c)
			if len(b.clients) == 0 {
				shouldStop = true
			}
		}
	}
	b.clientsMu.Unlock()
	if shouldStop {
		go b.stopPoller()
	}
}

func (b *Broker) hasClients() bool {
	b.clientsMu.Lock()
	defer b.clientsMu.Unlock()
	return len(b.clients) > 0
}

func (b *Broker) addClient(c *client) bool {
	b.clientsMu.Lock()
	if b.isShutdown() {
		b.clientsMu.Unlock()
		return false
	}
	b.clients[c] = struct{}{}
	first := len(b.clients) == 1
	b.clientsMu.Unlock()
	if first {
		b.startPoller()
	}
	return true
}

func (b *Broker) removeClient(c *client) {
	b.clientsMu.Lock()
	_, existed := b.clients[c]
	delete(b.clients, c)
	remaining := len(b.clients)
	b.clientsMu.Unlock()
	c.close()
	if existed && remaining == 0 {
		b.stopPoller()
	}
}

func (b *Broker) startPoller() {
	if b.isShutdown() {
		return
	}
	b.pollerMu.Lock()
	if b.running || !b.hasClients() || b.isShutdown() {
		b.pollerMu.Unlock()
		return
	}
	// Reset the baseline so a stopped/restarted poller never emits bursts for
	// state that changed while no client was connected.
	generation := b.resetStateLocked()
	b.launchPollerLocked(generation)
	b.pollerMu.Unlock()
}

// launchPollerLocked starts the poller goroutine. Caller must hold pollerMu.
func (b *Broker) launchPollerLocked(generation uint64) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	b.running = true
	b.cancel = cancel
	b.done = done
	go b.pollLoop(ctx, done, generation)
}

func (b *Broker) stopPoller() {
	// Hold pollerMu across the whole transition so overlapping last-client
	// disconnects cannot reset the state twice or relaunch a stale poller.
	b.pollerMu.Lock()
	defer b.pollerMu.Unlock()
	if !b.running || b.hasClients() {
		return
	}
	cancel := b.cancel
	done := b.done
	b.resetStateLocked()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	if b.done == done {
		b.running = false
		b.cancel = nil
		b.done = nil
	}
	// A client may have connected while the old poller was stopping. Relaunch
	// with the current generation so its polls are accepted.
	if b.hasClients() && !b.isShutdown() && !b.running {
		b.stateMu.RLock()
		generation := b.generation
		b.stateMu.RUnlock()
		b.launchPollerLocked(generation)
	}
}

func (b *Broker) stopPollerForce() {
	b.pollerMu.Lock()
	defer b.pollerMu.Unlock()
	if !b.running {
		return
	}
	cancel := b.cancel
	done := b.done
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	if b.done == done {
		b.running = false
		b.cancel = nil
		b.done = nil
	}
	b.resetStateLocked()
}

// resetStateLocked clears the cached baseline. Caller must hold pollerMu.
func (b *Broker) resetStateLocked() uint64 {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()
	b.generation++
	generation := b.generation
	// Waiters that captured the old readiness channel must wake up and wait
	// on the replacement instead of blocking until their connection closes.
	if !b.initialized && b.readyCh != nil {
		close(b.readyCh)
	}
	b.initialized = false
	b.readyCh = make(chan struct{})
	b.tracker = NewTracker()
	b.current = PollData{}
	return generation
}

func (b *Broker) pollLoop(ctx context.Context, done chan struct{}, generation uint64) {
	defer close(done)
	if ctx.Err() != nil {
		return
	}
	b.runPoll(ctx, generation)
	ticker := time.NewTicker(b.opts.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.runPoll(ctx, generation)
		}
	}
}

func (b *Broker) runPoll(ctx context.Context, generation uint64) {
	if ctx.Err() != nil {
		return
	}
	if b.source == nil {
		b.applyPollData(generation, PollData{})
		return
	}
	pollCtx, cancel := context.WithTimeout(ctx, b.opts.PollTimeout)
	data := b.source.PollEvents(pollCtx)
	cancel()
	if ctx.Err() != nil {
		return
	}
	events := b.applyPollData(generation, data)
	for _, event := range events {
		b.Publish(event)
	}
}

func (b *Broker) applyPollData(generation uint64, data PollData) []Event {
	observations := observationsFromPollData(data)
	b.stateMu.Lock()
	if b.generation != generation {
		b.stateMu.Unlock()
		return nil
	}
	if b.tracker == nil {
		b.tracker = NewTracker()
	}
	events := b.tracker.Update(observations)
	if data.NodesKnown {
		b.current.Nodes = data.Nodes
		b.current.NodesKnown = true
	}
	if data.SchedulerKnown {
		b.current.Scheduler = data.Scheduler
		b.current.SchedulerKnown = true
	}
	if !b.initialized {
		b.initialized = true
		if b.readyCh != nil {
			close(b.readyCh)
		}
	}
	b.stateMu.Unlock()
	return events
}

func observationsFromPollData(data PollData) []NodeObservation {
	byNode := map[string]*NodeObservation{}
	get := func(nodeID string) *NodeObservation {
		obs := byNode[nodeID]
		if obs == nil {
			obs = &NodeObservation{NodeID: nodeID}
			byNode[nodeID] = obs
		}
		return obs
	}
	if data.NodesKnown {
		for _, node := range data.Nodes {
			if node == nil || node.Name == "" {
				continue
			}
			status := node.Status
			obs := get(node.Name)
			obs.NodeStatus = &status
		}
	}
	if data.SchedulerKnown {
		for _, observation := range data.Scheduler {
			nodeID := observation.Result.NodeID
			if nodeID == "" {
				continue
			}
			result := observation.Result
			obs := get(nodeID)
			obs.Scheduler = &result
			if observation.DMOnline != nil {
				online := *observation.DMOnline
				obs.DMOnline = &online
				obs.DMError = observation.DMError
			}
		}
	}
	out := make([]NodeObservation, 0, len(byNode))
	for _, obs := range byNode {
		out = append(out, *obs)
	}
	return out
}

func (b *Broker) waitForSnapshot(ctx context.Context, c *client) (PollData, error) {
	for {
		b.stateMu.RLock()
		if b.initialized {
			data := b.current
			b.stateMu.RUnlock()
			return data, nil
		}
		ready := b.readyCh
		b.stateMu.RUnlock()

		select {
		case <-ready:
			continue
		case <-ctx.Done():
			return PollData{}, ctx.Err()
		case <-b.shutdownCh:
			return PollData{}, context.Canceled
		case <-c.done:
			return PollData{}, context.Canceled
		}
	}
}

// Serve streams events to one client until it disconnects, its session is
// revoked, the maximum stream duration expires, or the broker shuts down.
// The snapshot is always the first event on the connection.
func (b *Broker) Serve(ctx context.Context, w http.ResponseWriter, session Session) error {
	if b.isShutdown() {
		return nil
	}
	c := newClient(b.opts.QueueSize, session.Permissions)
	if !b.addClient(c) {
		return nil
	}
	defer b.removeClient(c)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	controller := http.NewResponseController(w)
	_ = controller.Flush()

	data, err := b.waitForSnapshot(ctx, c)
	if err != nil {
		return nil
	}
	snapshot := data.SnapshotFor(c.currentPermissions())
	if err := b.writeEventAt(w, controller, Event{
		Type:     EventSnapshot,
		Severity: SeverityInfo,
		Data:     snapshot,
	}, b.opts.Now()); err != nil {
		return nil
	}

	heartbeat := time.NewTicker(b.opts.HeartbeatInterval)
	defer heartbeat.Stop()
	recheck := time.NewTicker(b.opts.RecheckInterval)
	defer recheck.Stop()
	maxDuration := time.NewTimer(b.opts.MaxStreamDuration)
	defer maxDuration.Stop()

	// Rechecks use a bounded context that is canceled when the stream or
	// broker closes so a stalled repository query cannot delay shutdown,
	// heartbeats, or the maximum stream duration.
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	go func() {
		select {
		case <-b.shutdownCh:
			cancelStream()
		case <-c.done:
			cancelStream()
		case <-maxDuration.C:
			cancelStream()
		case <-streamCtx.Done():
		}
	}()

	for {
		select {
		case <-streamCtx.Done():
			return nil
		case <-b.shutdownCh:
			return nil
		case <-c.done:
			return nil
		case <-heartbeat.C:
			if err := b.writeRaw(w, controller, []byte(": ping\n\n")); err != nil {
				return nil
			}
		case <-recheck.C:
			if session.Recheck == nil {
				continue
			}
			recheckCtx, cancel := context.WithTimeout(streamCtx, b.opts.RecheckTimeout)
			result, err := session.Recheck(recheckCtx)
			cancel()
			if err != nil || !result.Valid {
				return nil
			}
			c.setPermissions(result.Permissions)
		case out := <-c.queue:
			if !c.allows(out.event.Permission) {
				continue
			}
			if err := b.writeEventAt(w, controller, out.event, out.time); err != nil {
				return nil
			}
		}
	}
}

func (b *Broker) writeEventAt(w http.ResponseWriter, controller *http.ResponseController, event Event, at time.Time) error {
	env := Envelope{
		V:        EventVersion,
		Time:     at.UTC().Format(time.RFC3339),
		Severity: event.Severity,
		NodeID:   event.NodeID,
		Data:     event.Data,
	}
	payload, err := json.Marshal(env)
	if err != nil {
		return err
	}
	id := fmt.Sprintf("%s-%d", b.prefix, b.seq.Add(1))
	frame := fmt.Sprintf("id: %s\nevent: %s\ndata: %s\n\n", id, event.Type, payload)
	return b.writeRaw(w, controller, []byte(frame))
}

func (b *Broker) writeRaw(w http.ResponseWriter, controller *http.ResponseController, frame []byte) error {
	_ = controller.SetWriteDeadline(time.Now().Add(b.opts.WriteTimeout))
	if _, err := w.Write(frame); err != nil {
		return err
	}
	return controller.Flush()
}
