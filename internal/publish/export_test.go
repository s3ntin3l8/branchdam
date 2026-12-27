package publish

import "time"

// SetLink replaces the hardlink call.
func (w *Worker) SetLink(link func(oldname, newname string) error) { w.link = link }

// SetStep interrupts the worker at a named step, as a crash would.
func (w *Worker) SetStep(step func(name string) error) { w.step = step }

// SetHandoverDelay replaces the backoff of a waiting hand-over.
func (w *Worker) SetHandoverDelay(delay func(retries int64) time.Duration) { w.handoverDelay = delay }
