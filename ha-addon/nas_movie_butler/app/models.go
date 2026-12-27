package main

import (
	"time"
)

// Candidate is one magnet result found by a source.
type Candidate struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	SizeBytes   int64    `json:"size_bytes,omitempty"`
	Source      string   `json:"source"`
	SourceLabel string   `json:"source_label"`
	Category    string   `json:"category,omitempty"`
	Seeders     int      `json:"seeders,omitempty"`
	Published   string   `json:"published,omitempty"`
	Quality     []string `json:"quality,omitempty"`
	Match       float64  `json:"match"`
	Score       float64  `json:"score"`
	MatchLabel  string   `json:"match_label"`
	Accurate    bool     `json:"accurate"`
	AlsoOn      []string `json:"also_on,omitempty"`
	Magnet      string   `json:"-"`
	DetailURL   string   `json:"-"`
	sourceRank  int
}

// SourceStatus reports how one search source behaved for a query.
type SourceStatus struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	OK      bool   `json:"ok"`
	Count   int    `json:"count"`
	Error   string `json:"error,omitempty"`
	Blocked bool   `json:"blocked,omitempty"`
}

// SearchResponse is returned to the browser.
type SearchResponse struct {
	SearchID    string         `json:"search_id"`
	Query       string         `json:"query"`
	Candidates  []Candidate    `json:"candidates"`
	Recommended []string       `json:"recommended"`
	Sources     []SourceStatus `json:"sources"`
	Notice      string         `json:"notice,omitempty"`
	ElapsedMS   int64          `json:"elapsed_ms"`
}

// JobCandidate is the safe subset of a candidate stored on a job.
type JobCandidate struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Source      string   `json:"source"`
	SourceLabel string   `json:"source_label"`
	SizeBytes   int64    `json:"size_bytes,omitempty"`
	Quality     []string `json:"quality,omitempty"`
}

func jobCandidateFrom(c Candidate) *JobCandidate {
	return &JobCandidate{
		ID:          c.ID,
		Title:       c.Title,
		Source:      c.Source,
		SourceLabel: c.SourceLabel,
		SizeBytes:   c.SizeBytes,
		Quality:     append([]string(nil), c.Quality...),
	}
}

// Attempt records one candidate trial inside a job.
type Attempt struct {
	Index         int        `json:"index"`
	Source        string     `json:"source"`
	SourceLabel   string     `json:"source_label"`
	Title         string     `json:"title"`
	SizeBytes     int64      `json:"size_bytes,omitempty"`
	Status        string     `json:"status"`
	StatusText    string     `json:"status_text"`
	Message       string     `json:"message,omitempty"`
	SpeedBPS      int64      `json:"speed_bytes_per_second,omitempty"`
	ResolvedNames []string   `json:"resolved_names,omitempty"`
	TaskID        string     `json:"task_id,omitempty"`
	StartedAt     time.Time  `json:"started_at"`
	EndedAt       *time.Time `json:"ended_at,omitempty"`
}

// Job is a download request that keeps trying candidates until one works.
type Job struct {
	ID              string        `json:"id"`
	Query           string        `json:"query"`
	State           string        `json:"state"`
	StateText       string        `json:"state_text"`
	Attempts        []Attempt     `json:"attempts"`
	AttemptTotal    int           `json:"attempt_total"`
	CurrentAttempt  int           `json:"current_attempt"`
	Candidate       *JobCandidate `json:"candidate,omitempty"`
	TempTaskID      string        `json:"temp_task_id,omitempty"`
	TaskID          string        `json:"task_id,omitempty"`
	FileName        string        `json:"file_name,omitempty"`
	Progress        float64       `json:"progress"`
	DownloadedBytes int64         `json:"downloaded_bytes"`
	SizeBytes       int64         `json:"size_bytes"`
	SpeedBPS        int64         `json:"speed_bytes_per_second"`
	Error           string        `json:"error,omitempty"`
	ErrorDetail     string        `json:"error_detail,omitempty"`
	CreatedAt       time.Time     `json:"created_at"`
	UpdatedAt       time.Time     `json:"updated_at"`
	CompletedAt     *time.Time    `json:"completed_at,omitempty"`
	CancelRequested bool          `json:"cancel_requested,omitempty"`

	cancel func()
}

func (j *Job) clone() Job {
	cp := *j
	cp.Attempts = append([]Attempt(nil), j.Attempts...)
	for i := range cp.Attempts {
		cp.Attempts[i].ResolvedNames = append([]string(nil), j.Attempts[i].ResolvedNames...)
	}
	if j.Candidate != nil {
		c := *j.Candidate
		c.Quality = append([]string(nil), j.Candidate.Quality...)
		cp.Candidate = &c
	}
	if j.CompletedAt != nil {
		t := *j.CompletedAt
		cp.CompletedAt = &t
	}
	cp.cancel = nil
	return cp
}

// Device is the Xunlei connection/login status.
type Device struct {
	ID       string `json:"id"`
	Version  string `json:"version"`
	Online   bool   `json:"online"`
	LoggedIn bool   `json:"logged_in"`
}

// XTask is a task returned by xunlei-api.
type XTask struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	Phase               string   `json:"phase"`
	Status              string   `json:"status"`
	Message             string   `json:"message,omitempty"`
	URL                 string   `json:"url,omitempty"`
	SizeBytes           *int64   `json:"size_bytes"`
	DownloadedBytes     *int64   `json:"downloaded_bytes"`
	Progress            *float64 `json:"progress"`
	SpeedBytesPerSecond int64    `json:"speed_bytes_per_second"`
}

// XResource is a node in a resolved torrent file tree.
type XResource struct {
	ID        string      `json:"id,omitempty"`
	Name      string      `json:"name"`
	FileIndex *int        `json:"file_index"`
	SizeBytes *int64      `json:"size_bytes"`
	FileCount int         `json:"file_count"`
	Resources []XResource `json:"resources,omitempty"`
}

// XResolution is the result of resolving a magnet before downloading.
type XResolution struct {
	ID        string      `json:"id"`
	URL       string      `json:"url"`
	Resources []XResource `json:"resources"`
	Complete  bool        `json:"complete"`
}

// XDirectory is a directory shown in Xunlei.
type XDirectory struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Path        string `json:"path"`
	DisplayPath string `json:"display_path,omitempty"`
	Writable    bool   `json:"writable"`
}

// XOperation is the xunlei-api wrapper around a mutating call.
type XOperation struct {
	ID      string `json:"id"`
	TaskID  string `json:"task_id,omitempty"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	Result  any    `json:"result,omitempty"`
}

// API status response.
type AppStatus struct {
	OK            bool         `json:"ok"`
	Xunlei        DeviceStatus `json:"xunlei"`
	AdminPort     int          `json:"admin_port"`
	AdminURL      string       `json:"admin_url,omitempty"`
	DefaultDir    string       `json:"default_dir,omitempty"`
	MinSpeedKBps  int          `json:"min_speed_kbps"`
	SpeedGraceSec int          `json:"speed_grace_seconds"`
	MaxAttempts   int          `json:"max_attempts"`
	ActiveJobs    int          `json:"active_jobs"`
	Version       string       `json:"version"`
}

type DeviceStatus struct {
	Connected bool   `json:"connected"`
	LoggedIn  bool   `json:"logged_in"`
	Online    bool   `json:"online"`
	Version   string `json:"version,omitempty"`
	Error     string `json:"error,omitempty"`
}
