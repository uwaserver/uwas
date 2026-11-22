// Package install provides a global task manager for system installations.
// It serializes apt/dpkg operations to prevent lock conflicts and tracks
// task progress so the dashboard can resume monitoring after page navigation.
package install

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// TaskStatus represents the current state of a task.
type TaskStatus string

const (
	StatusQueued  TaskStatus = "queued"
	StatusRunning TaskStatus = "running"
	StatusDone    TaskStatus = "done"
	StatusError   TaskStatus = "error"
)

// Task represents a single installation/uninstallation operation.
type Task struct {
	ID        string     `json:"id"`
	Type      string     `json:"type"`   // "php", "database", "package"
	Name      string     `json:"name"`   // "PHP 8.5", "MariaDB", "certbot"
	Action    string     `json:"action"` // "install", "uninstall", "repair"
	Status    TaskStatus `json:"status"`
	Output    string     `json:"output"`
	Error     string     `json:"error,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`

	seq int // submission order, the order the worker runs queued tasks in
}

// cloneTask detaches timestamp pointers as well as the task's scalar fields.
func cloneTask(task *Task) Task {
	cp := *task
	if task.StartedAt != nil {
		started := *task.StartedAt
		cp.StartedAt = &started
	}
	if task.EndedAt != nil {
		ended := *task.EndedAt
		cp.EndedAt = &ended
	}
	return cp
}

// TaskFunc is the function that performs the actual installation work.
// It receives an output callback to stream progress.
type TaskFunc func(appendOutput func(string)) error

// Queue serializes system package operations and tracks their progress.
// It is request-scoped state (no goroutine lifetime that survives the
// process), so it is named Queue rather than Manager — refactor.md A15
// reserves "Manager" for daemon-like owners.
type Queue struct {
	mu       sync.Mutex
	tasks    map[string]*Task
	queue    chan *queueEntry
	stopCh   chan struct{}
	stopped  bool // set under mu by Stop; no task starts or queues after it
	taskSeq  int
	maxKeep  int           // max completed tasks to retain
	keepTime time.Duration // how long to keep completed tasks
}

type queueEntry struct {
	task *Task
	fn   TaskFunc
}

// Completed tasks remain queryable for keepTime, so subprocess output must
// not grow the queue's retained memory without bound. Keep the most recent
// output: it contains the useful failure/progress tail shown by the dashboard.
const maxTaskOutput = 2 << 20

const taskOutputTruncated = "...[earlier output truncated]\n"

func appendBoundedTaskOutput(current, line string) string {
	truncated := strings.HasPrefix(current, taskOutputTruncated)
	if truncated {
		current = strings.TrimPrefix(current, taskOutputTruncated)
	}
	if !truncated && len(current)+len(line) <= maxTaskOutput {
		return current + line
	}
	payloadLimit := maxTaskOutput - len(taskOutputTruncated)
	if truncated && len(current)+len(line) <= payloadLimit {
		return taskOutputTruncated + current + line
	}
	if len(line) >= payloadLimit {
		return taskOutputTruncated + line[len(line)-payloadLimit:]
	}
	keep := payloadLimit - len(line)
	if keep > len(current) {
		keep = len(current)
	}
	return taskOutputTruncated + current[len(current)-keep:] + line
}

// New creates a new install Queue and starts its background worker.
func New() *Queue {
	q := &Queue{
		tasks:    make(map[string]*Task),
		queue:    make(chan *queueEntry, 32),
		stopCh:   make(chan struct{}),
		maxKeep:  50,
		keepTime: 30 * time.Minute,
	}
	go q.worker()
	return q
}

// Submit queues a new installation task. Returns the task immediately.
// The task will execute when the queue worker is ready (serialized).
func (q *Queue) Submit(taskType, name, action string, fn TaskFunc) *Task {
	q.mu.Lock()
	// Enforce retention on every submission: tasks are only ever added here,
	// so callers that never List() cannot grow the map without bound (F64301).
	q.cleanupLocked()
	q.taskSeq++
	id := fmt.Sprintf("%s-%s-%d", taskType, action, q.taskSeq)
	task := &Task{
		ID:        id,
		Type:      taskType,
		Name:      name,
		Action:    action,
		Status:    StatusQueued,
		CreatedAt: time.Now(),
		seq:       q.taskSeq,
	}
	q.tasks[id] = task
	if q.stopped {
		end := time.Now()
		task.Status = StatusError
		task.Error = "manager stopped"
		task.EndedAt = &end
		cp := cloneTask(task)
		q.mu.Unlock()
		return &cp
	}
	cp := cloneTask(task)
	q.mu.Unlock()

	select {
	case q.queue <- &queueEntry{task: task, fn: fn}:
	case <-q.stopCh:
		q.mu.Lock()
		task.Status = StatusError
		task.Error = "manager stopped"
		cp = cloneTask(task)
		q.mu.Unlock()
	}
	return &cp
}

// Get returns a task by ID.
func (q *Queue) Get(id string) *Task {
	q.mu.Lock()
	defer q.mu.Unlock()
	t, ok := q.tasks[id]
	if !ok {
		return nil
	}
	// Return a copy to avoid races
	cp := cloneTask(t)
	return &cp
}

// Active returns the currently running task, if any, else the queued task
// that runs next.
func (q *Queue) Active() *Task {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.activeLocked(func(*Task) bool { return true })
}

// ActiveByType returns the running task of the given type, else the queued
// task of that type that runs next.
func (q *Queue) ActiveByType(taskType string) *Task {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.activeLocked(func(t *Task) bool { return t.Type == taskType })
}

// activeLocked picks the running matching task, else the earliest queued one.
// A map-order pick reported a queued task while another ran, so the PHP
// install panel alternated between the running install's output and a
// waiting task's empty one (F69400). Caller holds q.mu.
func (q *Queue) activeLocked(match func(*Task) bool) *Task {
	var next *Task
	for _, t := range q.tasks {
		if !match(t) {
			continue
		}
		switch t.Status {
		case StatusRunning:
			cp := cloneTask(t)
			return &cp
		case StatusQueued:
			if next == nil || t.seq < next.seq {
				next = t
			}
		}
	}
	if next == nil {
		return nil
	}
	cp := cloneTask(next)
	return &cp
}

// LatestByType returns the most recently created task of the given type
// (active or completed). Returns nil if no such task is retained.
func (q *Queue) LatestByType(taskType string) *Task {
	q.mu.Lock()
	defer q.mu.Unlock()
	var latest *Task
	for _, t := range q.tasks {
		if t.Type != taskType {
			continue
		}
		if latest == nil || t.CreatedAt.After(latest.CreatedAt) {
			latest = t
		}
	}
	if latest == nil {
		return nil
	}
	cp := cloneTask(latest)
	return &cp
}

// List returns all recent tasks (active + recently completed).
func (q *Queue) List() []Task {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.cleanupLocked()
	result := make([]Task, 0, len(q.tasks))
	for _, t := range q.tasks {
		result = append(result, cloneTask(t))
	}
	// Map iteration order is random; the task list endpoint paginates this
	// slice, so pages must come from a stable creation order (F64300).
	sort.Slice(result, func(i, j int) bool {
		if !result[i].CreatedAt.Equal(result[j].CreatedAt) {
			return result[i].CreatedAt.Before(result[j].CreatedAt)
		}
		return result[i].ID < result[j].ID
	})
	return result
}

// IsRunning returns true if any task is currently running.
func (q *Queue) IsRunning() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, t := range q.tasks {
		if t.Status == StatusRunning {
			return true
		}
	}
	return false
}

// Stop shuts down the queue worker. Tasks still queued are marked as
// failed and never start; a task already running is left to finish.
// Calling Stop more than once is a no-op.
func (q *Queue) Stop() {
	q.mu.Lock()
	if q.stopped {
		q.mu.Unlock()
		return
	}
	q.stopped = true
	end := time.Now()
	for _, t := range q.tasks {
		if t.Status == StatusQueued {
			t.Status = StatusError
			t.Error = "manager stopped"
			t.EndedAt = &end
		}
	}
	q.mu.Unlock()
	close(q.stopCh)
}

func (q *Queue) worker() {
	for {
		select {
		case <-q.stopCh:
			return
		case entry := <-q.queue:
			q.runTask(entry)
		}
	}
}

func (q *Queue) runTask(entry *queueEntry) {
	task := entry.task

	q.mu.Lock()
	if task.Status != StatusQueued { // failed by Stop before it could start
		q.mu.Unlock()
		return
	}
	now := time.Now()
	task.Status = StatusRunning
	task.StartedAt = &now
	q.mu.Unlock()

	appendOutput := func(line string) {
		q.mu.Lock()
		task.Output = appendBoundedTaskOutput(task.Output, line)
		q.mu.Unlock()
	}

	err := func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("task panicked: %v", r)
			}
		}()
		return entry.fn(appendOutput)
	}()

	q.mu.Lock()
	end := time.Now()
	task.EndedAt = &end
	if err != nil {
		task.Status = StatusError
		task.Error = err.Error()
	} else {
		task.Status = StatusDone
	}
	q.mu.Unlock()
}

func (q *Queue) cleanupLocked() {
	cutoff := time.Now().Add(-q.keepTime)

	// Prune by time: remove expired completed tasks.
	for id, t := range q.tasks {
		if t.Status != StatusRunning && t.Status != StatusQueued {
			if t.EndedAt != nil && t.EndedAt.Before(cutoff) {
				delete(q.tasks, id)
			}
		}
	}

	// Prune by count: if still over maxKeep, remove oldest completed tasks.
	if len(q.tasks) > q.maxKeep {
		type taskMeta struct {
			id        string
			createdAt time.Time
		}
		var completed []taskMeta
		for id, t := range q.tasks {
			if t.Status != StatusRunning && t.Status != StatusQueued {
				completed = append(completed, taskMeta{id, t.CreatedAt})
			}
		}
		sort.Slice(completed, func(i, j int) bool {
			return completed[i].createdAt.Before(completed[j].createdAt)
		})
		excess := len(q.tasks) - q.maxKeep
		if excess < len(completed) {
			completed = completed[:excess]
		}
		for _, t := range completed {
			delete(q.tasks, t.id)
		}
	}
}
