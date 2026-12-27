package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------- a small fake of the xunlei-api sidecar ----------

type fakeBehavior struct {
	names             []string
	resolveFail       bool
	resolveDelay      time.Duration
	taskName          string
	sizeBytes         int64
	speedSamples      []int64 // bytes per second, indexed by task poll; last repeats
	completeAfterPoll int
	errorAfterPoll    int
}

type fakeTask struct {
	id        string
	hash      string
	magnet    string
	dest      string
	name      string
	polls     int
	deleted   bool
	completed bool
	errored   bool
}

type fakeXunlei struct {
	t        *testing.T
	mu       sync.Mutex
	nextID   int
	tasks    map[string]*fakeTask
	byHash   map[string]string
	byKey    map[string]string
	beh      map[string]fakeBehavior
	created  []fakeTask
	deleted  []string
	keys     []string
	loggedIn bool
	srv      *httptest.Server
}

func newFakeXunlei(t *testing.T) *fakeXunlei {
	fx := &fakeXunlei{t: t, tasks: map[string]*fakeTask{}, byHash: map[string]string{}, byKey: map[string]string{}, beh: map[string]fakeBehavior{}, loggedIn: true}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/device", fx.handleDevice)
	mux.HandleFunc("GET /v1/directories", fx.handleDirectories)
	mux.HandleFunc("POST /v1/resources/resolve", fx.handleResolve)
	mux.HandleFunc("POST /v1/tasks", fx.handleCreateTask)
	mux.HandleFunc("GET /v1/tasks/{id}", fx.handleGetTask)
	mux.HandleFunc("DELETE /v1/tasks/{id}", fx.handleDeleteTask)
	fx.srv = httptest.NewServer(mux)
	t.Cleanup(fx.srv.Close)
	return fx
}

func (fx *fakeXunlei) client() *XunleiClient {
	return NewXunleiClient(fx.srv.URL, "test-key", 2*time.Second)
}

func (fx *fakeXunlei) set(hash string, b fakeBehavior) {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	fx.beh[hash] = b
}

func (fx *fakeXunlei) handleDevice(w http.ResponseWriter, r *http.Request) {
	fx.mu.Lock()
	loggedIn := fx.loggedIn
	fx.mu.Unlock()
	writeJSON(w, 200, Device{ID: "dev1", Version: "3.21.0", Online: loggedIn, LoggedIn: loggedIn})
}

func (fx *fakeXunlei) setLoggedIn(v bool) {
	fx.mu.Lock()
	fx.loggedIn = v
	fx.mu.Unlock()
}

func (fx *fakeXunlei) handleDirectories(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"directories": []XDirectory{{ID: "dir-root", Name: "下载", Path: "/downloads", DisplayPath: "/下载", Writable: true}},
	})
}

func hashFromMagnet(raw string) string {
	_, h, _, _, ok := parseMagnet(raw)
	if !ok {
		return ""
	}
	return h
}

func (fx *fakeXunlei) handleResolve(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL string `json:"url"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	hash := hashFromMagnet(body.URL)
	fx.mu.Lock()
	b, ok := fx.beh[hash]
	fx.mu.Unlock()
	if !ok {
		writeJSON(w, 502, map[string]any{"error": map[string]string{"code": "upstream", "message": "unknown magnet"}})
		return
	}
	if b.resolveDelay > 0 {
		select {
		case <-time.After(b.resolveDelay):
		case <-r.Context().Done():
			return
		}
	}
	if b.resolveFail {
		writeJSON(w, 502, map[string]any{"error": map[string]string{"code": "upstream", "message": "resolve failed"}})
		return
	}
	res := XResolution{ID: "res-" + hash[:6], URL: body.URL, Complete: true}
	for i, name := range b.names {
		sz := b.sizeBytes
		if sz == 0 {
			sz = 2 * 1024 * 1024 * 1024
		}
		idx := i
		res.Resources = append(res.Resources, XResource{Name: name, FileIndex: &idx, SizeBytes: &sz, FileCount: 1})
	}
	writeJSON(w, 200, res)
}

func (fx *fakeXunlei) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL             string `json:"url"`
		DestinationPath string `json:"destination_path"`
		Name            string `json:"name"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	key := r.Header.Get("Idempotency-Key")
	if key == "" || r.Header.Get("Authorization") != "Bearer test-key" {
		writeJSON(w, 400, map[string]any{"error": map[string]string{"code": "bad_request", "message": "missing key or auth"}})
		return
	}
	hash := hashFromMagnet(body.URL)
	fx.mu.Lock()
	defer fx.mu.Unlock()
	if b, ok := fx.beh[hash]; !ok || b.resolveFail {
		writeJSON(w, 502, map[string]any{"error": map[string]string{"code": "upstream", "message": "resolve failed"}})
		return
	}
	if id, ok := fx.byKey[key]; ok {
		// Simulate an idempotent replay (same key) by returning the same task.
		t := fx.tasks[id]
		writeJSON(w, 201, map[string]any{"operation": map[string]any{"status": "accepted", "task_id": t.id, "result": fx.snapshotLocked(t, false)}})
		return
	}
	fx.nextID++
	id := fmt.Sprintf("task-%d", fx.nextID)
	b := fx.beh[hash]
	name := b.taskName
	if name == "" {
		name = hash
	}
	t := &fakeTask{id: id, hash: hash, magnet: body.URL, dest: body.DestinationPath, name: name}
	fx.tasks[id] = t
	fx.byHash[hash] = id
	fx.byKey[key] = id
	fx.created = append(fx.created, *t)
	fx.keys = append(fx.keys, key)
	writeJSON(w, 201, map[string]any{"operation": map[string]any{"status": "accepted", "task_id": id, "result": fx.snapshotLocked(t, false)}})
}

func (fx *fakeXunlei) snapshotLocked(t *fakeTask, countPoll bool) XTask {
	b := fx.beh[t.hash]
	if countPoll {
		t.polls++
	}
	speed := int64(0)
	if len(b.speedSamples) > 0 {
		idx := t.polls - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(b.speedSamples) {
			idx = len(b.speedSamples) - 1
		}
		speed = b.speedSamples[idx]
	}
	size := b.sizeBytes
	if size == 0 {
		size = 2 * 1024 * 1024 * 1024
	}
	completed := false
	if b.completeAfterPoll > 0 && t.polls >= b.completeAfterPoll {
		completed = true
	}
	errored := false
	if b.errorAfterPoll > 0 && t.polls >= b.errorAfterPoll && !completed {
		errored = true
	}
	t.completed = completed
	t.errored = errored
	if completed {
		done := size
		prog := 100.0
		return XTask{ID: t.id, Name: t.name, Status: "complete", Phase: "PHASE_TYPE_COMPLETE", SizeBytes: &size, DownloadedBytes: &done, Progress: &prog, SpeedBytesPerSecond: 0}
	}
	if errored {
		prog := 10.0
		done := size / 10
		return XTask{ID: t.id, Name: t.name, Status: "error", Phase: "PHASE_TYPE_ERROR", Message: "disk full", SizeBytes: &size, DownloadedBytes: &done, Progress: &prog, SpeedBytesPerSecond: 0}
	}
	prog := float64(5 + t.polls*3)
	if prog > 95 {
		prog = 95
	}
	done := int64(float64(size) * prog / 100)
	return XTask{ID: t.id, Name: t.name, Status: "running", Phase: "PHASE_TYPE_RUNNING", SizeBytes: &size, DownloadedBytes: &done, Progress: &prog, SpeedBytesPerSecond: speed}
}

func (fx *fakeXunlei) handleGetTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	fx.mu.Lock()
	defer fx.mu.Unlock()
	t, ok := fx.tasks[id]
	if !ok || t.deleted {
		writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "not_found", "message": "task not found"}})
		return
	}
	writeJSON(w, 200, fx.snapshotLocked(t, true))
}

func (fx *fakeXunlei) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	fx.mu.Lock()
	defer fx.mu.Unlock()
	t, ok := fx.tasks[id]
	if !ok || t.deleted {
		writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "not_found", "message": "task not found"}})
		return
	}
	if r.URL.Query().Get("delete_files") != "true" {
		fx.t.Errorf("DELETE task without delete_files=true: %s", r.URL.String())
	}
	if r.Header.Get("Idempotency-Key") == "" {
		fx.t.Errorf("DELETE task without idempotency key")
	}
	t.deleted = true
	fx.deleted = append(fx.deleted, id)
	writeJSON(w, 202, map[string]any{"operation": map[string]any{"id": "op-" + id, "task_id": id, "status": "accepted"}})
}

func (fx *fakeXunlei) taskByHash(hash string) *fakeTask {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	if id, ok := fx.byHash[hash]; ok {
		t := *fx.tasks[id]
		return &t
	}
	return nil
}

func (fx *fakeXunlei) createdHashes() []string {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	out := make([]string, 0, len(fx.created))
	for _, t := range fx.created {
		out = append(out, t.hash)
	}
	return out
}

func (fx *fakeXunlei) deletedIDs() []string {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	return append([]string(nil), fx.deleted...)
}

// ---------- helpers ----------

func candFor(hash string, source, title string) Candidate {
	hash = strings.ToUpper(hash)
	label := map[string]string{sourceHeima: "黑马磁力", sourceBitsearch: "备用片源 · Bitsearch", sourceNyaa: "备用片源 · Nyaa"}[source]
	return Candidate{
		ID: hash, Title: title, Source: source, SourceLabel: label, SizeBytes: 2 * 1024 * 1024 * 1024,
		Magnet: "magnet:?xt=urn:btih:" + hash + "&dn=" + url.QueryEscape(title),
	}
}

func makeHash(ch rune) string {
	return strings.Repeat(strings.ToUpper(string(ch)), 40)
}

func (fx *fakeXunlei) seedTask(id, hash string) {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	fx.tasks[id] = &fakeTask{id: id, hash: hash, name: "orphan"}
}

func testJobConfig() Config {
	return Config{
		Version: "test", AppDataDir: "/tmp/unused", MaxAttempts: 3, MinSpeedKBps: 100,
		SpeedGrace: 60 * time.Millisecond, SlowWindow: 40 * time.Millisecond,
		TrialTimeout: 900 * time.Millisecond, PollInterval: 15 * time.Millisecond,
		PreflightTimeout: 300 * time.Millisecond, XunleiHTTPTimeout: time.Second,
		DownloadPollPause: 15 * time.Millisecond, SearchCacheTTL: time.Minute,
	}
}

func seedSearch(engine *SearchEngine, query string, recommended []Candidate, others ...Candidate) string {
	all := append([]Candidate(nil), recommended...)
	all = append(all, others...)
	recIDs := make([]string, 0, len(recommended))
	for _, c := range recommended {
		recIDs = append(recIDs, c.ID)
	}
	id := newRandomID(8)
	engine.store(&searchEntry{
		ID: id, Query: query, Candidates: all, Recommended: recIDs,
		CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour),
	})
	return id
}

func newTestManager(t *testing.T, fx *fakeXunlei, engine *SearchEngine, cfg Config) *JobManager {
	t.Helper()
	dir := t.TempDir()
	return NewJobManager(cfg, fx.client(), engine, dir)
}

func shutdownManager(m *JobManager) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	m.Shutdown(ctx)
}

func waitJob(t *testing.T, m *JobManager, id string, timeout time.Duration, pred func(Job) bool) Job {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		j, ok := m.GetJob(id)
		if ok && pred(j) {
			return j
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for job state; last=%+v", j)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func isTerminal(j Job) bool {
	return j.State == stateComplete || j.State == stateFailed || j.State == stateCancelled
}

// ---------- tests ----------

func TestJobFallsBackWhenFirstCandidateSlow(t *testing.T) {
	fx := newFakeXunlei(t)
	h1, h2, h3 := makeHash('1'), makeHash('2'), makeHash('3')
	fx.set(h1, fakeBehavior{names: []string{"流浪地球.2019.1080p.BluRay.x264.mkv"}, taskName: "流浪地球.2019.1080p.BluRay.x264.mkv", speedSamples: []int64{30 * 1024}})
	fx.set(h2, fakeBehavior{names: []string{"流浪地球.2019.2160p.WEB-DL.H265.mkv"}, taskName: "流浪地球.2019.2160p.WEB-DL.H265.mkv", speedSamples: []int64{2 * 1024 * 1024}, completeAfterPoll: 8})
	fx.set(h3, fakeBehavior{names: []string{"流浪地球.2019.mkv"}, speedSamples: []int64{3 * 1024 * 1024}, completeAfterPoll: 4})

	cfg := testJobConfig()
	engine := NewSearchEngine(cfg)
	c1 := candFor(h1, sourceHeima, "流浪地球.2019.1080p.BluRay.x264.mkv")
	c2 := candFor(h2, sourceBitsearch, "流浪地球.2019.2160p.WEB-DL.H265.mkv")
	c3 := candFor(h3, sourceNyaa, "流浪地球.2019.mkv")
	sid := seedSearch(engine, "流浪地球", []Candidate{c1, c2, c3})
	mgr := newTestManager(t, fx, engine, cfg)
	defer shutdownManager(mgr)

	job, err := mgr.CreateJob(sid, "", true)
	if err != nil {
		t.Fatal(err)
	}
	final := waitJob(t, mgr, job.ID, 4*time.Second, isTerminal)
	if final.State != stateComplete {
		t.Fatalf("final state = %s, error=%q detail=%q attempts=%+v", final.State, final.Error, final.ErrorDetail, final.Attempts)
	}
	if final.Candidate == nil || final.Candidate.ID != h2 {
		t.Errorf("committed candidate = %+v, want hash %s", final.Candidate, h2)
	}
	if final.Progress != 100 || final.FileName != "流浪地球.2019.2160p.WEB-DL.H265.mkv" {
		t.Errorf("unexpected final progress/file: %+v", final)
	}
	if len(final.Attempts) != 2 {
		t.Fatalf("expected 2 attempts, got %d: %+v", len(final.Attempts), final.Attempts)
	}
	if final.Attempts[0].Status != "too_slow" || final.Attempts[0].Source != sourceHeima {
		t.Errorf("first attempt = %+v, want too_slow from heima", final.Attempts[0])
	}
	if final.Attempts[1].Status != "ok" || final.Attempts[1].Source != sourceBitsearch {
		t.Errorf("second attempt = %+v, want ok from bitsearch", final.Attempts[1])
	}
	// The slow trial task must be deleted with files; the winning task stays.
	t1 := fx.taskByHash(h1)
	if t1 == nil || !t1.deleted {
		t.Errorf("slow trial task was not deleted: %+v", t1)
	}
	t2 := fx.taskByHash(h2)
	if t2 == nil || t2.deleted {
		t.Errorf("winning task should exist and not be deleted: %+v", t2)
	}
	if t2.dest != "/下载" {
		t.Errorf("destination path = %q, want auto-detected /下载", t2.dest)
	}
	if t3 := fx.taskByHash(h3); t3 != nil {
		t.Errorf("third candidate should not have been tried: %+v", t3)
	}
	if got := fx.deletedIDs(); len(got) != 1 || got[0] != t1.id {
		t.Errorf("deleted = %v, want [%s]", got, t1.id)
	}
}

func TestJobRejectsMismatchedContentBeforeCreatingTask(t *testing.T) {
	fx := newFakeXunlei(t)
	h1, h2 := makeHash('a'), makeHash('b')
	// Source title says 流浪地球, but the magnet actually resolves to the sequel.
	fx.set(h1, fakeBehavior{names: []string{"流浪地球2.2023.2160p.WEB-DL.mkv"}, speedSamples: []int64{5 * 1024 * 1024}})
	fx.set(h2, fakeBehavior{names: []string{"流浪地球.2019.1080p.BluRay.mkv"}, taskName: "流浪地球.2019.1080p.BluRay.mkv", speedSamples: []int64{2 * 1024 * 1024}, completeAfterPoll: 6})

	cfg := testJobConfig()
	engine := NewSearchEngine(cfg)
	c1 := candFor(h1, sourceHeima, "流浪地球.2019.1080p.BluRay.mkv")
	c2 := candFor(h2, sourceBitsearch, "流浪地球.2019.1080p.BluRay.mkv")
	sid := seedSearch(engine, "流浪地球", []Candidate{c1, c2})
	mgr := newTestManager(t, fx, engine, cfg)
	defer shutdownManager(mgr)

	job, err := mgr.CreateJob(sid, "", true)
	if err != nil {
		t.Fatal(err)
	}
	final := waitJob(t, mgr, job.ID, 4*time.Second, isTerminal)
	if final.State != stateComplete || final.Candidate == nil || final.Candidate.ID != h2 {
		t.Fatalf("unexpected final job: %+v", final)
	}
	if len(final.Attempts) != 2 || final.Attempts[0].Status != "rejected_mismatch" {
		t.Fatalf("expected first attempt rejected_mismatch, got %+v", final.Attempts)
	}
	if t1 := fx.taskByHash(h1); t1 != nil {
		t.Errorf("mismatched candidate must not create a task, got %+v", t1)
	}
	if got := fx.createdHashes(); len(got) != 1 || got[0] != h2 {
		t.Errorf("created hashes = %v, want [%s]", got, h2)
	}
}

func TestJobResolveFailureNoSpeedAndSuccess(t *testing.T) {
	fx := newFakeXunlei(t)
	h1, h2, h3 := makeHash('c'), makeHash('d'), makeHash('e')
	fx.set(h1, fakeBehavior{resolveFail: true})
	fx.set(h2, fakeBehavior{names: []string{"流浪地球.2019.1080p.BluRay.mkv"}, speedSamples: []int64{0}})
	fx.set(h3, fakeBehavior{names: []string{"流浪地球.2019.REMUX.mkv"}, taskName: "流浪地球.2019.REMUX.mkv", speedSamples: []int64{3 * 1024 * 1024}, completeAfterPoll: 6})

	cfg := testJobConfig()
	engine := NewSearchEngine(cfg)
	c1 := candFor(h1, sourceHeima, "流浪地球.2019.1080p.BluRay.mkv")
	c2 := candFor(h2, sourceBitsearch, "流浪地球.2019.1080p.BluRay.mkv")
	c3 := candFor(h3, sourceNyaa, "流浪地球.2019.REMUX.mkv")
	sid := seedSearch(engine, "流浪地球", []Candidate{c1, c2, c3})
	mgr := newTestManager(t, fx, engine, cfg)
	defer shutdownManager(mgr)

	job, err := mgr.CreateJob(sid, "", true)
	if err != nil {
		t.Fatal(err)
	}
	final := waitJob(t, mgr, job.ID, 5*time.Second, isTerminal)
	if final.State != stateComplete {
		t.Fatalf("final = %+v", final)
	}
	statuses := []string{}
	for _, a := range final.Attempts {
		statuses = append(statuses, a.Status)
	}
	want := []string{"resolve_failed", "no_speed", "ok"}
	if strings.Join(statuses, ",") != strings.Join(want, ",") {
		t.Errorf("attempt statuses = %v, want %v", statuses, want)
	}
	if t2 := fx.taskByHash(h2); t2 == nil || !t2.deleted {
		t.Errorf("no-speed task should have been deleted: %+v", t2)
	}
	if t1 := fx.taskByHash(h1); t1 != nil {
		t.Errorf("resolve-failed candidate must not create a task: %+v", t1)
	}
}

func TestJobAllCandidatesFail(t *testing.T) {
	fx := newFakeXunlei(t)
	h1, h2 := makeHash('f'), makeHash('0')
	fx.set(h1, fakeBehavior{names: []string{"流浪地球.2019.mkv"}, speedSamples: []int64{0}})
	fx.set(h2, fakeBehavior{names: []string{"流浪地球.2019.mkv"}, speedSamples: []int64{20 * 1024}})

	cfg := testJobConfig()
	engine := NewSearchEngine(cfg)
	c1 := candFor(h1, sourceHeima, "流浪地球.2019.mkv")
	c2 := candFor(h2, sourceBitsearch, "流浪地球.2019.mkv")
	sid := seedSearch(engine, "流浪地球", []Candidate{c1, c2})
	mgr := newTestManager(t, fx, engine, cfg)
	defer shutdownManager(mgr)

	job, err := mgr.CreateJob(sid, "", true)
	if err != nil {
		t.Fatal(err)
	}
	final := waitJob(t, mgr, job.ID, 5*time.Second, isTerminal)
	if final.State != stateFailed {
		t.Fatalf("state = %s, want failed; job=%+v", final.State, final)
	}
	if final.Error == "" || !strings.Contains(final.Error, "没有找到足够快") {
		t.Errorf("unexpected friendly error: %q", final.Error)
	}
	if len(final.Attempts) != 2 || final.Attempts[0].Status != "no_speed" || final.Attempts[1].Status != "too_slow" {
		t.Errorf("attempts = %+v", final.Attempts)
	}
	if !strings.Contains(final.ErrorDetail, "共尝试 2 个版本") {
		t.Errorf("detail = %q", final.ErrorDetail)
	}
	if fx.taskByHash(h1) == nil || !fx.taskByHash(h1).deleted || fx.taskByHash(h2) == nil || !fx.taskByHash(h2).deleted {
		t.Errorf("all failed trial tasks must be deleted")
	}
}

func TestJobCancelDuringTrial(t *testing.T) {
	fx := newFakeXunlei(t)
	h1 := makeHash('7')
	fx.set(h1, fakeBehavior{names: []string{"流浪地球.2019.mkv"}, speedSamples: []int64{0}})
	cfg := testJobConfig()
	cfg.SpeedGrace = 3 * time.Second // keep it in the trial phase
	engine := NewSearchEngine(cfg)
	c1 := candFor(h1, sourceHeima, "流浪地球.2019.mkv")
	sid := seedSearch(engine, "流浪地球", []Candidate{c1})
	mgr := newTestManager(t, fx, engine, cfg)
	defer shutdownManager(mgr)

	job, err := mgr.CreateJob(sid, "", true)
	if err != nil {
		t.Fatal(err)
	}
	// Wait until the trial task exists and has been polled at least once.
	deadline := time.Now().Add(2 * time.Second)
	for {
		if ft := fx.taskByHash(h1); ft != nil && ft.polls >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("trial task was not created")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := mgr.CancelJob(job.ID); err != nil {
		t.Fatal(err)
	}
	final := waitJob(t, mgr, job.ID, 3*time.Second, isTerminal)
	if final.State != stateCancelled {
		t.Fatalf("state = %s, want cancelled: %+v", final.State, final)
	}
	ft := fx.taskByHash(h1)
	if ft == nil || !ft.deleted {
		t.Errorf("trial task should be deleted on cancel: %+v", ft)
	}
}

func TestJobCancelDuringDownload(t *testing.T) {
	fx := newFakeXunlei(t)
	h1 := makeHash('8')
	fx.set(h1, fakeBehavior{names: []string{"流浪地球.2019.mkv"}, taskName: "流浪地球.2019.mkv", speedSamples: []int64{2 * 1024 * 1024}, completeAfterPoll: 1000})
	cfg := testJobConfig()
	engine := NewSearchEngine(cfg)
	c1 := candFor(h1, sourceHeima, "流浪地球.2019.mkv")
	sid := seedSearch(engine, "流浪地球", []Candidate{c1})
	mgr := newTestManager(t, fx, engine, cfg)
	defer shutdownManager(mgr)

	job, err := mgr.CreateJob(sid, "", true)
	if err != nil {
		t.Fatal(err)
	}
	waitJob(t, mgr, job.ID, 3*time.Second, func(j Job) bool { return j.State == stateDownloading })
	if _, err := mgr.CancelJob(job.ID); err != nil {
		t.Fatal(err)
	}
	final := waitJob(t, mgr, job.ID, 3*time.Second, isTerminal)
	if final.State != stateCancelled {
		t.Fatalf("state = %s, want cancelled: %+v", final.State, final)
	}
	ft := fx.taskByHash(h1)
	if ft == nil || !ft.deleted {
		t.Errorf("committed task should be deleted on cancel: %+v", ft)
	}
}

func TestJobTrialBusyAndReleaseAfterCommit(t *testing.T) {
	fx := newFakeXunlei(t)
	h1, h2 := makeHash('9'), makeHash('6')
	// h1 takes the whole grace window before speeding up; h2 is fast.
	fx.set(h1, fakeBehavior{names: []string{"流浪地球.2019.mkv"}, speedSamples: []int64{0, 0, 0, 0, 0, 2 * 1024 * 1024}, completeAfterPoll: 100})
	fx.set(h2, fakeBehavior{names: []string{"流浪地球2.2023.mkv"}, speedSamples: []int64{2 * 1024 * 1024}, completeAfterPoll: 100})
	cfg := testJobConfig()
	cfg.SpeedGrace = 130 * time.Millisecond
	cfg.SlowWindow = 2 * time.Second
	cfg.TrialTimeout = 3 * time.Second
	engine := NewSearchEngine(cfg)
	c1 := candFor(h1, sourceHeima, "流浪地球.2019.mkv")
	c2 := candFor(h2, sourceHeima, "流浪地球2.2023.mkv")
	sid1 := seedSearch(engine, "流浪地球", []Candidate{c1})
	sid2 := seedSearch(engine, "流浪地球2", []Candidate{c2})
	mgr := newTestManager(t, fx, engine, cfg)
	defer shutdownManager(mgr)

	job1, err := mgr.CreateJob(sid1, "", true)
	if err != nil {
		t.Fatal(err)
	}
	// While job1 is still trying, another trial must be rejected.
	if _, err := mgr.CreateJob(sid2, "", true); err == nil {
		t.Fatal("expected trial_busy while first job is testing")
	} else if se, ok := err.(*SelectionError); !ok || se.Code != "trial_busy" {
		t.Fatalf("unexpected error: %#v", err)
	}
	// Once job1 commits (still downloading), a new trial must be allowed.
	waitJob(t, mgr, job1.ID, 3*time.Second, func(j Job) bool { return j.State == stateDownloading })
	job2, err := mgr.CreateJob(sid2, "", true)
	if err != nil {
		t.Fatalf("trial lock was not released after commit: %v", err)
	}
	final2 := waitJob(t, mgr, job2.ID, 3*time.Second, func(j Job) bool { return j.State == stateDownloading })
	if final2.State != stateDownloading {
		t.Errorf("job2 state = %s", final2.State)
	}
	// Cancel both downloads so the test cleans up quickly.
	for _, id := range []string{job1.ID, job2.ID} {
		_, _ = mgr.CancelJob(id)
		waitJob(t, mgr, id, 3*time.Second, func(j Job) bool { return j.State == stateCancelled })
	}
}

func TestJobResumeAfterRestart(t *testing.T) {
	fx := newFakeXunlei(t)
	h1 := makeHash('5')
	fx.set(h1, fakeBehavior{names: []string{"流浪地球.2019.mkv"}, taskName: "流浪地球.2019.mkv", speedSamples: []int64{3 * 1024 * 1024}, completeAfterPoll: 12})
	cfg := testJobConfig()
	engine := NewSearchEngine(cfg)
	c1 := candFor(h1, sourceHeima, "流浪地球.2019.mkv")
	sid := seedSearch(engine, "流浪地球", []Candidate{c1})
	dir := t.TempDir()
	mgr1 := NewJobManager(cfg, fx.client(), engine, dir)
	job, err := mgr1.CreateJob(sid, "", true)
	if err != nil {
		t.Fatal(err)
	}
	waitJob(t, mgr1, job.ID, 3*time.Second, func(j Job) bool { return j.State == stateDownloading })
	// Graceful shutdown leaves the committed download running in Xunlei.
	shutdownManager(mgr1)
	afterShutdown, _ := mgr1.GetJob(job.ID)
	if afterShutdown.State != stateDownloading {
		t.Fatalf("shutdown must keep committed download state, got %s", afterShutdown.State)
	}
	if ft := fx.taskByHash(h1); ft == nil || ft.deleted {
		t.Fatalf("committed task must not be deleted on shutdown: %+v", ft)
	}
	// A fresh manager on the same data directory resumes monitoring.
	mgr2 := NewJobManager(cfg, fx.client(), engine, dir)
	defer shutdownManager(mgr2)
	final := waitJob(t, mgr2, job.ID, 4*time.Second, isTerminal)
	if final.State != stateComplete {
		t.Fatalf("resumed job did not complete: %+v", final)
	}
	if len(final.Attempts) != 1 || final.Attempts[0].Status != "ok" {
		t.Errorf("attempts after resume = %+v", final.Attempts)
	}
}

func TestStartupRecoveryMarksTryingInterruptedAndCleansTask(t *testing.T) {
	fx := newFakeXunlei(t)
	h1 := makeHash('4')
	fx.set(h1, fakeBehavior{names: []string{"流浪地球.2019.mkv"}, speedSamples: []int64{0}})
	fx.seedTask("task-crash", h1)
	cfg := testJobConfig()
	dir := t.TempDir()
	mgr1 := NewJobManager(cfg, fx.client(), nil, dir)
	// Simulate a crash while a trial task was active.
	job := &Job{ID: "jobcrash", Query: "流浪地球", State: stateTrying, StateText: stateText[stateTrying], AttemptTotal: 2, CurrentAttempt: 1,
		Attempts:   []Attempt{{Index: 1, Source: sourceHeima, SourceLabel: "黑马磁力", Title: "流浪地球.2019.mkv", Status: "testing", StatusText: attemptText["testing"], StartedAt: time.Now()}},
		TempTaskID: "task-crash", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	mgr1.mu.Lock()
	mgr1.jobs[job.ID] = job
	mgr1.order = []string{job.ID}
	mgr1.persistLocked()
	mgr1.mu.Unlock()
	shutdownManager(mgr1)

	mgr2 := NewJobManager(cfg, fx.client(), nil, dir)
	defer shutdownManager(mgr2)
	final, ok := mgr2.GetJob(job.ID)
	if !ok || final.State != stateFailed {
		t.Fatalf("recovered job = %+v", final)
	}
	if !strings.Contains(final.Error, "服务重启") {
		t.Errorf("unexpected error: %q", final.Error)
	}
	if len(final.Attempts) != 1 || final.Attempts[0].Status != "interrupted" {
		t.Errorf("attempts = %+v", final.Attempts)
	}
	// The orphaned task id is sent to delete_files cleanup asynchronously.
	deadline := time.Now().Add(2 * time.Second)
	for {
		found := false
		for _, id := range fx.deletedIDs() {
			if id == "task-crash" {
				found = true
			}
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("orphaned trial task was not cleaned; deleted=%v", fx.deletedIDs())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestJobCommittedTaskErrorFallsBack(t *testing.T) {
	fx := newFakeXunlei(t)
	h1, h2 := makeHash('3'), makeHash('2')
	// h1 passes the speed test and then fails during the real download.
	fx.set(h1, fakeBehavior{names: []string{"流浪地球.2019.1080p.mkv"}, speedSamples: []int64{2 * 1024 * 1024}, errorAfterPoll: 6})
	fx.set(h2, fakeBehavior{names: []string{"流浪地球.2019.1080p.mkv"}, taskName: "候选二.mkv", speedSamples: []int64{2 * 1024 * 1024}, completeAfterPoll: 8})
	cfg := testJobConfig()
	engine := NewSearchEngine(cfg)
	c1 := candFor(h1, sourceHeima, "流浪地球.2019.1080p.mkv")
	c2 := candFor(h2, sourceBitsearch, "流浪地球.2019.1080p.mkv")
	sid := seedSearch(engine, "流浪地球", []Candidate{c1, c2})
	mgr := newTestManager(t, fx, engine, cfg)
	defer shutdownManager(mgr)

	job, err := mgr.CreateJob(sid, "", true)
	if err != nil {
		t.Fatal(err)
	}
	final := waitJob(t, mgr, job.ID, 4*time.Second, isTerminal)
	if final.State != stateComplete {
		t.Fatalf("expected fallback after committed task error, got %+v", final)
	}
	if final.Candidate == nil || final.Candidate.ID != h2 {
		t.Errorf("candidate = %+v, want %s", final.Candidate, h2)
	}
	if len(final.Attempts) != 2 || final.Attempts[0].Status != "task_error" || final.Attempts[1].Status != "ok" {
		t.Errorf("attempts = %+v", final.Attempts)
	}
	if t1 := fx.taskByHash(h1); t1 == nil || !t1.deleted {
		t.Errorf("failed committed task should be deleted: %+v", t1)
	}
}

func TestStaleTrialLockDoesNotBlock(t *testing.T) {
	fx := newFakeXunlei(t)
	h1 := makeHash('1')
	fx.set(h1, fakeBehavior{names: []string{"流浪地球.2019.mkv"}, speedSamples: []int64{2 * 1024 * 1024}, completeAfterPoll: 100})
	cfg := testJobConfig()
	engine := NewSearchEngine(cfg)
	c1 := candFor(h1, sourceHeima, "流浪地球.2019.mkv")
	sid := seedSearch(engine, "流浪地球", []Candidate{c1})
	mgr := newTestManager(t, fx, engine, cfg)
	defer shutdownManager(mgr)
	// Simulate a leftover trial lock owned by a completed job.
	mgr.mu.Lock()
	mgr.jobs["old"] = &Job{ID: "old", State: stateComplete}
	mgr.trialJobID = "old"
	mgr.mu.Unlock()
	job, err := mgr.CreateJob(sid, "", true)
	if err != nil {
		t.Fatalf("stale trial lock blocked new job: %v", err)
	}
	waitJob(t, mgr, job.ID, 3*time.Second, func(j Job) bool { return j.State == stateDownloading })
	if _, err := mgr.CancelJob(job.ID); err != nil {
		t.Fatal(err)
	}
	waitJob(t, mgr, job.ID, 3*time.Second, func(j Job) bool { return j.State == stateCancelled })
}

func TestSelectionErrorStatusForUnknownSearch(t *testing.T) {
	engine := NewSearchEngine(testJobConfig())
	_, _, err := engine.CandidatesForJob("nope", "", true)
	se, ok := err.(*SelectionError)
	if !ok || se.Status != 410 || se.Code != "search_expired" {
		t.Fatalf("unexpected error: %#v", err)
	}
	if got := strconv.Itoa(se.Status); got != "410" {
		t.Fatal("unreachable")
	}
}

type busyCounterBackend struct {
	XunleiBackend
	active int
	err    error
}

func (b busyCounterBackend) ActiveDownloadCount(context.Context) (int, error) {
	return b.active, b.err
}

func TestCreateJobStopsWhenXunleiQueueFull(t *testing.T) {
	fx := newFakeXunlei(t)
	h := makeHash('B')
	fx.set(h, fakeBehavior{names: []string{"流浪地球.2019.mkv"}, taskName: "流浪地球.2019.mkv", speedSamples: []int64{2 * 1024 * 1024}, completeAfterPoll: 8})
	cfg := testJobConfig()
	cfg.XunleiMaxActive = 5
	engine := NewSearchEngine(cfg)
	c := candFor(h, sourceHeima, "流浪地球.2019.mkv")
	sid := seedSearch(engine, "流浪地球", []Candidate{c})
	mgr := NewJobManager(cfg, busyCounterBackend{XunleiBackend: fx.client(), active: 5}, engine, t.TempDir())
	defer shutdownManager(mgr)

	_, err := mgr.CreateJob(sid, "", true)
	se, ok := err.(*SelectionError)
	if !ok || se.Code != "xunlei_queue_full" || se.Status != 409 {
		t.Fatalf("CreateJob error = %#v, want xunlei_queue_full 409", err)
	}
	if strings.Contains(se.Message, "没有速度") || !strings.Contains(se.Message, "排队") {
		t.Errorf("queue-full message should explain the queue, got %q", se.Message)
	}
	if len(mgr.ListJobs()) != 0 {
		t.Fatalf("queue-full job should not be created: %+v", mgr.ListJobs())
	}
	if got := fx.taskByHash(h); got != nil {
		t.Fatalf("queue-full job must not create a Xunlei task: %+v", got)
	}

	// With a free slot the same request must still start normally.
	mgr2 := NewJobManager(cfg, busyCounterBackend{XunleiBackend: fx.client(), active: 4}, engine, t.TempDir())
	defer shutdownManager(mgr2)
	job, err := mgr2.CreateJob(sid, "", true)
	if err != nil {
		t.Fatalf("CreateJob with free slot: %v", err)
	}
	final := waitJob(t, mgr2, job.ID, 4*time.Second, isTerminal)
	if final.State != stateComplete {
		t.Fatalf("final state = %s, error=%q attempts=%+v", final.State, final.Error, final.Attempts)
	}
}
