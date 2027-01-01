package collector

import (
	"context"
	"log"
	"slices"
	"sync"
	"time"

	"gocat/internal/lifecycle"
	"gocat/internal/memory/service"
)

type candidate struct {
	client   *client
	id       string
	progress service.Progress
	updated  int64
	due      bool
}

// Keep only pointers and progress, never message bodies. The center is the
// durable queue; losing this scheduling cache on restart is harmless.
type workQueue struct {
	mu       sync.Mutex
	healthMu sync.Mutex
	failures map[string]error
	pending  map[string]candidate
	order    []string
	wake     chan struct{}
	done     map[string]checkpoint
}

func newQueue() *workQueue {
	return &workQueue{pending: map[string]candidate{}, done: map[string]checkpoint{}, wake: make(chan struct{}, 1)}
}
func (q *workQueue) add(job candidate, urgent bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if urgent {
		q.order = slices.DeleteFunc(q.order, func(id string) bool { return id == job.id })
	}
	if _, ok := q.pending[job.id]; !ok || urgent {
		if urgent {
			q.order = append([]string{job.id}, q.order...)
		} else {
			q.order = append(q.order, job.id)
		}
	}
	q.pending[job.id] = job
	select {
	case q.wake <- struct{}{}:
	default:
	}
}
func (q *workQueue) next() (candidate, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.order) == 0 {
		return candidate{}, false
	}
	id := q.order[0]
	q.order = q.order[1:]
	job := q.pending[id]
	delete(q.pending, id)
	return job, true
}
func (q *workQueue) run(ctx context.Context) {
	for ctx.Err() == nil {
		job, ok := q.next()
		if !ok {
			select {
			case <-ctx.Done():
				return
			case <-q.wake:
			}
			continue
		}
		q.execute(ctx, job)
	}
}

func (q *workQueue) health(ctx context.Context, key string, err error) {
	q.healthMu.Lock()
	defer q.healthMu.Unlock()
	if q.failures == nil {
		q.failures = map[string]error{}
	}
	if err == nil {
		delete(q.failures, key)
	} else {
		q.failures[key] = err
	}
	for _, failure := range q.failures {
		lifecycle.Health(ctx, failure)
		return
	}
	lifecycle.Health(ctx, nil)
}

func (q *workQueue) execute(ctx context.Context, job candidate) {
	c, p := job.client, job.progress
	mark := checkpoint{job.updated, p.After, p.Version, time.Now().Unix() / 86400}
	if c.blocked(job.id) || (p.Pending == "" && c.hint(job.id) == "" && q.done[job.id] == mark) {
		return
	}
	// Refresh after waiting: privacy policy, cursor, or ownership may have changed.
	session, err := c.source.GetSession(ctx, job.id)
	if err != nil || session.ID != job.id || !session.Eligible(c.cfg.ProactiveDirectory) {
		return
	}
	var states map[string]service.Progress
	if err := c.call(ctx, request{Action: "progress", Sessions: []string{job.id}, At: time.Now().UnixMilli()}, &states); err != nil {
		log.Print("memory queue: progress unavailable")
		return
	}
	current := states[job.id]
	if !current.Enabled || current.Version != p.Version || current.After != p.After || current.Pending != p.Pending {
		return
	}
	if err := c.process(ctx, job.id, current, job.updated, job.due); err != nil {
		log.Printf("memory queue: %s", service.ErrorKind(err))
		return
	}
	q.done[job.id] = mark
}
