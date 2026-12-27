package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestIsAdultText(t *testing.T) {
	blocked := []string{
		"【AI成人短爽剧▶手机搜228819.xyz下载】国产综艺《后会友期》20261203第8期（下）1080P",
		"【成人抖音APP_手机搜WWW.6C6C.LOL下载】国产综艺《后会友期》20261126第7期（上）",
		"668800.xyz 大学室友性感靓丽的漂亮女友假期男友回家后无聊约我一起K哥，玩嘿后带到酒店顺利干了她,抓住机会连肏了2次!",
		"美女上门服务 同城约炮",
		"无码流出 巨乳人妻",
		"Big.Tits.MILF.Gets.A.Blowjob.1080p",
		"Some.XXX.Porn.2026.720p",
		"OnlyFans.Leak.2026",
		"jav uncensored",
		"Hot.sex.tape",
		"成人视频",
	}
	for _, title := range blocked {
		if !IsAdultText(title) {
			t.Errorf("IsAdultText(%q) = false, want true", title)
		}
	}

	allowed := []string{
		"后会友期 20261210期上 4K",
		"流浪地球.2019.1080p.BluRay.x264.mkv",
		"The Matrix (1999) 1080p",
		"Sex Education S01E01 1080p",
		"The Naked Gun 1988",
		"色，戒 2007",
		"Java片段教学",
		"疯狂动物城",
		"庆余年 第2季 第03集",
	}
	for _, title := range allowed {
		if IsAdultText(title) {
			t.Errorf("IsAdultText(%q) = true, want false", title)
		}
	}
}

func TestAdultQueryIsRejected(t *testing.T) {
	engine := NewSearchEngine(Config{SourceTimeout: time.Second, MaxSearchResults: 10, SearchCacheTTL: time.Minute})
	for _, q := range []string{"成人视频", "porn", "约炮"} {
		if _, err := engine.Search(context.Background(), q); err == nil {
			t.Errorf("Search(%q) should be rejected", q)
		} else {
			var se *SelectionError
			if !errors.As(err, &se) || se.Code != "blocked_content" || se.Status != 400 {
				t.Errorf("Search(%q) error = %#v, want blocked_content 400", q, err)
			}
		}
	}
}

type staticSource struct {
	id, label string
	cands     []Candidate
}

func (s staticSource) ID() string    { return s.id }
func (s staticSource) Label() string { return s.label }
func (s staticSource) Search(context.Context, string) ([]Candidate, error) {
	return append([]Candidate(nil), s.cands...), nil
}

func candidateWithHash(hash, title, dn string) Candidate {
	magnet := "magnet:?xt=urn:btih:" + hash + "&dn=" + strings.ReplaceAll(dn, " ", "+")
	return Candidate{ID: hash, Title: title, Magnet: magnet, SizeBytes: 2 << 30}
}

func TestSearchFiltersAdultTitlesAndAdultMagnetNames(t *testing.T) {
	cleanHash := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	adultTitleHash := "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
	adultDnHash := "CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"
	src := staticSource{
		id: sourceBitsearch, label: "备用片源",
		cands: []Candidate{
			candidateWithHash(cleanHash, "流浪地球.2019.1080p.BluRay.x264.mkv", "流浪地球.2019.1080p.BluRay.x264.mkv"),
			candidateWithHash(adultTitleHash, "【AI成人短爽剧▶手机搜228819.xyz下载】流浪地球 4K", "流浪地球 4K"),
			candidateWithHash(adultDnHash, "流浪地球 2019 4K", "XXX Adult Video 1080p"),
		},
	}
	engine := NewSearchEngine(Config{SourceTimeout: time.Second, MaxSearchResults: 10, SearchCacheTTL: time.Minute})
	engine.sources = []Source{src}

	resp, err := engine.Search(context.Background(), "流浪地球")
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Candidates) != 1 || resp.Candidates[0].ID != cleanHash {
		t.Fatalf("adult candidates were not filtered: %+v", resp.Candidates)
	}
	if len(resp.Recommended) != 1 || resp.Recommended[0] != cleanHash {
		t.Fatalf("adult candidates leaked into recommendations: %+v", resp.Recommended)
	}
}

func TestSearchHidesAdultOnlyResults(t *testing.T) {
	hash := "DDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDD"
	engine := NewSearchEngine(Config{SourceTimeout: time.Second, MaxSearchResults: 10, SearchCacheTTL: time.Minute})
	engine.sources = []Source{staticSource{
		id: sourceBitsearch, label: "备用片源",
		cands: []Candidate{candidateWithHash(hash, "后会友期 成人版 约炮", "后会友期")},
	}}
	resp, err := engine.Search(context.Background(), "后会友期")
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Candidates) != 0 || len(resp.Recommended) != 0 {
		t.Fatalf("adult-only results should be hidden: %+v", resp)
	}
	if !strings.Contains(resp.Notice, "没有找到") {
		t.Errorf("unexpected notice: %q", resp.Notice)
	}
}

func TestFollowAddRejectsAdultName(t *testing.T) {
	m := NewFollowManager(Config{}, nil, nil, nil, t.TempDir())
	if _, err := m.AddFollow("成人视频"); err == nil {
		t.Fatal("adult follow name should be rejected")
	} else {
		var se *SelectionError
		if !errors.As(err, &se) || se.Code != "blocked_content" {
			t.Fatalf("unexpected error: %#v", err)
		}
	}
	if got := len(m.ListFollows()); got != 0 {
		t.Fatalf("adult follow was saved: %d follows", got)
	}
}

func TestCheckResolvedContentRejectsAdultAdFiles(t *testing.T) {
	mk := func(names ...string) XResolution {
		r := XResolution{}
		for _, n := range names {
			sz := int64(2 * 1024 * 1024 * 1024)
			r.Resources = append(r.Resources, XResource{Name: n, SizeBytes: &sz})
		}
		return r
	}
	res := mk("流浪地球.2019.1080p.mkv", "同城约炮.png", "美女上门服务.png")
	if allow, _, _ := CheckResolvedContent(ParseQuery("流浪地球"), res); allow {
		t.Fatal("resolved files with adult ad names should be rejected")
	}
	res = mk("The.Naked.Gun.1988.1080p.BluRay.mkv")
	if allow, reason, _ := CheckResolvedContent(ParseQuery("The Naked Gun"), res); !allow {
		t.Fatalf("legitimate title was rejected: %s", reason)
	}
}
