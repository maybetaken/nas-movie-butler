package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

func TestHeimaSourceParsesSearchAndDetail(t *testing.T) {
	searchHTML := readFixture(t, "heima_search.html")
	detailHTML := readFixture(t, "heima_detail.html")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/search":
			if r.URL.Query().Get("keyword") != "流浪地球" {
				t.Errorf("keyword = %q", r.URL.Query().Get("keyword"))
			}
			_, _ = w.Write(searchHTML)
		case strings.HasPrefix(r.URL.Path, "/detail/"):
			_, _ = w.Write(detailHTML)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	src, err := NewHeimaSource(SourceConfig{BaseURL: srv.URL, SearchPath: "/search?keyword={query}", Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	cands, err := src.Search(context.Background(), "流浪地球")
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 {
		t.Fatalf("got %d candidates, want 2: %+v", len(cands), cands)
	}
	first := cands[0]
	if first.ID != "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB" || first.SizeBytes != 2576980377 {
		t.Errorf("unexpected first candidate: %+v", first)
	}
	if !strings.Contains(first.Magnet, "tracker.example") {
		t.Errorf("detail magnet lost tracker: %s", first.Magnet)
	}
	if first.Title != "流浪地球.2019.1080p.BluRay.x264.mkv" || first.Source != sourceHeima {
		t.Errorf("unexpected first title/source: %+v", first)
	}
	second := cands[1]
	if second.ID != "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" || second.SizeBytes != 13421772800 {
		t.Errorf("unexpected second candidate: %+v", second)
	}
}

func TestHeimaSourceGenericFallback(t *testing.T) {
	htmlData := readFixture(t, "heima_generic.html")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(htmlData)
	}))
	defer srv.Close()
	src, _ := NewHeimaSource(SourceConfig{BaseURL: srv.URL, SearchPath: "/search?keyword={query}", Timeout: 2 * time.Second})
	cands, err := src.Search(context.Background(), "流浪地球")
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 {
		t.Fatalf("got %d candidates, want 1: %+v", len(cands), cands)
	}
	c := cands[0]
	if c.ID != "CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC" {
		t.Errorf("id = %s", c.ID)
	}
	if !strings.Contains(c.Title, "流浪地球 [国英双语中字]") {
		t.Errorf("title = %q", c.Title)
	}
}

func TestHeimaCloudflareIsReportedBlocked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><title>Just a moment...</title></head><body>cf-chl challenge-platform</body></html>`))
	}))
	defer srv.Close()
	src, _ := NewHeimaSource(SourceConfig{BaseURL: srv.URL, SearchPath: "/search?keyword={query}", Timeout: 2 * time.Second})
	_, err := src.Search(context.Background(), "流浪地球")
	if err == nil {
		t.Fatal("expected error for Cloudflare challenge")
	}
	se, ok := err.(*SourceError)
	if !ok || !se.Blocked {
		t.Fatalf("expected blocked SourceError, got %#v", err)
	}
}

func TestBitsearchSourceWithRealFixture(t *testing.T) {
	htmlData := readFixture(t, "bitsearch_zh.html")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(htmlData)
	}))
	defer srv.Close()
	src, err := NewBitsearchSource(SourceConfig{BaseURL: srv.URL, SearchPath: "/search?q={query}", Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	cands, err := src.Search(context.Background(), "流浪地球")
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) < 10 {
		t.Fatalf("got only %d candidates from fixture", len(cands))
	}
	foundExact := false
	for _, c := range cands {
		if c.Source != sourceBitsearch || c.ID == "" || len(c.ID) != 40 || !strings.HasPrefix(c.Magnet, "magnet:?") {
			t.Errorf("bad candidate: %+v", c)
		}
		if c.Title == "流浪地球.mp4" {
			foundExact = true
			if c.SizeBytes <= 0 {
				t.Errorf("expected size for exact result, got %+v", c)
			}
		}
	}
	if !foundExact {
		t.Errorf("fixture should contain 流浪地球.mp4; titles: %v", titles(cands))
	}
}

func TestNyaaSourceWithRealFixture(t *testing.T) {
	htmlData := readFixture(t, "nyaa_zh.html")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(htmlData)
	}))
	defer srv.Close()
	src, err := NewNyaaSource(SourceConfig{BaseURL: srv.URL, SearchPath: "/?q={query}", Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	cands, err := src.Search(context.Background(), "流浪地球")
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) == 0 {
		t.Fatal("no Nyaa candidates parsed")
	}
	for _, c := range cands {
		if c.Source != sourceNyaa || c.ID == "" || c.SizeBytes <= 0 || c.Title == "" {
			t.Errorf("bad Nyaa candidate: %+v", c)
		}
		if !strings.Contains(c.Magnet, "magnet:?") {
			t.Errorf("missing magnet: %+v", c)
		}
	}
}

func titles(cs []Candidate) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Title)
	}
	return out
}

func TestSearchEngineMergesRanksAndFallsBack(t *testing.T) {
	heimaHTML := readFixture(t, "heima_search.html")
	heimaDetail := readFixture(t, "heima_detail.html")
	bitsearchHTML := readFixture(t, "bitsearch_zh.html")
	nyaaHTML := readFixture(t, "nyaa_zh.html")
	blockHeima := false

	heimaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if blockHeima {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<html><head><title>Just a moment...</title></head><body>cf-chl</body></html>`))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/detail/") {
			_, _ = w.Write(heimaDetail)
			return
		}
		_, _ = w.Write(heimaHTML)
	}))
	defer heimaSrv.Close()
	bitSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(bitsearchHTML) }))
	defer bitSrv.Close()
	nyaaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(nyaaHTML) }))
	defer nyaaSrv.Close()

	cfg := Config{
		HeimaBaseURL: heimaSrv.URL, HeimaSearchPath: "/search?keyword={query}",
		BitsearchBaseURL: bitSrv.URL, BitsearchSearchPath: "/search?q={query}",
		NyaaBaseURL: nyaaSrv.URL, NyaaSearchPath: "/?q={query}",
		SourceTimeout: 5 * time.Second, MaxAttempts: 5, MaxSearchResults: 12, SearchCacheTTL: time.Minute,
	}
	engine := NewSearchEngine(cfg)
	resp, err := engine.Search(context.Background(), "流浪地球")
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Candidates) == 0 {
		t.Fatal("no candidates")
	}
	if len(resp.Recommended) == 0 {
		t.Fatal("no recommended candidates")
	}
	byID := map[string]Candidate{}
	for _, c := range resp.Candidates {
		byID[c.ID] = c
	}
	// The best Heima candidate (exact film) must lead the automatic list, then
	// the best accurate candidate from a fallback source.
	first := byID[resp.Recommended[0]]
	if first.Source != sourceHeima || first.Title != "流浪地球.2019.1080p.BluRay.x264.mkv" || !first.Accurate {
		t.Errorf("unexpected first recommendation: %+v", first)
	}
	if len(resp.Recommended) < 2 {
		t.Fatalf("expected fallback recommendation, got %v", resp.Recommended)
	}
	second := byID[resp.Recommended[1]]
	if second.Source == sourceHeima {
		t.Errorf("second recommendation should come from a fallback source, got %+v", second)
	}
	// Heima's sequel must not be marked accurate nor recommended.
	for _, id := range resp.Recommended {
		if byID[id].ID == "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" {
			t.Error("sequel 流浪地球2 must not be recommended for 流浪地球")
		}
	}
	// All 3 sources should have succeeded.
	for _, s := range resp.Sources {
		if !s.OK {
			t.Errorf("source %s failed: %+v", s.ID, s)
		}
	}
	if resp.Notice != "" {
		t.Errorf("unexpected notice when primary source worked: %q", resp.Notice)
	}

	// Auto selection and manual selection.
	query, autoCands, err := engine.CandidatesForJob(resp.SearchID, "", true)
	if err != nil || query != "流浪地球" || len(autoCands) == 0 || autoCands[0].ID != first.ID || len(autoCands) > 5 {
		t.Fatalf("auto selection: query=%q n=%d err=%v", query, len(autoCands), err)
	}
	manualID := byID[resp.Recommended[1]].ID
	_, manual, err := engine.CandidatesForJob(resp.SearchID, manualID, false)
	if err != nil || len(manual) == 0 || manual[0].ID != manualID {
		t.Fatalf("manual selection did not put selected candidate first: %+v err=%v", manual, err)
	}

	// Primary blocked: fallback source supplies the list and the notice says so.
	blockHeima = true
	resp2, err := engine.Search(context.Background(), "流浪地球")
	if err != nil {
		t.Fatal(err)
	}
	if len(resp2.Recommended) == 0 || len(resp2.Candidates) == 0 {
		t.Fatal("fallback search returned nothing")
	}
	if !strings.Contains(resp2.Notice, "已自动从备用片源找到结果") {
		t.Errorf("notice = %q", resp2.Notice)
	}
	byID2 := map[string]Candidate{}
	for _, c := range resp2.Candidates {
		byID2[c.ID] = c
	}
	if byID2[resp2.Recommended[0]].Source == sourceHeima {
		t.Error("blocked primary source must not supply recommendations")
	}
	blocked := false
	for _, s := range resp2.Sources {
		if s.ID == sourceHeima && s.Blocked && !s.OK {
			blocked = true
		}
	}
	if !blocked {
		t.Errorf("expected blocked heima status: %+v", resp2.Sources)
	}
}

func TestSearchEngineNoResultsAndExpiry(t *testing.T) {
	emptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><head><title>no results</title></head><body>nothing here</body></html>`))
	}))
	defer emptySrv.Close()
	cfg := Config{
		HeimaBaseURL: emptySrv.URL, HeimaSearchPath: "/search?keyword={query}",
		BitsearchBaseURL: emptySrv.URL, BitsearchSearchPath: "/search?q={query}",
		NyaaBaseURL: emptySrv.URL, NyaaSearchPath: "/?q={query}",
		SourceTimeout: 2 * time.Second, MaxAttempts: 3, MaxSearchResults: 5, SearchCacheTTL: time.Minute,
	}
	engine := NewSearchEngine(cfg)
	resp, err := engine.Search(context.Background(), "不存在的电影")
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Candidates) != 0 || len(resp.Recommended) != 0 || !strings.Contains(resp.Notice, "没有找到") {
		t.Fatalf("unexpected empty response: %+v", resp)
	}
	if _, _, err := engine.CandidatesForJob(resp.SearchID, "", true); err == nil {
		t.Error("auto job without recommendation must fail")
	}
	if _, _, err := engine.CandidatesForJob("missing", "", true); err == nil {
		t.Error("unknown search id must fail")
	} else if se, ok := err.(*SelectionError); !ok || se.Code != "search_expired" {
		t.Errorf("unexpected error for expired search: %#v", err)
	}
}

func TestSearchEngineAllSourcesFail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	cfg := Config{
		HeimaBaseURL: srv.URL, HeimaSearchPath: "/search?keyword={query}",
		BitsearchBaseURL: srv.URL, BitsearchSearchPath: "/search?q={query}",
		NyaaBaseURL: srv.URL, NyaaSearchPath: "/?q={query}",
		SourceTimeout: 2 * time.Second, MaxAttempts: 3, MaxSearchResults: 5, SearchCacheTTL: time.Minute,
	}
	engine := NewSearchEngine(cfg)
	resp, err := engine.Search(context.Background(), "流浪地球")
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Candidates) != 0 || !strings.Contains(resp.Notice, "都连不上") {
		t.Errorf("unexpected response: %+v", resp)
	}
	for _, s := range resp.Sources {
		if s.OK {
			t.Errorf("source %s should have failed", s.ID)
		}
	}
}

func TestHeimaooLetschaChallengeAndLayout(t *testing.T) {
	const q = "后会友期"
	const hashNew = "13661A5A52CCCE97AEC6DE5F5A5ADEA0CA560DFE"
	const hashOld = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	homeHTML := `<!DOCTYPE html><html><head><title>黑马磁力</title></head><body><form action="/search" method="get"><input name="keyword"></form></body></html>`
	challengeHTML := `<!DOCTYPE html><html><head><title>安全验证</title><script src="/letscha/challenge.min.js"></script></head><body>
<form class="o" action="/challenge" method="post" data-auto="true">
<input type="hidden" name="r" value="R-TOKEN"><input type="hidden" name="challenge" value="CH-TOKEN">
<input type="hidden" name="csrf" value="CSRF-TOKEN"><input type="hidden" name="response"></form></body></html>`
	searchHTML := `<!DOCTYPE html><html><head><title>后会友期 - 磁力链接与种子 - 黑马磁力</title></head><body>
<ul class="list-unstyled" style="margin-top: 15px;">
<li><a class="result-resource-title common-link" href="/detail/68F5C/new" target="_blank">【更多高清影视请访问 www.0*T*.c*m】<span class="highlight">后会友期</span>[第19-20集][国语配音+中文字幕].I.Miss.You.S01.2026.1080p.MGTV.WEB-DL.H265.AAC-DeePTV</a></li>
<li class="result-resource-meta-info"> 文件大小:&nbsp;<span class="result-resource-meta-info-value">3.26 GB</span> 文件数量:&nbsp;<span class="result-resource-meta-info-value">5</span> 收录时间:&nbsp;<span class="result-resource-meta-info-value">2026-12-25 13:56:45</span></li>
<li class="result-resource-file"><span>后会友期.I.Miss.You.S01E19.2026.1080p.MGTV.WEB-DL.H265.AAC-DeePTV.mkv</span><span class="result-resource-file-size">1.65 GB</span></li>
</ul>
<ul class="list-unstyled" style="margin-top: 15px;">
<li><a class="result-resource-title common-link" href="/detail/old" target="_blank">【更多高清影视请访问 www.2*T*.c*m】后会友期 20261126期 4K</a></li>
<li class="result-resource-meta-info"> 文件大小:&nbsp;<span class="result-resource-meta-info-value">6.00 GB</span> 文件数量:&nbsp;<span class="result-resource-meta-info-value">1</span> 收录时间:&nbsp;<span class="result-resource-meta-info-value">2026-11-27 09:00:00</span></li>
</ul>
<script src="/letscha/challenge.min.js"></script></body></html>`
	detailHTML := func(hash, name string) string {
		return `<!DOCTYPE html><html><head><title>` + name + ` - 黑马磁力</title></head><body><a href="magnet:?xt=urn:btih:` + hash + `&dn=` + name + `&tr=tracker.example">磁力链接</a></body></html>`
	}
	var mu sync.Mutex
	challengePosts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.SetCookie(w, &http.Cookie{Name: "JSESSIONID", Value: "sess-1", Path: "/"})
			_, _ = w.Write([]byte(homeHTML))
		case "/search":
			js, err := r.Cookie("JSESSIONID")
			if err != nil || js.Value != "sess-1" {
				http.Redirect(w, r, "/", http.StatusFound)
				return
			}
			cl, err := r.Cookie("LETSCHA_CLEARANCE")
			if err != nil || cl.Value != "cleared" {
				http.Redirect(w, r, "/challenge?r=R-TOKEN", http.StatusFound)
				return
			}
			if r.URL.Query().Get("keyword") != q {
				t.Errorf("keyword = %q, want %q", r.URL.Query().Get("keyword"), q)
			}
			_, _ = w.Write([]byte(searchHTML))
		case "/challenge":
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(challengeHTML))
				return
			}
			if r.Method != http.MethodPost {
				http.Error(w, "method", http.StatusMethodNotAllowed)
				return
			}
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			if r.PostForm.Get("r") != "R-TOKEN" || r.PostForm.Get("challenge") != "CH-TOKEN" ||
				r.PostForm.Get("csrf") != "CSRF-TOKEN" || r.PostForm.Get("response") != "complete" {
				http.Error(w, "bad challenge response", http.StatusForbidden)
				return
			}
			mu.Lock()
			challengePosts++
			mu.Unlock()
			http.SetCookie(w, &http.Cookie{Name: "LETSCHA_CLEARANCE", Value: "cleared", Path: "/"})
			http.Redirect(w, r, "/search?keyword="+url.QueryEscape(q), http.StatusSeeOther)
		case "/detail/68F5C/new":
			if cl, err := r.Cookie("LETSCHA_CLEARANCE"); err != nil || cl.Value != "cleared" {
				http.Redirect(w, r, "/challenge?r=R-TOKEN", http.StatusFound)
				return
			}
			_, _ = w.Write([]byte(detailHTML(hashNew, "new")))
		case "/detail/old":
			if cl, err := r.Cookie("LETSCHA_CLEARANCE"); err != nil || cl.Value != "cleared" {
				http.Redirect(w, r, "/challenge?r=R-TOKEN", http.StatusFound)
				return
			}
			_, _ = w.Write([]byte(detailHTML(hashOld, "old")))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	src, err := NewHeimaSource(SourceConfig{BaseURL: srv.URL, SearchPath: "/search?keyword={query}", Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	cands, err := src.Search(context.Background(), q)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(cands) != 2 {
		t.Fatalf("got %d candidates, want 2: %+v", len(cands), cands)
	}
	byHash := map[string]Candidate{}
	for _, c := range cands {
		byHash[c.ID] = c
	}
	latest, ok := byHash[hashNew]
	if !ok {
		t.Fatalf("missing latest candidate: %+v", cands)
	}
	wantTitle := "后会友期 [第19-20集][国语配音+中文字幕].I.Miss.You.S01.2026.1080p.MGTV.WEB-DL.H265.AAC-DeePTV"
	if latest.Title != wantTitle {
		t.Errorf("title = %q, want %q", latest.Title, wantTitle)
	}
	if latest.Published != "2026-12-25" || latest.SizeBytes < 3_000_000_000 {
		t.Errorf("unexpected meta: %+v", latest)
	}
	if !strings.Contains(latest.Magnet, "tracker.example") {
		t.Errorf("detail magnet lost tracker: %s", latest.Magnet)
	}
	old, ok := byHash[hashOld]
	if !ok || old.Title != "后会友期 20261126期 4K" || old.Published != "2026-11-27" {
		t.Errorf("unexpected second candidate: %+v", old)
	}
	mu.Lock()
	posts := challengePosts
	mu.Unlock()
	if posts == 0 {
		t.Error("challenge POST was never sent")
	}
}

func TestEnrichMagnetKeepsOriginalEncodingAndAddsTrackers(t *testing.T) {
	raw := "magnet:?xt=urn:btih:13661A5A52CCCE97AEC6DE5F5A5ADEA0CA560DFE"
	got := enrichMagnet(raw, "【更多高清影视请访问 www.0BT9.com】后会友期 [第19-20集] 1080p")
	if !strings.HasPrefix(got, raw) {
		t.Fatalf("original magnet prefix changed: %s", got)
	}
	if strings.Contains(got, "urn%3Abtih") || !strings.Contains(got, "dn=%E5%90%8E%E4%BC%9A%E5%8F%8B%E6%9C%9F") {
		t.Fatalf("unexpected dn encoding: %s", got)
	}
	if strings.Count(got, "&tr=") < 10 {
		t.Fatalf("trackers were not appended: %s", got)
	}
	m, hash, dn, _, ok := parseMagnet(got)
	if !ok || hash != "13661A5A52CCCE97AEC6DE5F5A5ADEA0CA560DFE" || dn != "后会友期 [第19-20集] 1080p" {
		t.Fatalf("enriched magnet did not parse: ok=%v hash=%q dn=%q m=%q", ok, hash, dn, m)
	}
	withTrackers := "magnet:?xt=urn:btih:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA&dn=test&tr=udp%3A%2F%2Ftracker.example%3A1337%2Fannounce"
	if again := enrichMagnet(withTrackers, "流浪地球"); again != withTrackers {
		t.Fatalf("magnet with dn and trackers should be untouched, got %s", again)
	}
}
