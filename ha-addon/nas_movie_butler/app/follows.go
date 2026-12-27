package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// The follow list is strictly manual: adding a series, searching for new
// episodes and starting a download each require an explicit user click.
// There is no timer, no background scheduler and no automatic download.

const (
	followStatusNew         = "new"
	followStatusSearching   = "searching"
	followStatusFound       = "found"
	followStatusNoEpisodes  = "no_episodes"
	followStatusSourceError = "source_error"
)

const (
	epStateQueued     = "queued"
	epStateDownloaded = "downloaded"
	epStateFailed     = "failed"
	epStateSkipped    = "skipped"
)

const maxFollowHistory = 60

// EpisodeState remembers what happened to an episode that the user chose to
// download from the follow list.
type EpisodeState struct {
	Status    string    `json:"status"`
	JobID     string    `json:"job_id,omitempty"`
	Title     string    `json:"title,omitempty"`
	Label     string    `json:"label,omitempty"`
	Order     int       `json:"order,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Follow is one series saved in the manual follow list.
type Follow struct {
	ID           string                  `json:"id"`
	Name         string                  `json:"name"`
	CreatedAt    time.Time               `json:"created_at"`
	UpdatedAt    time.Time               `json:"updated_at"`
	LastSearchAt *time.Time              `json:"last_search_at,omitempty"`
	LastStatus   string                  `json:"last_status"`
	LastMessage  string                  `json:"last_message"`
	Known        map[string]EpisodeState `json:"known"`

	// Available holds the episodes found by the user's most recent manual
	// search. It is memory-only so a restart never downloads anything by
	// itself; the user simply clicks "查找新集" again.
	Available []FollowTarget `json:"-"`
	searching bool           `json:"-"`
}

// FollowEpisodeView is one episode row shown in the follow list.
type FollowEpisodeView struct {
	Key        string   `json:"key"`
	Label      string   `json:"label"`
	Title      string   `json:"title"`
	SizeBytes  int64    `json:"size_bytes,omitempty"`
	Quality    []string `json:"quality,omitempty"`
	State      string   `json:"state"` // available | queued | downloaded | failed | skipped
	StateLabel string   `json:"state_label"`
	JobID      string   `json:"job_id,omitempty"`
}

// FollowView is the browser-facing representation of a follow.
type FollowView struct {
	ID                string              `json:"id"`
	Name              string              `json:"name"`
	CreatedAt         time.Time           `json:"created_at"`
	LastSearchAt      *time.Time          `json:"last_search_at,omitempty"`
	LastStatus        string              `json:"last_status"`
	LastMessage       string              `json:"last_message"`
	DownloadedCount   int                 `json:"downloaded_count"`
	DownloadingCount  int                 `json:"downloading_count"`
	AvailableCount    int                 `json:"available_count"`
	Episodes          []FollowEpisodeView `json:"episodes"`
	History           []FollowEpisodeView `json:"history"`
	ActiveJobID       string              `json:"active_job_id,omitempty"`
	ActiveLabel       string              `json:"active_label,omitempty"`
	ActiveJobState    string              `json:"active_job_state,omitempty"`
	ActiveJobProgress float64             `json:"active_job_progress,omitempty"`
	HasSearched       bool                `json:"has_searched"`
}

// FollowManager stores the manual follow list. It never runs in the
// background.
type FollowManager struct {
	search *SearchEngine
	jobs   *JobManager
	x      XunleiBackend

	mu        sync.Mutex
	follows   map[string]*Follow
	order     []string
	statePath string
	now       func() time.Time
}

func NewFollowManager(cfg Config, x XunleiBackend, search *SearchEngine, jobs *JobManager, dataDir string) *FollowManager {
	m := &FollowManager{
		search: search, jobs: jobs, x: x, follows: map[string]*Follow{},
		statePath: filepath.Join(dataDir, "follows.json"), now: time.Now,
	}
	m.load()
	return m
}

// Shutdown is a no-op kept for callers that shut down all managers. There is
// no background worker to stop.
func (m *FollowManager) Shutdown(ctx context.Context) {
	m.mu.Lock()
	m.persistLocked()
	m.mu.Unlock()
}

func (m *FollowManager) load() {
	raw, err := os.ReadFile(m.statePath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("cannot read follows state", "error", err.Error())
		}
		return
	}
	var file struct {
		Follows []Follow `json:"follows"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		slog.Warn("follows state is corrupt; starting with an empty follow list", "error", err.Error())
		return
	}
	for i := range file.Follows {
		f := file.Follows[i]
		if f.ID == "" || strings.TrimSpace(f.Name) == "" || IsAdultText(f.Name) {
			continue
		}
		if f.Known == nil {
			f.Known = map[string]EpisodeState{}
		}
		// Drop obsolete statuses from older versions of the app.
		for k, st := range f.Known {
			if st.Status != epStateQueued && st.Status != epStateDownloaded && st.Status != epStateFailed && st.Status != epStateSkipped {
				delete(f.Known, k)
			}
		}
		f.Available = nil
		f.searching = false
		// Found episodes are intentionally not persisted. After a restart the
		// user has to click "查找新集" again; never make it look as if the old
		// search results are still available.
		if f.LastSearchAt != nil || (f.LastStatus != "" && f.LastStatus != followStatusNew) {
			f.LastStatus = followStatusNew
			f.LastMessage = "服务重启后需要再点一次“查找新集”。"
		}
		if f.LastStatus == "" {
			f.LastStatus = followStatusNew
			f.LastMessage = "已加入清单。点“查找新集”才会去片源网站搜索。"
		}
		cp := f
		m.follows[f.ID] = &cp
		m.order = append(m.order, f.ID)
	}
	sort.SliceStable(m.order, func(i, j int) bool {
		return m.follows[m.order[i]].CreatedAt.After(m.follows[m.order[j]].CreatedAt)
	})
}

func (m *FollowManager) persistLocked() {
	out := struct {
		Follows []Follow `json:"follows"`
	}{Follows: make([]Follow, 0, len(m.order))}
	for _, id := range m.order {
		f := m.follows[id]
		if f == nil {
			continue
		}
		cp := *f
		cp.Available = nil
		cp.searching = false
		cp.Known = make(map[string]EpisodeState, len(f.Known))
		for k, v := range f.Known {
			cp.Known[k] = v
		}
		out.Follows = append(out.Follows, cp)
	}
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		slog.Error("cannot encode follows state", "error", err.Error())
		return
	}
	if err := os.MkdirAll(filepath.Dir(m.statePath), 0o700); err != nil {
		slog.Error("cannot create follows directory", "error", err.Error())
		return
	}
	tmp := m.statePath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		slog.Error("cannot write follows state", "error", err.Error())
		return
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		slog.Error("cannot write follows state", "error", err.Error())
		return
	}
	_ = f.Sync()
	_ = f.Close()
	if err := os.Rename(tmp, m.statePath); err != nil {
		slog.Error("cannot replace follows state", "error", err.Error())
	}
}

// reconcileLocked updates queued episodes from their jobs. It only reads job
// state; it never creates, retries or queues downloads.
func (m *FollowManager) reconcileLocked(f *Follow) {
	now := m.now()
	for key, st := range f.Known {
		if st.Status != epStateQueued {
			continue
		}
		job, ok := m.jobs.GetJob(st.JobID)
		if !ok {
			st.Status = epStateFailed
			st.JobID = ""
			st.UpdatedAt = now
			f.Known[key] = st
			continue
		}
		switch job.State {
		case stateComplete:
			st.Status = epStateDownloaded
			st.JobID = ""
			st.UpdatedAt = now
			if job.FileName != "" {
				st.Title = job.FileName
			}
			f.Known[key] = st
			f.LastMessage = st.Label + " 已下载完成。"
		case stateFailed:
			st.Status = epStateFailed
			st.JobID = ""
			st.UpdatedAt = now
			f.Known[key] = st
			f.LastMessage = st.Label + " 没下载成功，需要的话可以再点“重新下载”。"
		case stateCancelled:
			st.Status = epStateSkipped
			st.JobID = ""
			st.UpdatedAt = now
			f.Known[key] = st
			f.LastMessage = st.Label + " 的下载已取消。"
		}
	}
}

func episodeStateLabel(state string) string {
	switch state {
	case epStateQueued:
		return "下载中"
	case epStateDownloaded:
		return "已下载"
	case epStateFailed:
		return "上次没成功"
	case epStateSkipped:
		return "已取消"
	case "available":
		return "可下载"
	default:
		return state
	}
}

func (m *FollowManager) viewLocked(f *Follow) FollowView {
	v := FollowView{
		ID: f.ID, Name: f.Name, CreatedAt: f.CreatedAt, LastSearchAt: f.LastSearchAt,
		LastStatus: f.LastStatus, LastMessage: f.LastMessage,
		HasSearched: f.LastSearchAt != nil,
		Episodes:    []FollowEpisodeView{}, History: []FollowEpisodeView{},
	}
	activeSet := false
	for _, st := range f.Known {
		switch st.Status {
		case epStateDownloaded:
			v.DownloadedCount++
		case epStateQueued:
			v.DownloadingCount++
			if job, ok := m.jobs.GetJob(st.JobID); ok {
				if !activeSet {
					activeSet = true
					v.ActiveJobID, v.ActiveLabel, v.ActiveJobState, v.ActiveJobProgress = job.ID, st.Label, job.State, job.Progress
				}
			}
		}
	}
	// Episodes found by the latest manual search, with their current state.
	for _, t := range f.Available {
		state := "available"
		jobID := ""
		if st, ok := f.Known[t.Key]; ok {
			state = st.Status
			if st.Status == epStateQueued {
				jobID = st.JobID
			}
		}
		if state == "available" {
			v.AvailableCount++
		}
		size := int64(0)
		var quality []string
		if len(t.Candidates) > 0 {
			c := t.Candidates[0]
			size = c.SizeBytes
			quality = append([]string(nil), c.Quality...)
			if len(quality) == 0 {
				quality = QualityTags(c.Title, c.SizeBytes)
			}
		}
		v.Episodes = append(v.Episodes, FollowEpisodeView{
			Key: t.Key, Label: t.Label, Title: t.Title, SizeBytes: size, Quality: quality,
			State: state, StateLabel: episodeStateLabel(state), JobID: jobID,
		})
	}
	// A compact record of everything the user has downloaded or tried before.
	for key, st := range f.Known {
		title := st.Title
		if title == "" {
			if t := findTargetByKey(f.Available, key); t != nil {
				title = t.Title
			}
		}
		v.History = append(v.History, FollowEpisodeView{
			Key: key, Label: st.Label, Title: title, State: st.Status, StateLabel: episodeStateLabel(st.Status),
		})
	}
	sort.SliceStable(v.History, func(i, j int) bool {
		ki := f.Known[v.History[i].Key]
		kj := f.Known[v.History[j].Key]
		if ki.Order != kj.Order {
			return ki.Order < kj.Order
		}
		return v.History[i].Key < v.History[j].Key
	})
	return v
}

func findTargetByKey(targets []FollowTarget, key string) *FollowTarget {
	for i := range targets {
		if targets[i].Key == key {
			return &targets[i]
		}
	}
	return nil
}

// AddFollow saves a series to the follow list. It performs no network request
// and starts no download.
func (m *FollowManager) AddFollow(rawName string) (FollowView, error) {
	name, err := normalizeQuery(rawName)
	if err != nil {
		return FollowView{}, err
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, f := range m.follows {
		if strings.EqualFold(f.Name, name) {
			return m.viewLocked(f), &SelectionError{Code: "follow_exists", Message: "已经在追剧清单里了，直接在清单里点“查找新集”就行。", Status: 409}
		}
	}
	for len(m.order) >= maxFollowHistory {
		removed := false
		for i := len(m.order) - 1; i >= 0; i-- {
			id := m.order[i]
			if m.follows[id] != nil {
				delete(m.follows, id)
				m.order = append(m.order[:i], m.order[i+1:]...)
				removed = true
				break
			}
		}
		if !removed {
			break
		}
	}
	f := &Follow{
		ID: newRandomID(8), Name: name, CreatedAt: now, UpdatedAt: now,
		LastStatus: followStatusNew, LastMessage: "已加入清单。点“查找新集”才会去片源网站搜索。", Known: map[string]EpisodeState{},
	}
	m.follows[f.ID] = f
	m.order = append([]string{f.ID}, m.order...)
	m.persistLocked()
	return m.viewLocked(f), nil
}

// ListFollows returns all saved series. It only reconciles finished jobs.
func (m *FollowManager) ListFollows() []FollowView {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]FollowView, 0, len(m.order))
	changed := false
	for _, id := range m.order {
		f := m.follows[id]
		if f == nil {
			continue
		}
		before := len(f.Known)
		states := make([]string, 0, len(f.Known))
		for _, st := range f.Known {
			states = append(states, st.Status)
		}
		m.reconcileLocked(f)
		after := make([]string, 0, len(f.Known))
		for _, st := range f.Known {
			after = append(after, st.Status)
		}
		if before != len(f.Known) || strings.Join(states, ",") != strings.Join(after, ",") {
			changed = true
		}
		out = append(out, m.viewLocked(f))
	}
	if changed {
		m.persistLocked()
	}
	return out
}

// SearchFollow performs the manual "查找新集" action: it searches the web
// once, stores the episodes it found, and does NOT download anything.
func (m *FollowManager) SearchFollow(ctx context.Context, id string) (FollowView, error) {
	m.mu.Lock()
	f := m.follows[id]
	if f == nil {
		m.mu.Unlock()
		return FollowView{}, &SelectionError{Code: "follow_not_found", Message: "找不到这个追剧任务", Status: 404}
	}
	if f.searching {
		m.mu.Unlock()
		return FollowView{}, &SelectionError{Code: "follow_searching", Message: "正在查找新集，请稍等几秒。", Status: 409}
	}
	f.searching = true
	name := f.Name
	m.mu.Unlock()

	sctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	normalized, cands, notice, err := m.search.SearchForFollow(sctx, name)
	cancel()

	m.mu.Lock()
	defer m.mu.Unlock()
	f = m.follows[id]
	if f == nil {
		return FollowView{}, &SelectionError{Code: "follow_not_found", Message: "这个追剧任务已经被删除了", Status: 404}
	}
	f.searching = false
	now := m.now()
	f.LastSearchAt = &now
	f.UpdatedAt = now
	if err != nil {
		f.LastStatus = followStatusSourceError
		f.LastMessage = "搜索没有成功，请稍后再点一次“查找新集”。"
		f.Available = nil
		m.persistLocked()
		return m.viewLocked(f), nil
	}
	if len(cands) == 0 {
		f.Available = nil
		if strings.Contains(notice, "都连不上") {
			f.LastStatus = followStatusSourceError
			f.LastMessage = "片源网站暂时连不上，请稍后再点一次“查找新集”。"
		} else {
			f.LastStatus = followStatusNoEpisodes
			f.LastMessage = "片源网站没有搜到相关结果，可以换个剧名再试。"
		}
		m.persistLocked()
		return m.viewLocked(f), nil
	}
	targets := BuildFollowTargets(normalized, cands)
	f.Available = targets
	if len(targets) == 0 {
		f.LastStatus = followStatusNoEpisodes
		f.LastMessage = "搜到了结果，但没识别出带集数的剧集，可以试试用“剧名 + 第几季”搜索。"
	} else {
		f.LastStatus = followStatusFound
		f.LastMessage = "找到 " + itoa(len(targets)) + " 个剧集。需要哪一集，就点哪一集的“下载”。"
	}
	m.persistLocked()
	return m.viewLocked(f), nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// DownloadEpisode starts one episode that the user explicitly clicked in the
// list of episodes found by the last manual search.
func (m *FollowManager) DownloadEpisode(ctx context.Context, followID, key string) (Job, FollowView, error) {
	m.mu.Lock()
	f := m.follows[followID]
	if f == nil {
		m.mu.Unlock()
		return Job{}, FollowView{}, &SelectionError{Code: "follow_not_found", Message: "找不到这个追剧任务", Status: 404}
	}
	m.reconcileLocked(f)
	target := findTargetByKey(f.Available, key)
	if target == nil {
		m.mu.Unlock()
		return Job{}, FollowView{}, &SelectionError{Code: "episode_not_found", Message: "请先点“查找新集”，再选择要下载的集数。", Status: 409}
	}
	if st, ok := f.Known[key]; ok {
		if st.Status == epStateQueued {
			m.mu.Unlock()
			return Job{}, FollowView{}, &SelectionError{Code: "episode_downloading", Message: "这一集正在下载中。", Status: 409}
		}
		if st.Status == epStateDownloaded {
			m.mu.Unlock()
			return Job{}, FollowView{}, &SelectionError{Code: "episode_downloaded", Message: "这一集已经下载过了。", Status: 409}
		}
	}
	targetCopy := *target
	targetCopy.Candidates = append([]Candidate(nil), target.Candidates...)
	targetCopy.Recommended = append([]string(nil), target.Recommended...)
	name := f.Name
	m.mu.Unlock()

	if len(targetCopy.Recommended) == 0 {
		return Job{}, FollowView{}, &SelectionError{Code: "episode_unavailable", Message: "这一集没有可用的下载链接，请重新查找。", Status: 409}
	}
	sid := m.search.StoreCandidates(name, targetCopy.Candidates, targetCopy.Recommended)
	job, err := m.jobs.CreateJob(sid, targetCopy.Recommended[0], false)
	if err != nil {
		return Job{}, FollowView{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	f = m.follows[followID]
	if f == nil {
		go func() { _, _ = m.jobs.CancelJob(job.ID) }()
		return job, FollowView{}, nil
	}
	now := m.now()
	f.Known[targetCopy.Key] = EpisodeState{
		Status: epStateQueued, JobID: job.ID, Title: targetCopy.Title, Label: targetCopy.Label,
		Order: targetCopy.Order, UpdatedAt: now,
	}
	f.LastMessage = "正在下载 " + targetCopy.Label + "。"
	f.UpdatedAt = now
	m.persistLocked()
	return job, m.viewLocked(f), nil
}

// RemoveFollow deletes a series from the list and cancels only the downloads
// that the user had started from this list.
func (m *FollowManager) RemoveFollow(id string) error {
	m.mu.Lock()
	f := m.follows[id]
	if f == nil {
		m.mu.Unlock()
		return &SelectionError{Code: "follow_not_found", Message: "找不到这个追剧任务", Status: 404}
	}
	m.reconcileLocked(f)
	jobIDs := []string{}
	for _, st := range f.Known {
		if st.Status == epStateQueued && st.JobID != "" {
			jobIDs = append(jobIDs, st.JobID)
		}
	}
	delete(m.follows, id)
	for i, x := range m.order {
		if x == id {
			m.order = append(m.order[:i], m.order[i+1:]...)
			break
		}
	}
	m.persistLocked()
	m.mu.Unlock()
	for _, jid := range jobIDs {
		if _, err := m.jobs.CancelJob(jid); err != nil {
			var se *SelectionError
			if !errors.As(err, &se) || se.Code != "job_finished" {
				slog.Warn("cancel follow episode job failed", "follow", id, "error", err.Error())
			}
		}
	}
	return nil
}
