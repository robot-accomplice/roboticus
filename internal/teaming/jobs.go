package teaming

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

const maxRetainedJobs = 200

// JobManager tracks asynchronous delegated turns executed for A2A peers.
type JobManager struct {
	mu   sync.RWMutex
	jobs map[string]*DelegateJob
	ttl  time.Duration
}

// NewJobManager creates a bounded in-memory job manager for delegated peer turns.
func NewJobManager(ttl time.Duration) *JobManager {
	if ttl <= 0 {
		ttl = time.Hour
	}
	return &JobManager{
		jobs: make(map[string]*DelegateJob),
		ttl:  ttl,
	}
}

// Create inserts a new queued DelegateJob and prunes expired entries.
func (m *JobManager) Create(peerHandle, sessionID string) DelegateJob {
	now := time.Now().UTC()
	var b [10]byte
	_, _ = rand.Read(b[:])
	job := &DelegateJob{
		JobID:      "job_" + hex.EncodeToString(b[:]),
		PeerHandle: peerHandle,
		Status:     "queued",
		SessionID:  sessionID,
		CreatedAt:  now,
	}
	m.mu.Lock()
	m.pruneLocked(now)
	m.jobs[job.JobID] = job
	cp := *job
	m.mu.Unlock()
	return cp
}

// MarkRunning transitions jobID to running.
func (m *JobManager) MarkRunning(jobID string) {
	m.mu.Lock()
	if j, ok := m.jobs[jobID]; ok {
		j.Status = "running"
	}
	m.mu.Unlock()
}

// Complete marks jobID as completed with output, model, and sessionID.
func (m *JobManager) Complete(jobID, sessionID, output, model string) {
	now := time.Now().UTC()
	m.mu.Lock()
	if j, ok := m.jobs[jobID]; ok {
		j.Status = "completed"
		if sessionID != "" {
			j.SessionID = sessionID
		}
		j.Output = output
		j.Model = model
		j.CompletedAt = now
		j.DurationMs = now.Sub(j.CreatedAt).Milliseconds()
	}
	m.mu.Unlock()
}

// Fail marks jobID as failed with errMsg.
func (m *JobManager) Fail(jobID, errMsg string) {
	now := time.Now().UTC()
	m.mu.Lock()
	if j, ok := m.jobs[jobID]; ok {
		j.Status = "failed"
		j.Error = errMsg
		j.CompletedAt = now
		j.DurationMs = now.Sub(j.CreatedAt).Milliseconds()
	}
	m.mu.Unlock()
}

// Get returns a snapshot of jobID if it belongs to peerHandle.
func (m *JobManager) Get(jobID, peerHandle string) (DelegateJob, bool) {
	m.mu.RLock()
	j, ok := m.jobs[jobID]
	if !ok || (peerHandle != "" && j.PeerHandle != peerHandle) {
		m.mu.RUnlock()
		return DelegateJob{}, false
	}
	cp := *j
	m.mu.RUnlock()
	return cp, true
}

func (m *JobManager) pruneLocked(now time.Time) {
	for id, j := range m.jobs {
		if !j.CompletedAt.IsZero() && now.Sub(j.CompletedAt) > m.ttl {
			delete(m.jobs, id)
		}
	}
	for len(m.jobs) >= maxRetainedJobs {
		var oldestID string
		var oldestAt time.Time
		for id, j := range m.jobs {
			if oldestID == "" || j.CreatedAt.Before(oldestAt) {
				oldestID = id
				oldestAt = j.CreatedAt
			}
		}
		if oldestID == "" {
			break
		}
		delete(m.jobs, oldestID)
	}
}
