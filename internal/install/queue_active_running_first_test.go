package install

import "testing"

// A queued task of the same type must not be reported while another runs:
// the PHP install status panel streams the reported task's output (F69400).
func TestActiveReportsRunningTaskBeforeQueued(t *testing.T) {
	q := New()
	defer q.Stop()

	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	running := q.Submit("php", "8.3", "install", func(out func(string)) error {
		out("installing\n")
		close(started)
		<-release
		return nil
	})
	<-started
	q.Submit("php", "8.4", "install", func(func(string)) error { return nil })
	q.Submit("php", "8.5", "install", func(func(string)) error { return nil })

	for i := 0; i < 200; i++ {
		if got := q.ActiveByType("php"); got == nil || got.ID != running.ID {
			t.Fatalf("ActiveByType(php) = %+v, want running task %s", got, running.ID)
		}
		if got := q.Active(); got == nil || got.ID != running.ID {
			t.Fatalf("Active() = %+v, want running task %s", got, running.ID)
		}
	}
}

// With nothing running, the task reported is the one the worker runs next.
func TestActiveReportsEarliestQueuedTask(t *testing.T) {
	q := &Queue{tasks: map[string]*Task{}, queue: make(chan *queueEntry, 32), stopCh: make(chan struct{}), maxKeep: 50}
	first := q.Submit("php", "8.2", "install", nil)
	for i := 0; i < 11; i++ { // IDs ...-10, ...-11, ... sort before ...-2 as strings
		q.Submit("php", "8.3", "install", nil)
	}
	for i := 0; i < 200; i++ {
		if got := q.ActiveByType("php"); got == nil || got.ID != first.ID {
			t.Fatalf("ActiveByType(php) = %+v, want earliest queued %s", got, first.ID)
		}
	}
}
