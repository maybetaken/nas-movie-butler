package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	stateTrying      = "trying"
	stateDownloading = "downloading"
	stateComplete    = "complete"
	stateFailed      = "failed"
	stateCancelling  = "cancelling"
	stateCancelled   = "cancelled"

	maxJobHistory = 30
)

var stateText = map[string]string{
	stateTrying:      "正在寻找能下载的版本",
	stateDownloading: "正在下载",
	stateComplete:    "下载完成",
	stateFailed:      "这次没有下载成功",
	stateCancelling:  "正在取消",
	stateCancelled:   "已取消下载",
}

var attemptText = map[string]string{
	"pending":           "等待尝试",
	"resolving":         "正在解析资源",
	"creating":          "正在添加到迅雷",
	"testing":           "正在测试下载速度",
	"ok":                "速度达标，已开始下载",
	"too_slow":          "速度太慢",
	"no_speed":          "没有速度",
	"timeout":           "测试超时",
	"resolve_failed":    "解析失败或超时",
	"rejected_mismatch": "内容与片名不符",
	"create_failed":     "添加任务失败",
	"task_error":        "下载出错",
	"task_lost":         "任务丢失",
	"poll_failed":       "读取状态失败",
	"interrupted":       "服务重启，尝试中断",
}

type persistedState struct {
	Jobs []Job `json:"jobs"`
}

// JobManager owns download jobs and runs the speed test state machine.
type JobManager struct {
	cfg    Config
	x      XunleiBackend
	search *SearchEngine

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu         sync.Mutex
	jobs       map[string]*Job
	order      []string // newest first
	trialJobID string
	statePath  string

	dirMu      sync.Mutex
	cachedDir  string
	dirExpires time.Time

	now func() time.Time
}

// NewJobManager creates the manager, restores persisted jobs and resumes
// monitoring for downloads that were already committed before a restart.
func NewJobManager(cfg Config, x XunleiBackend, search *SearchEngine, dataDir string) *JobManager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &JobManager{
		cfg: cfg, x: x, search: search, ctx: ctx, cancel: cancel,
		jobs: map[string]*Job{}, statePath: filepath.Join(dataDir, "state.json"), now: time.Now,
	}
	m.load()
	m.recover()

	m.wg.Add(1)
	go m.progressSaver()
	return m
}

func (m *JobManager) load() {
	raw, err := os.ReadFile(m.statePath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("cannot read job state", "error", err.Error())
		}
		return
	}
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		slog.Warn("job state is corrupt; starting with an empty history", "error", err.Error())
		return
	}
	for i := range st.Jobs {
		j := st.Jobs[i]
		j.cancel = nil
		if j.ID == "" {
			continue
		}
		cp := j
		m.jobs[j.ID] = &cp
		m.order = append(m.order, j.ID)
	}
	sort.SliceStable(m.order, func(i, j int) bool {
		return m.jobs[m.order[i]].CreatedAt.After(m.jobs[m.order[j]].CreatedAt)
	})
}

func (m *JobManager) recover() {
	now := m.now()
	changed := false
	toClean := []struct {
		jobID   string
		taskID  string
		attempt int
	}{}
	var resume []string
	for _, id := range m.order {
		j := m.jobs[id]
		switch j.State {
		case stateTrying:
			j.State = stateFailed
			j.StateText = stateText[stateFailed]
			j.Error = "服务重启了，这次找片过程被中断，请重新点一次下载。"
			j.ErrorDetail = "app restarted while speed-testing a candidate"
			j.SpeedBPS = 0
			j.Candidate = nil
			if t := now; j.CompletedAt == nil {
				j.CompletedAt = &t
			}
			j.UpdatedAt = now
			for k := range j.Attempts {
				if j.Attempts[k].EndedAt == nil {
					j.Attempts[k].Status = "interrupted"
					j.Attempts[k].StatusText = attemptText["interrupted"]
					e := now
					j.Attempts[k].EndedAt = &e
				}
			}
			if j.TempTaskID != "" {
				toClean = append(toClean, struct {
					jobID   string
					taskID  string
					attempt int
				}{j.ID, j.TempTaskID, j.CurrentAttempt - 1})
				j.TempTaskID = ""
			}
			changed = true
		case stateCancelling:
			if j.TaskID == "" {
				if j.TempTaskID != "" {
					toClean = append(toClean, struct {
						jobID   string
						taskID  string
						attempt int
					}{j.ID, j.TempTaskID, j.CurrentAttempt - 1})
					j.TempTaskID = ""
				}
				j.State = stateCancelled
				j.StateText = stateText[stateCancelled]
				j.CancelRequested = true
				j.SpeedBPS = 0
				t := now
				j.CompletedAt = &t
				j.UpdatedAt = now
				changed = true
			} else {
				j.CancelRequested = true
				j.cancel = nil
				resume = append(resume, j.ID)
			}
		case stateDownloading:
			if j.TaskID == "" {
				j.State = stateFailed
				j.StateText = stateText[stateFailed]
				j.Error = "服务重启后找不到原来的下载任务，请重新下载一次。"
				j.ErrorDetail = "missing task id after restart"
				t := now
				j.CompletedAt = &t
				j.UpdatedAt = now
				changed = true
			} else {
				resume = append(resume, j.ID)
			}
		}
	}
	if changed {
		m.mu.Lock()
		m.persistLocked()
		m.mu.Unlock()
	}
	for _, c := range toClean {
		c := c
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			if err := m.cleanupTask(c.jobID, c.attempt, c.taskID); err != nil {
				slog.Warn("cleanup of interrupted trial task failed", "job", c.jobID, "error", err.Error())
			}
		}()
	}
	for _, id := range resume {
		id := id
		m.mu.Lock()
		j := m.jobs[id]
		ctx, cancel := context.WithCancel(m.ctx)
		j.cancel = cancel
		attemptIdx := j.CurrentAttempt - 1
		if attemptIdx < 0 {
			attemptIdx = 0
		}
		taskID := j.TaskID
		m.mu.Unlock()
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			out := m.monitorCommitted(ctx, id, attemptIdx, taskID)
			switch out.kind {
			case "failed_task":
				m.failJob(id, "下载中途出错了，请重新下载一次。", out.detail)
			case "lost", "gone":
				m.failJob(id, out.userError, out.detail)
			}
		}()
	}
}

func (m *JobManager) progressSaver() {
	defer m.wg.Done()
	ticker := time.NewTicker(8 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
			m.mu.Lock()
			active := false
			for _, j := range m.jobs {
				if j.State == stateDownloading {
					active = true
					break
				}
			}
			if active {
				m.persistLocked()
			}
			m.mu.Unlock()
		}
	}
}

// Shutdown asks all running jobs and monitors to stop. Committed downloads
// stay in Xunlei; their state is persisted and monitoring resumes on restart.
func (m *JobManager) Shutdown(ctx context.Context) {
	m.cancel()
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
	m.mu.Lock()
	m.persistLocked()
	m.mu.Unlock()
}

func (m *JobManager) persistLocked() {
	st := persistedState{Jobs: make([]Job, 0, len(m.order))}
	// Persist oldest first for a stable, readable file.
	ids := append([]string(nil), m.order...)
	sort.SliceStable(ids, func(i, j int) bool {
		return m.jobs[ids[i]].CreatedAt.Before(m.jobs[ids[j]].CreatedAt)
	})
	for _, id := range ids {
		if j, ok := m.jobs[id]; ok {
			st.Jobs = append(st.Jobs, j.clone())
		}
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		slog.Error("cannot encode job state", "error", err.Error())
		return
	}
	dir := filepath.Dir(m.statePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		slog.Error("cannot create state directory", "error", err.Error())
		return
	}
	tmp := m.statePath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		slog.Error("cannot write job state", "error", err.Error())
		return
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		slog.Error("cannot write job state", "error", err.Error())
		return
	}
	_ = f.Sync()
	_ = f.Close()
	if err := os.Rename(tmp, m.statePath); err != nil {
		slog.Error("cannot replace job state", "error", err.Error())
	}
}

func (m *JobManager) pruneLocked() {
	for len(m.order) > maxJobHistory {
		// Remove the oldest finished job; never drop an active one.
		removed := false
		for i := len(m.order) - 1; i >= 0; i-- {
			id := m.order[i]
			j := m.jobs[id]
			if j != nil && (j.State == stateComplete || j.State == stateFailed || j.State == stateCancelled) {
				delete(m.jobs, id)
				m.order = append(m.order[:i], m.order[i+1:]...)
				removed = true
				break
			}
		}
		if !removed {
			break
		}
	}
}

// CreateJob starts a download. With auto=true the top ranked accurate
// candidates are tried; otherwise candidateID is tried first and the ranked
// fallback list follows it.
func (m *JobManager) CreateJob(searchID, candidateID string, auto bool) (Job, error) {
	query, candidates, err := m.search.CandidatesForJob(searchID, candidateID, auto)
	if err != nil {
		return Job{}, err
	}
	if len(candidates) == 0 {
		return Job{}, &SelectionError{Code: "no_candidates", Message: "没有可下载的版本，请重新搜索", Status: 409}
	}
	maxAttempts := queryMaxAttempts(m.cfg)
	if len(candidates) > maxAttempts {
		candidates = candidates[:maxAttempts]
	}

	// Xunlei queues new tasks once its concurrent download slots are full.
	// Those queued tasks show 0 speed, which would otherwise look like a slow
	// source and burn through every fallback candidate. Check the NAS queue
	// before starting a job and explain the situation instead.
	if counter, ok := m.x.(interface {
		ActiveDownloadCount(context.Context) (int, error)
	}); ok {
		limit := m.cfg.XunleiMaxActive
		if limit <= 0 {
			limit = 5
		}
		qctx, cancel := context.WithTimeout(m.ctx, 4*time.Second)
		active, qerr := counter.ActiveDownloadCount(qctx)
		cancel()
		if qerr == nil && active >= limit {
			return Job{}, &SelectionError{
				Code: "xunlei_queue_full", Status: 409,
				Message: fmt.Sprintf("NAS 迅雷里已经有 %d 个任务在下载或等待（同时最多 %d 个）。新任务会一直排队等待，请先等一个下载完成或暂停后再点下载。", active, limit),
			}
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.trialJobID != "" {
		if other, ok := m.jobs[m.trialJobID]; ok && other.State == stateTrying {
			return Job{}, &SelectionError{
				Code: "trial_busy", Status: 409,
				Message: fmt.Sprintf("正在为《%s》测试片源，请等几十秒再试。", other.Query),
			}
		}
		m.trialJobID = ""
	}
	now := m.now()
	job := &Job{
		ID: newRandomID(8), Query: query, State: stateTrying, StateText: stateText[stateTrying],
		Attempts: []Attempt{}, AttemptTotal: len(candidates), CreatedAt: now, UpdatedAt: now,
	}
	m.jobs[job.ID] = job
	m.order = append([]string{job.ID}, m.order...)
	m.pruneLocked()
	ctx, cancel := context.WithCancel(m.ctx)
	job.cancel = cancel
	m.trialJobID = job.ID
	m.persistLocked()
	clone := job.clone()

	m.wg.Add(1)
	go m.runJob(ctx, job.ID, candidates)
	return clone, nil
}

// GetJob returns a copy of one job.
func (m *JobManager) GetJob(id string) (Job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return Job{}, false
	}
	return j.clone(), true
}

// ListJobs returns all retained jobs, newest first.
func (m *JobManager) ListJobs() []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Job, 0, len(m.order))
	for _, id := range m.order {
		if j, ok := m.jobs[id]; ok {
			out = append(out, j.clone())
		}
	}
	return out
}

// ActiveCount counts jobs that are still trying, downloading or cancelling.
func (m *JobManager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, j := range m.jobs {
		if j.State == stateTrying || j.State == stateDownloading || j.State == stateCancelling {
			n++
		}
	}
	return n
}

// CancelJob cancels an active job. The worker removes the trial/committed task
// (including its partial files) from Xunlei before marking it cancelled.
func (m *JobManager) CancelJob(id string) (Job, error) {
	m.mu.Lock()
	j, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return Job{}, &SelectionError{Code: "job_not_found", Message: "找不到这个下载任务", Status: 404}
	}
	if j.State == stateComplete || j.State == stateFailed || j.State == stateCancelled {
		cp := j.clone()
		m.mu.Unlock()
		return cp, &SelectionError{Code: "job_finished", Message: "这个下载已经结束，不需要取消。", Status: 409}
	}
	if j.CancelRequested {
		cp := j.clone()
		m.mu.Unlock()
		return cp, nil
	}
	j.CancelRequested = true
	if j.State == stateTrying || j.State == stateDownloading {
		j.State = stateCancelling
		j.StateText = stateText[stateCancelling]
		j.UpdatedAt = m.now()
	}
	if j.cancel != nil {
		j.cancel()
	}
	cp := j.clone()
	m.persistLocked()
	m.mu.Unlock()
	return cp, nil
}

// ---------- state helpers ----------

func (m *JobManager) isCancelRequested(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	return ok && j.CancelRequested
}

func (m *JobManager) releaseTrial(id string) {
	m.mu.Lock()
	if m.trialJobID == id {
		m.trialJobID = ""
	}
	m.mu.Unlock()
}

func (m *JobManager) acquireTrial(ctx context.Context, id string) bool {
	for {
		m.mu.Lock()
		if m.trialJobID == "" || m.trialJobID == id {
			m.trialJobID = id
			m.mu.Unlock()
			return true
		}
		// A stale lock from a finished job must never block new jobs.
		if j, ok := m.jobs[m.trialJobID]; !ok || (j.State != stateTrying && j.State != stateCancelling) {
			m.trialJobID = id
			m.mu.Unlock()
			return true
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (m *JobManager) markSwitching(jobID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok {
		return
	}
	j.State = stateTrying
	j.StateText = stateText[stateTrying]
	j.Candidate = nil
	j.TaskID = ""
	j.TempTaskID = ""
	j.FileName = ""
	j.Progress = 0
	j.DownloadedBytes = 0
	j.SizeBytes = 0
	j.SpeedBPS = 0
	j.UpdatedAt = m.now()
	m.persistLocked()
}

func (m *JobManager) prepareRetryAttempt(jobID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok || j.CancelRequested {
		return false
	}
	j.State = stateTrying
	j.StateText = stateText[stateTrying]
	j.Candidate = nil
	j.TaskID = ""
	j.TempTaskID = ""
	j.FileName = ""
	j.Progress = 0
	j.DownloadedBytes = 0
	j.SizeBytes = 0
	j.SpeedBPS = 0
	j.Error = ""
	j.ErrorDetail = ""
	j.CompletedAt = nil
	j.UpdatedAt = m.now()
	m.persistLocked()
	return true
}

func (m *JobManager) beginAttempt(jobID string, idx int, c Candidate) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok {
		return
	}
	now := m.now()
	att := Attempt{
		Index: idx + 1, Source: c.Source, SourceLabel: c.SourceLabel, Title: c.Title,
		SizeBytes: c.SizeBytes, Status: "resolving", StatusText: attemptText["resolving"], StartedAt: now,
	}
	if idx < len(j.Attempts) {
		j.Attempts[idx] = att
	} else {
		for len(j.Attempts) < idx {
			j.Attempts = append(j.Attempts, Attempt{Index: len(j.Attempts) + 1, Status: "pending", StatusText: attemptText["pending"]})
		}
		j.Attempts = append(j.Attempts, att)
	}
	j.CurrentAttempt = idx + 1
	j.UpdatedAt = now
	m.persistLocked()
}

func (m *JobManager) updateAttempt(jobID string, idx int, status, message string, names []string, taskID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok || idx < 0 || idx >= len(j.Attempts) {
		return
	}
	a := &j.Attempts[idx]
	a.Status = status
	a.StatusText = attemptText[status]
	if a.StatusText == "" {
		a.StatusText = status
	}
	a.Message = message
	a.ResolvedNames = append([]string(nil), names...)
	a.TaskID = taskID
	j.UpdatedAt = m.now()
	m.persistLocked()
}

func (m *JobManager) updateAttemptRuntime(jobID string, idx int, task XTask, names []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok || idx < 0 || idx >= len(j.Attempts) {
		return
	}
	a := &j.Attempts[idx]
	a.SpeedBPS = task.SpeedBytesPerSecond
	a.TaskID = task.ID
	if len(a.ResolvedNames) == 0 {
		a.ResolvedNames = append([]string(nil), names...)
	}
	j.UpdatedAt = m.now()
}

func (m *JobManager) endAttempt(jobID string, idx int, status, message string, names []string, speed int64, taskID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok || idx < 0 || idx >= len(j.Attempts) {
		return
	}
	a := &j.Attempts[idx]
	a.Status = status
	a.StatusText = attemptText[status]
	if a.StatusText == "" {
		a.StatusText = status
	}
	a.Message = message
	if len(names) > 0 {
		a.ResolvedNames = append([]string(nil), names...)
	}
	a.SpeedBPS = speed
	a.TaskID = taskID
	now := m.now()
	a.EndedAt = &now
	j.UpdatedAt = now
	m.persistLocked()
}

func (m *JobManager) setTempTask(jobID, taskID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j, ok := m.jobs[jobID]; ok {
		j.TempTaskID = taskID
		j.UpdatedAt = m.now()
		m.persistLocked()
	}
}

func (m *JobManager) clearTempTask(jobID, taskID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j, ok := m.jobs[jobID]; ok && (taskID == "" || j.TempTaskID == taskID) {
		j.TempTaskID = ""
	}
}

func (m *JobManager) failJob(jobID, userError, detail string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok {
		return
	}
	if j.State == stateComplete || j.State == stateCancelled {
		return
	}
	now := m.now()
	j.State = stateFailed
	j.StateText = stateText[stateFailed]
	j.Error = userError
	j.ErrorDetail = detail
	j.SpeedBPS = 0
	j.TempTaskID = ""
	j.cancel = nil
	if j.CompletedAt == nil {
		j.CompletedAt = &now
	}
	j.UpdatedAt = now
	m.persistLocked()
}

func (m *JobManager) finishCancelled(jobID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok {
		return
	}
	if j.State == stateComplete {
		return
	}
	now := m.now()
	j.State = stateCancelled
	j.StateText = stateText[stateCancelled]
	j.CancelRequested = true
	j.SpeedBPS = 0
	j.TempTaskID = ""
	j.cancel = nil
	j.UpdatedAt = now
	if j.CompletedAt == nil {
		j.CompletedAt = &now
	}
	if idx := len(j.Attempts) - 1; idx >= 0 && j.Attempts[idx].EndedAt == nil {
		j.Attempts[idx].EndedAt = &now
		j.Attempts[idx].Status = "cancelled"
		j.Attempts[idx].StatusText = "已取消"
	}
	m.persistLocked()
}

func (m *JobManager) attemptSummary(jobID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok {
		return ""
	}
	return summarizeAttempts(j.Attempts)
}

func summarizeAttempts(attempts []Attempt) string {
	if len(attempts) == 0 {
		return ""
	}
	counts := map[string]int{}
	for _, a := range attempts {
		if a.Status == "ok" || a.Status == "pending" {
			continue
		}
		counts[a.StatusText]++
	}
	parts := make([]string, 0, len(counts))
	for k, v := range counts {
		parts = append(parts, fmt.Sprintf("%s ×%d", k, v))
	}
	sort.Strings(parts)
	return fmt.Sprintf("共尝试 %d 个版本：%s", len(attempts), strings.Join(parts, "，"))
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		d = time.Millisecond
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ---------- the worker ----------

type tryResult struct {
	kind    string // committed | failed | cancelled | shutdown
	status  string
	message string
	names   []string
	speed   int64
	taskID  string
	task    XTask
}

type monitorOutcome struct {
	kind      string // complete | failed_task | cancelled | shutdown | lost | gone
	userError string
	detail    string
}

func (m *JobManager) runJob(ctx context.Context, jobID string, candidates []Candidate) {
	defer m.wg.Done()
	defer m.releaseTrial(jobID)

	cfg := m.cfg
	maxAttempts := cfg.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	for i := 0; i < len(candidates) && i < maxAttempts; i++ {
		if ctx.Err() != nil {
			m.finishIfCancelled(jobID)
			return
		}
		if m.isCancelRequested(jobID) {
			m.finishCancelled(jobID)
			return
		}
		if i > 0 {
			if !m.acquireTrial(ctx, jobID) {
				m.finishIfCancelled(jobID)
				return
			}
			if !m.prepareRetryAttempt(jobID) {
				m.finishIfCancelled(jobID)
				return
			}
		}
		cand := candidates[i]
		m.beginAttempt(jobID, i, cand)
		res := m.tryCandidate(ctx, jobID, i, cand)
		switch res.kind {
		case "committed":
			m.commitJob(jobID, i, cand, res.task)
			m.releaseTrial(jobID)
			out := m.monitorCommitted(ctx, jobID, i, res.task.ID)
			switch out.kind {
			case "complete", "cancelled", "shutdown":
				return
			case "failed_task":
				// The download started but Xunlei reported an error. Reset the
				// job to "trying" and fall through to the next candidate.
				m.markSwitching(jobID)
				continue
			default:
				m.failJob(jobID, out.userError, out.detail)
				return
			}
		case "failed":
			m.endAttempt(jobID, i, res.status, res.message, res.names, res.speed, res.taskID)
			m.clearTempTask(jobID, res.taskID)
			m.mu.Lock()
			if j, ok := m.jobs[jobID]; ok && j.CancelRequested {
				m.mu.Unlock()
				m.finishCancelled(jobID)
				return
			}
			m.mu.Unlock()
			continue
		case "cancelled":
			m.finishCancelled(jobID)
			return
		case "shutdown":
			return
		}
	}
	if ctx.Err() != nil {
		m.finishIfCancelled(jobID)
		return
	}
	if m.isCancelRequested(jobID) {
		m.finishCancelled(jobID)
		return
	}
	m.failJob(jobID, "试了几个版本都没有找到足够快的下载速度。请换个片名，或者稍后再试。", m.attemptSummary(jobID))
}

func (m *JobManager) finishIfCancelled(jobID string) {
	if m.isCancelRequested(jobID) {
		m.finishCancelled(jobID)
	}
}

func (m *JobManager) tryCandidate(ctx context.Context, jobID string, idx int, cand Candidate) tryResult {
	cfg := m.cfg
	query, _ := m.jobQuery(jobID)
	parsed := ParseQuery(query)

	// 1. Ask Xunlei to resolve the magnet before creating a task. This verifies
	// the real file names so a misleading search result cannot be downloaded.
	m.updateAttempt(jobID, idx, "resolving", "正在通过迅雷解析资源", nil, "")
	preCtx, preCancel := context.WithTimeout(ctx, cfg.PreflightTimeout)
	res, err := m.x.Resolve(preCtx, cand.Magnet)
	preCancel()
	if err != nil {
		if ctx.Err() != nil {
			return m.handleTryCancel(ctx, jobID, idx, "")
		}
		return tryResult{kind: "failed", status: "resolve_failed", message: "迅雷无法解析这个磁力链接或等待超时"}
	}
	names, _ := flattenResolution(res)
	allow, reason, _ := CheckResolvedContent(parsed, res)
	if !allow {
		return tryResult{kind: "failed", status: "rejected_mismatch", message: reason, names: names}
	}

	// 2. Resolve the default download directory and add the task.
	m.updateAttempt(jobID, idx, "creating", "正在添加到迅雷", names, "")
	dest, err := m.resolveDefaultDir(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return m.handleTryCancel(ctx, jobID, idx, "")
		}
		return tryResult{kind: "failed", status: "create_failed", message: "在迅雷里没有找到可用的下载目录", names: names}
	}
	createCtx, createCancel := context.WithTimeout(ctx, cfg.TrialTimeout)
	idemCreate := fmt.Sprintf("nb-%s-a%d-create", jobID, idx+1)
	task, err := m.x.CreateTask(createCtx, idemCreate, cand.Magnet, dest, "")
	createCancel()
	if err != nil {
		if ctx.Err() != nil {
			return m.handleTryCancel(ctx, jobID, idx, "")
		}
		slog.Warn("create task failed", "job", jobID, "attempt", idx+1, "error", err.Error())
		return tryResult{kind: "failed", status: "create_failed", message: "迅雷没能添加这个下载任务（" + friendlyXunleiError(err) + "）", names: names}
	}
	m.setTempTask(jobID, task.ID)
	m.updateAttempt(jobID, idx, "testing", "正在测试下载速度", names, task.ID)
	if task.Name == "" {
		task.Name = cand.Title
	}

	// 3. Watch speed. A candidate is accepted after two consecutive samples at
	// or above the threshold, once the grace period has elapsed.
	graceDeadline := m.now().Add(cfg.SpeedGrace)
	hardDeadline := m.now().Add(cfg.TrialTimeout)
	var slowSince time.Time
	fastSamples := 0
	pollErrors := 0
	threshold := int64(cfg.MinSpeedKBps) * 1024

	for {
		if !sleepCtx(ctx, cfg.PollInterval) {
			return m.handleTryCancel(ctx, jobID, idx, task.ID)
		}
		pollCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		t, err := m.x.Task(pollCtx, task.ID)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return m.handleTryCancel(ctx, jobID, idx, task.ID)
			}
			if errors.Is(err, errTaskNotFound) {
				m.clearTempTask(jobID, task.ID)
				return tryResult{kind: "failed", status: "task_lost", message: "迅雷里的测试任务不见了", names: names, taskID: task.ID}
			}
			pollErrors++
			if pollErrors >= 5 {
				_ = m.cleanupTask(jobID, idx, task.ID)
				m.clearTempTask(jobID, task.ID)
				return tryResult{kind: "failed", status: "poll_failed", message: "读取迅雷下载状态失败", names: names, taskID: task.ID}
			}
			continue
		}
		pollErrors = 0
		m.updateAttemptRuntime(jobID, idx, t, names)
		if t.Status == "complete" {
			return tryResult{kind: "committed", status: "ok", message: "资源较小，已经下载完成", names: names, speed: t.SpeedBytesPerSecond, taskID: task.ID, task: t}
		}
		if t.Status == "error" {
			m.cleanupAndLog(jobID, idx, task.ID, "task_error")
			m.clearTempTask(jobID, task.ID)
			return tryResult{kind: "failed", status: "task_error", message: "迅雷报告这个任务下载失败", names: names, taskID: task.ID}
		}
		now := m.now()
		if !now.Before(hardDeadline) {
			m.cleanupAndLog(jobID, idx, task.ID, "timeout")
			m.clearTempTask(jobID, task.ID)
			return tryResult{kind: "failed", status: "timeout", message: "测试时间到了，速度仍然不理想", names: names, speed: t.SpeedBytesPerSecond, taskID: task.ID}
		}
		if now.Before(graceDeadline) {
			continue
		}
		if t.SpeedBytesPerSecond >= threshold {
			fastSamples++
			if fastSamples >= 2 {
				return tryResult{kind: "committed", status: "ok", message: "速度达标", names: names, speed: t.SpeedBytesPerSecond, taskID: task.ID, task: t}
			}
			continue
		}
		fastSamples = 0
		if slowSince.IsZero() {
			slowSince = now
			continue
		}
		if now.Sub(slowSince) >= cfg.SlowWindow {
			status := "too_slow"
			msg := fmt.Sprintf("下载速度只有 %s/s，低于 %d KB/s", FormatSize(t.SpeedBytesPerSecond), cfg.MinSpeedKBps)
			if t.SpeedBytesPerSecond <= 0 {
				status = "no_speed"
				msg = "一直没有下载速度"
			}
			m.cleanupAndLog(jobID, idx, task.ID, status)
			m.clearTempTask(jobID, task.ID)
			return tryResult{kind: "failed", status: status, message: msg, names: names, speed: t.SpeedBytesPerSecond, taskID: task.ID}
		}
	}
}

func (m *JobManager) cleanupAndLog(jobID string, idx int, taskID, reason string) {
	if err := m.cleanupTask(jobID, idx, taskID); err != nil {
		slog.Warn("cleanup of failed trial task failed", "job", jobID, "reason", reason, "error", err.Error())
	}
}

func (m *JobManager) handleTryCancel(ctx context.Context, jobID string, idx int, tempTaskID string) tryResult {
	if m.isCancelRequested(jobID) {
		if tempTaskID != "" {
			if err := m.cleanupTask(jobID, idx, tempTaskID); err != nil {
				slog.Warn("cleanup after cancel failed", "job", jobID, "error", err.Error())
			}
			m.clearTempTask(jobID, tempTaskID)
		}
		return tryResult{kind: "cancelled"}
	}
	// Service shutdown, not a user cancellation. Try a best-effort cleanup; if
	// it fails the temp task id is persisted and cleaned on next startup.
	if tempTaskID != "" {
		if err := m.cleanupTask(jobID, idx, tempTaskID); err == nil {
			m.clearTempTask(jobID, tempTaskID)
		}
	}
	return tryResult{kind: "shutdown"}
}

func (m *JobManager) jobQuery(jobID string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok {
		return "", false
	}
	return j.Query, true
}

func (m *JobManager) commitJob(jobID string, idx int, c Candidate, task XTask) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok {
		return
	}
	now := m.now()
	if idx >= 0 && idx < len(j.Attempts) {
		a := &j.Attempts[idx]
		a.Status = "ok"
		a.StatusText = attemptText["ok"]
		a.TaskID = task.ID
		a.SpeedBPS = task.SpeedBytesPerSecond
		if a.EndedAt == nil {
			e := now
			a.EndedAt = &e
		}
	}
	j.State = stateDownloading
	j.StateText = stateText[stateDownloading]
	j.Candidate = jobCandidateFrom(c)
	j.TaskID = task.ID
	j.TempTaskID = ""
	j.Error = ""
	j.ErrorDetail = ""
	j.CompletedAt = nil
	applyTaskLocked(j, task)
	j.UpdatedAt = now
	m.persistLocked()
}

func applyTaskLocked(j *Job, t XTask) {
	if t.Name != "" {
		j.FileName = t.Name
	}
	if t.SizeBytes != nil && *t.SizeBytes > 0 {
		j.SizeBytes = *t.SizeBytes
	}
	if t.DownloadedBytes != nil && *t.DownloadedBytes >= 0 {
		j.DownloadedBytes = *t.DownloadedBytes
	}
	if t.Progress != nil {
		p := *t.Progress
		if p < 0 {
			p = 0
		}
		if p > 100 {
			p = 100
		}
		j.Progress = p
	}
	j.SpeedBPS = t.SpeedBytesPerSecond
	if t.Status == "complete" {
		j.Progress = 100
		if j.SizeBytes > 0 && j.DownloadedBytes == 0 {
			j.DownloadedBytes = j.SizeBytes
		}
		j.SpeedBPS = 0
	}
}

func (m *JobManager) monitorCommitted(ctx context.Context, jobID string, attemptIdx int, taskID string) monitorOutcome {
	pollErrors := 0
	iterations := 0
	for {
		if !sleepCtx(ctx, m.cfg.DownloadPollPause) {
			return m.handleMonitorCancel(jobID, attemptIdx, taskID)
		}
		if ctx.Err() != nil {
			return m.handleMonitorCancel(jobID, attemptIdx, taskID)
		}
		pollCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		t, err := m.x.Task(pollCtx, taskID)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return m.handleMonitorCancel(jobID, attemptIdx, taskID)
			}
			if errors.Is(err, errTaskNotFound) {
				return monitorOutcome{kind: "gone", userError: "迅雷里的下载任务不见了，可能被手动删除了。请重新下载一次。", detail: "task not found while monitoring"}
			}
			pollErrors++
			if pollErrors >= 20 {
				return monitorOutcome{kind: "lost", userError: "暂时连不上迅雷，无法确认下载是否还在继续。请稍后在迅雷里查看。", detail: "monitor poll failed repeatedly: " + err.Error()}
			}
			continue
		}
		pollErrors = 0
		iterations++
		m.updateCommitted(jobID, t, iterations)
		switch t.Status {
		case "complete":
			m.completeJob(jobID, t)
			return monitorOutcome{kind: "complete"}
		case "error":
			if err := m.cleanupTask(jobID, attemptIdx, taskID); err != nil {
				slog.Warn("cleanup after failed committed task failed", "job", jobID, "error", err.Error())
			}
			m.endAttempt(jobID, attemptIdx, "task_error", "下载中途出错，换下一个版本", nil, t.SpeedBytesPerSecond, taskID)
			return monitorOutcome{kind: "failed_task", detail: "xunlei reported task error: " + t.Message}
		}
	}
}

func (m *JobManager) updateCommitted(jobID string, t XTask, iterations int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok || j.State == stateComplete || j.State == stateCancelled {
		return
	}
	applyTaskLocked(j, t)
	j.UpdatedAt = m.now()
	if iterations%5 == 0 {
		m.persistLocked()
	}
}

func (m *JobManager) completeJob(jobID string, t XTask) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok || j.State == stateComplete || j.State == stateCancelled {
		return
	}
	now := m.now()
	applyTaskLocked(j, t)
	j.Progress = 100
	j.SpeedBPS = 0
	j.State = stateComplete
	j.StateText = stateText[stateComplete]
	j.CompletedAt = &now
	j.UpdatedAt = now
	j.Error = ""
	j.ErrorDetail = ""
	j.cancel = nil
	m.persistLocked()
}

func (m *JobManager) handleMonitorCancel(jobID string, attemptIdx int, taskID string) monitorOutcome {
	if !m.isCancelRequested(jobID) {
		// Service shutdown: leave the committed download running in Xunlei and
		// keep state as downloading so it can resume after restart.
		return monitorOutcome{kind: "shutdown"}
	}
	if err := m.cleanupTask(jobID, attemptIdx, taskID); err != nil {
		slog.Warn("cleanup after cancelling committed download failed", "job", jobID, "error", err.Error())
	}
	m.finishCancelled(jobID)
	return monitorOutcome{kind: "cancelled"}
}

// cleanupTask removes a task and its partial files. It uses its own short
// context so cleanup still runs after the job context is cancelled.
func (m *JobManager) cleanupTask(jobID string, attemptIdx int, taskID string) error {
	if taskID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	key := fmt.Sprintf("nb-%s-a%d-delete", jobID, attemptIdx+1)
	return m.x.DeleteTaskFiles(ctx, key, taskID)
}

func friendlyXunleiError(err error) string {
	var ue *UgreenError
	if errors.As(err, &ue) {
		return "NAS 上的迅雷返回异常"
	}
	var xe *XunleiError
	if errors.As(err, &xe) {
		switch xe.Status {
		case 400, 404:
			return "迅雷不接受这个任务"
		case 502, 503, 504:
			return "迅雷服务暂时不可用"
		case 401:
			return "内部服务认证失败"
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "等待迅雷响应超时"
	}
	return "连接迅雷失败"
}

// resolveDefaultDir returns the Xunlei setting or auto-detects the first
// writable root directory (the same place the Xunlei web UI treats as default).
func (m *JobManager) resolveDefaultDir(ctx context.Context) (string, error) {
	if d := strings.TrimSpace(m.cfg.DefaultDir); d != "" {
		return d, nil
	}
	m.dirMu.Lock()
	if m.cachedDir != "" && m.now().Before(m.dirExpires) {
		d := m.cachedDir
		m.dirMu.Unlock()
		return d, nil
	}
	m.dirMu.Unlock()

	dctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	dirs, _, err := m.x.Directories(dctx, "")
	if err != nil {
		return "", err
	}
	chosen := ""
	preferred := []string{"下载", "迅雷下载", "downloads", "download", "Download", "Downloads", "Xunlei"}
	for _, want := range preferred {
		for _, d := range dirs {
			if d.Writable && (d.Name == want || d.DisplayPath == "/"+want) {
				chosen = directoryPath(d)
				break
			}
		}
		if chosen != "" {
			break
		}
	}
	if chosen == "" {
		for _, d := range dirs {
			if d.Writable {
				chosen = directoryPath(d)
				break
			}
		}
	}
	if chosen == "" && len(dirs) > 0 {
		chosen = directoryPath(dirs[0])
	}
	if chosen == "" {
		return "", errors.New("no writable directory found in Xunlei")
	}
	m.dirMu.Lock()
	m.cachedDir = chosen
	m.dirExpires = m.now().Add(5 * time.Minute)
	m.dirMu.Unlock()
	return chosen, nil
}

func directoryPath(d XDirectory) string {
	if d.DisplayPath != "" {
		return d.DisplayPath
	}
	if d.Path != "" {
		if strings.HasPrefix(d.Path, "/") {
			return d.Path
		}
		return "/" + d.Path
	}
	return "/" + d.Name
}
