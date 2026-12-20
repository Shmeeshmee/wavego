package queue

import "github.com/Shmeeshmee/wavego/internal/config"

// SetMemory replaces the [memory] settings the queue admits by; the supervisor calls it after a reload of
// the config file. Sessions already admitted keep their leases.
func (q *Queue) SetMemory(m config.Memory) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.cfg = m
}

// memory returns the [memory] settings now; only outside with, which holds q.mu.
func (q *Queue) memory() config.Memory {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.cfg
}
