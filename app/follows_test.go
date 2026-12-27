package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

type stubSource struct {
	mu    sync.Mutex
	cands []Candidate
	calls int
}

func (s *stubSource) ID() string    { return sourceHeima }
func (s *stubSource) Label() string { return "黑马磁力" }
func (s *stubSource) set(cands []Candidate) {
	s.mu.Lock()
	s.cands = append([]Candidate(nil), cands...)
	s.mu.Unlock()
}
func (s *stubSource) callsCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}
func (s *stubSource) Search(ctx context.Context, query string) ([]Candidate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return append([]Candidate(nil), s.cands...), nil
}

type followTestEnv struct {
	fx      *fakeXunlei
	cfg     Config
	engine  *SearchEngine
	stub    *stubSource
	jobs    *JobManager
	follows *FollowManager
	dir     string
}

func followCfg() Config {
	cfg := testJobConfig()
	cfg.FollowMaxCandidates = 80
	cfg.SourceTimeout = time.Second
	return cfg
}

func newFollowEnv(t *testing.T, loggedIn bool) *followTestEnv {
	t.Helper()
	fx := newFakeXunlei(t)
	fx.setLoggedIn(loggedIn)
	cfg := followCfg()
	engine := NewSearchEngine(cfg)
	stub := &stubSource{}
	engine.sources = []Source{stub}
	dir := t.TempDir()
	jobs := NewJobManager(cfg, fx.client(), engine, dir)
	follows := NewFollowManager(cfg, fx.client(), engine, jobs, dir)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		follows.Shutdown(ctx)
		jobs.Shutdown(ctx)
	})
	return &followTestEnv{fx: fx, cfg: cfg, engine: engine, stub: stub, jobs: jobs, follows: follows, dir: dir}
}

func epHash(n int) string { return fmt.Sprintf("%040X", n) }

func epTitle(n int) string { return fmt.Sprintf("庆余年 第%02d集 4K", n) }

func epCand(n int) Candidate {
	return candFor(epHash(n), sourceHeima, epTitle(n)+".mp4")
}

func setEpFast(fx *fakeXunlei, n int) {
	title := epTitle(n) + ".mp4"
	fx.set(epHash(n), fakeBehavior{names: []string{title}, taskName: title, speedSamples: []int64{3 * 1024 * 1024}, completeAfterPoll: 8})
}

func setEpsFast(fx *fakeXunlei, nums ...int) {
	for _, n := range nums {
		setEpFast(fx, n)
	}
}

func stubEpisodes(stub *stubSource, nums ...int) {
	cands := make([]Candidate, 0, len(nums))
	for _, n := range nums {
		cands = append(cands, epCand(n))
	}
	stub.set(cands)
}

func waitFollow(t *testing.T, fm *FollowManager, id string, timeout time.Duration, pred func(FollowView) bool) FollowView {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last FollowView
	for {
		for _, v := range fm.ListFollows() {
			if v.ID == id {
				last = v
				if pred(v) {
					return v
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for follow condition; last=%+v", last)
		}
		time.Sleep(8 * time.Millisecond)
	}
}

func findEpisode(v FollowView, key string) *FollowEpisodeView {
	for i := range v.Episodes {
		if v.Episodes[i].Key == key {
			return &v.Episodes[i]
		}
	}
	return nil
}

func TestFollowAddNeverSearchesOrDownloads(t *testing.T) {
	env := newFollowEnv(t, true)
	setEpsFast(env.fx, 1, 2, 3)
	stubEpisodes(env.stub, 1, 2, 3)

	v, err := env.follows.AddFollow("庆余年")
	if err != nil {
		t.Fatal(err)
	}
	if v.LastStatus != followStatusNew || v.DownloadedCount != 0 || len(v.Episodes) != 0 {
		t.Errorf("unexpected view right after add: %+v", v)
	}
	// Give any accidental timer/goroutine plenty of time to misbehave.
	time.Sleep(250 * time.Millisecond)
	env.follows.ListFollows()
	time.Sleep(150 * time.Millisecond)
	if got := env.stub.callsCount(); got != 0 {
		t.Errorf("adding a follow triggered %d source searches, want 0", got)
	}
	if jobs := env.jobs.ListJobs(); len(jobs) != 0 {
		t.Errorf("adding a follow created jobs: %+v", jobs)
	}
	if got := env.fx.createdHashes(); len(got) != 0 {
		t.Errorf("adding a follow created Xunlei tasks: %v", got)
	}
}

func TestFollowManualSearchListsEpisodesButDoesNotDownload(t *testing.T) {
	env := newFollowEnv(t, true)
	setEpsFast(env.fx, 1, 2, 3)
	stubEpisodes(env.stub, 1, 2, 3)
	v, err := env.follows.AddFollow("庆余年")
	if err != nil {
		t.Fatal(err)
	}
	// One manual click: search.
	v, err = env.follows.SearchFollow(context.Background(), v.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := env.stub.callsCount(); got != 1 {
		t.Errorf("manual search made %d source calls, want 1", got)
	}
	if v.AvailableCount != 3 || len(v.Episodes) != 3 {
		t.Fatalf("search should list 3 episodes, got %+v", v)
	}
	labels := []string{v.Episodes[0].Label, v.Episodes[1].Label, v.Episodes[2].Label}
	if strings.Join(labels, ",") != "第1集,第2集,第3集" {
		t.Errorf("episode labels = %v", labels)
	}
	for _, e := range v.Episodes {
		if e.State != "available" {
			t.Errorf("episode %s state = %s, want available", e.Key, e.State)
		}
	}
	time.Sleep(250 * time.Millisecond)
	if jobs := env.jobs.ListJobs(); len(jobs) != 0 {
		t.Fatalf("manual search must not start downloads, got jobs: %+v", jobs)
	}
	if got := env.fx.createdHashes(); len(got) != 0 {
		t.Fatalf("manual search must not create Xunlei tasks, got %v", got)
	}
}

func TestFollowManualDownloadOnlySelectedEpisode(t *testing.T) {
	env := newFollowEnv(t, true)
	setEpsFast(env.fx, 1, 2, 3)
	stubEpisodes(env.stub, 1, 2, 3)
	v, err := env.follows.AddFollow("庆余年")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.follows.SearchFollow(context.Background(), v.ID); err != nil {
		t.Fatal(err)
	}
	// Before an episode is chosen, nothing may happen.
	time.Sleep(150 * time.Millisecond)
	if len(env.jobs.ListJobs()) != 0 {
		t.Fatal("a job started without a download click")
	}

	job, v, err := env.follows.DownloadEpisode(context.Background(), v.ID, "s00-e002")
	if err != nil {
		t.Fatal(err)
	}
	if e := findEpisode(v, "s00-e002"); e == nil || e.State != epStateQueued || e.JobID != job.ID {
		t.Errorf("episode 2 should be queued after click: %+v", v.Episodes)
	}
	if e := findEpisode(v, "s00-e001"); e == nil || e.State != "available" {
		t.Errorf("episode 1 must stay available until clicked: %+v", e)
	}
	// Clicking the same episode again while it downloads is rejected.
	if _, _, err := env.follows.DownloadEpisode(context.Background(), v.ID, "s00-e002"); err == nil {
		t.Error("double-clicking a downloading episode should be rejected")
	}
	v = waitFollow(t, env.follows, v.ID, 4*time.Second, func(v FollowView) bool {
		return v.DownloadedCount == 1 && v.DownloadingCount == 0
	})
	if e := findEpisode(v, "s00-e002"); e == nil || e.State != epStateDownloaded {
		t.Errorf("episode 2 should be downloaded: %+v", e)
	}
	if e := findEpisode(v, "s00-e001"); e == nil || e.State != "available" {
		t.Errorf("episode 1 must still not be downloaded: %+v", e)
	}
	if got := env.fx.createdHashes(); len(got) != 1 || got[0] != epHash(2) {
		t.Errorf("created Xunlei tasks = %v, want only episode 2", got)
	}
	// A second search does not download anything either; it only refreshes the list.
	beforeCalls := env.stub.callsCount()
	if _, err := env.follows.SearchFollow(context.Background(), v.ID); err != nil {
		t.Fatal(err)
	}
	if env.stub.callsCount() != beforeCalls+1 {
		t.Errorf("second manual search did not call sources exactly once")
	}
	time.Sleep(150 * time.Millisecond)
	if got := env.fx.createdHashes(); len(got) != 1 {
		t.Errorf("second search started downloads by itself: %v", got)
	}
	// Trying to download an already downloaded episode is rejected.
	if _, _, err := env.follows.DownloadEpisode(context.Background(), v.ID, "s00-e002"); err == nil {
		t.Error("downloading an already downloaded episode should be rejected")
	} else if se, ok := err.(*SelectionError); !ok || se.Code != "episode_downloaded" {
		t.Errorf("unexpected error: %#v", err)
	}
}

func TestFollowDownloadAllEpisodesRequiresClicksInOrder(t *testing.T) {
	env := newFollowEnv(t, true)
	setEpsFast(env.fx, 11, 12, 13)
	stubEpisodes(env.stub, 11, 12, 13)
	v, err := env.follows.AddFollow("庆余年")
	if err != nil {
		t.Fatal(err)
	}
	v, err = env.follows.SearchFollow(context.Background(), v.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.AvailableCount != 3 {
		t.Fatalf("available = %d, want 3", v.AvailableCount)
	}
	for _, n := range []int{11, 12, 13} {
		key := fmt.Sprintf("s00-e%03d", n)
		if _, _, err := env.follows.DownloadEpisode(context.Background(), v.ID, key); err != nil {
			t.Fatalf("download %s: %v", key, err)
		}
		want := n - 10
		v = waitFollow(t, env.follows, v.ID, 4*time.Second, func(v FollowView) bool {
			return v.DownloadedCount == want && v.DownloadingCount == 0
		})
		// No other episode may have started.
		if got := len(env.fx.createdHashes()); got != want {
			t.Fatalf("after %d clicks created %d Xunlei tasks", want, got)
		}
	}
	want := []string{epHash(11), epHash(12), epHash(13)}
	if got := env.fx.createdHashes(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("created = %v, want %v", got, want)
	}
	if v.DownloadedCount != 3 || v.AvailableCount != 0 {
		t.Errorf("final view counts: downloaded=%d available=%d", v.DownloadedCount, v.AvailableCount)
	}
}

func TestFollowDownloadRequiresSearchAndKnownKey(t *testing.T) {
	env := newFollowEnv(t, true)
	stubEpisodes(env.stub, 1)
	setEpFast(env.fx, 1)
	v, err := env.follows.AddFollow("庆余年")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.follows.DownloadEpisode(context.Background(), v.ID, "s00-e001"); err == nil {
		t.Fatal("download before a manual search must be rejected")
	} else if se, ok := err.(*SelectionError); !ok || se.Code != "episode_not_found" {
		t.Errorf("unexpected error: %#v", err)
	}
	if _, err := env.follows.SearchFollow(context.Background(), v.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.follows.DownloadEpisode(context.Background(), v.ID, "s00-e999"); err == nil {
		t.Fatal("unknown episode key must be rejected")
	}
	if len(env.jobs.ListJobs()) != 0 || len(env.fx.createdHashes()) != 0 {
		t.Error("failed manual attempts must not create jobs or tasks")
	}
}

func TestFollowNoSearchResultsMeansNoDownload(t *testing.T) {
	env := newFollowEnv(t, true)
	env.stub.set(nil)
	v, err := env.follows.AddFollow("不存在的剧")
	if err != nil {
		t.Fatal(err)
	}
	v, err = env.follows.SearchFollow(context.Background(), v.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.LastStatus != followStatusNoEpisodes || v.AvailableCount != 0 || len(v.Episodes) != 0 {
		t.Errorf("unexpected view after empty search: %+v", v)
	}
	if got := env.stub.callsCount(); got != 1 {
		t.Errorf("source calls = %d, want 1", got)
	}
	if len(env.jobs.ListJobs()) != 0 {
		t.Error("empty search created a job")
	}
}

func TestFollowRestartClearsFoundEpisodesAndDoesNothingAutomatically(t *testing.T) {
	fx := newFakeXunlei(t)
	cfg := followCfg()
	engine := NewSearchEngine(cfg)
	stub := &stubSource{}
	engine.sources = []Source{stub}
	setEpsFast(fx, 51, 52)
	stubEpisodes(stub, 51, 52)
	dir := t.TempDir()
	jobs := NewJobManager(cfg, fx.client(), engine, dir)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		jobs.Shutdown(ctx)
	}()
	fm1 := NewFollowManager(cfg, fx.client(), engine, jobs, dir)
	v, err := fm1.AddFollow("庆余年")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fm1.SearchFollow(context.Background(), v.ID); err != nil {
		t.Fatal(err)
	}
	if got := stub.callsCount(); got != 1 {
		t.Fatalf("calls = %d", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	fm1.Shutdown(ctx)
	cancel()

	// Restart: the saved series is still listed, but found episodes are not
	// carried over and nothing is searched or downloaded until a new click.
	fm2 := NewFollowManager(cfg, fx.client(), engine, jobs, dir)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		fm2.Shutdown(ctx)
	}()
	views := fm2.ListFollows()
	if len(views) != 1 || views[0].ID != v.ID {
		t.Fatalf("follows after restart = %+v", views)
	}
	if views[0].AvailableCount != 0 || len(views[0].Episodes) != 0 || views[0].DownloadedCount != 0 {
		t.Errorf("restart should not keep found episodes as downloadable: %+v", views[0])
	}
	time.Sleep(250 * time.Millisecond)
	if stub.callsCount() != 1 {
		t.Errorf("restart triggered a source search: calls=%d", stub.callsCount())
	}
	if len(jobs.ListJobs()) != 0 || len(fx.createdHashes()) != 0 {
		t.Errorf("restart triggered a download: jobs=%v tasks=%v", jobs.ListJobs(), fx.createdHashes())
	}
	// A new manual search and manual download still work after restart.
	view, err := fm2.SearchFollow(context.Background(), v.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.AvailableCount != 2 {
		t.Fatalf("available after manual search = %d, want 2", view.AvailableCount)
	}
	if _, _, err := fm2.DownloadEpisode(context.Background(), v.ID, "s00-e052"); err != nil {
		t.Fatal(err)
	}
	waitFollow(t, fm2, v.ID, 4*time.Second, func(v FollowView) bool {
		return v.DownloadedCount == 1 && v.DownloadingCount == 0
	})
}

func TestFollowRemoveCancelsOnlyItsOwnActiveDownloads(t *testing.T) {
	env := newFollowEnv(t, true)
	title := epTitle(41) + ".mp4"
	env.fx.set(epHash(41), fakeBehavior{names: []string{title}, taskName: title, speedSamples: []int64{3 * 1024 * 1024}, completeAfterPoll: 1000})
	stubEpisodes(env.stub, 41)
	v, err := env.follows.AddFollow("庆余年")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.follows.SearchFollow(context.Background(), v.ID); err != nil {
		t.Fatal(err)
	}
	job, _, err := env.follows.DownloadEpisode(context.Background(), v.ID, "s00-e041")
	if err != nil {
		t.Fatal(err)
	}
	waitJob(t, env.jobs, job.ID, 3*time.Second, func(j Job) bool { return j.State == stateDownloading })
	if err := env.follows.RemoveFollow(v.ID); err != nil {
		t.Fatal(err)
	}
	if len(env.follows.ListFollows()) != 0 {
		t.Error("follow still listed after removal")
	}
	waitJob(t, env.jobs, job.ID, 3*time.Second, func(j Job) bool { return j.State == stateCancelled })
	if task := env.fx.taskByHash(epHash(41)); task == nil || !task.deleted {
		t.Errorf("active follow download task was not deleted: %+v", task)
	}
}

func TestFollowDuplicateAndValidation(t *testing.T) {
	env := newFollowEnv(t, true)
	if _, err := env.follows.AddFollow("  庆余年  "); err != nil {
		t.Fatal(err)
	}
	if _, err := env.follows.AddFollow("庆余年"); err == nil {
		t.Fatal("duplicate follow should be rejected")
	} else if se, ok := err.(*SelectionError); !ok || se.Code != "follow_exists" || se.Status != 409 {
		t.Fatalf("unexpected duplicate error: %#v", err)
	}
	if _, err := env.follows.AddFollow(""); err == nil {
		t.Fatal("empty name should fail")
	}
	if got := len(env.follows.ListFollows()); got != 1 {
		t.Errorf("follows = %d, want 1", got)
	}
	if env.stub.callsCount() != 0 {
		t.Errorf("validation/add performed %d searches, want 0", env.stub.callsCount())
	}
}
