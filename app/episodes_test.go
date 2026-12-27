package main

import (
	"strings"
	"testing"
)

func TestParseEpisode(t *testing.T) {
	cases := []struct {
		title      string
		ok         bool
		season, ep int
		pack       bool
		explicit   bool
		key        string
	}{
		{"庆余年 第二季 第03集 1080p", true, 2, 3, false, true, "s02-e003"},
		{"庆余年2 第03集 1080p", true, 0, 3, false, false, "s00-e003"},
		{"庆余年.S02E03.1080p.WEB-DL", true, 2, 3, false, true, "s02-e003"},
		{"庆余年 EP05 4K", true, 0, 5, false, false, "s00-e005"},
		{"庆余年 第12集", true, 0, 12, false, false, "s00-e012"},
		{"庆余年 第十二集", true, 0, 12, false, false, "s00-e012"},
		{"庆余年 全46集 4K", true, 0, 0, true, false, "s00-pack"},
		{"庆余年 第二季 全集", true, 2, 0, true, true, "s02-pack"},
		{"庆余年 S02 1080p", true, 2, 0, true, true, "s02-pack"},
		{"庆余年 更新至12集 4K", false, 0, 0, false, false, ""},
		{"流浪地球 2019 1080p", false, 0, 0, false, false, ""},
		{"流浪地球 完整版", true, 0, 0, true, false, "s00-pack"},
	}
	for _, c := range cases {
		ref, ok := ParseEpisode(c.title)
		if ok != c.ok {
			t.Errorf("ParseEpisode(%q) ok=%v, want %v (%+v)", c.title, ok, c.ok, ref)
			continue
		}
		if !ok {
			continue
		}
		if ref.Season != c.season || ref.Episode != c.ep || ref.Pack != c.pack || ref.ExplicitSeason != c.explicit || ref.Key != c.key {
			t.Errorf("ParseEpisode(%q) = %+v, want season=%d ep=%d pack=%v explicit=%v key=%s", c.title, ref, c.season, c.ep, c.pack, c.explicit, c.key)
		}
	}
}

func TestStripEpisodeMarkers(t *testing.T) {
	got := stripEpisodeMarkers("庆余年 第二季 第03集 S02E04 1080p WEB-DL")
	if strings.Contains(got, "第二季") || strings.Contains(got, "第03集") || strings.Contains(got, "S02E04") {
		t.Errorf("markers were not stripped: %q", got)
	}
	if !strings.Contains(got, "庆余年") || !strings.Contains(got, "1080p") {
		t.Errorf("series name or quality tag was lost: %q", got)
	}
}

func TestScoreTitleIgnoresEpisodeMarkersForExtraCJK(t *testing.T) {
	q := ParseQuery("庆余年")
	for _, title := range []string{
		"庆余年 第二季 第03集 1080p",
		"庆余年 第12集 4K",
		"庆余年 更新至12集",
		"庆余年 全46集 4K",
	} {
		got := ScoreTitle(q, title)
		if !got.Accurate || got.Junk {
			t.Errorf("ScoreTitle(%q, %q) = %+v, want accurate non-junk", q.Raw, title, got)
		}
	}
	// A real second film name must still be penalised.
	if got := ScoreTitle(q, "庆余年 飞驰人生 1080p"); got.Accurate {
		t.Errorf("title containing another film should not be accurate: %+v", got)
	}
}

func followCand(hash, source, title string, score float64) Candidate {
	c := candFor(hash, source, title)
	c.Score = score
	c.Match = 1
	c.Accurate = true
	return c
}

func TestBuildFollowTargetsGroupsEpisodesAndPrefersSingles(t *testing.T) {
	cands := []Candidate{
		followCand(makeHash('1'), sourceHeima, "庆余年 第二季 第01集 4K", 0.99),
		followCand(makeHash('2'), sourceBitsearch, "庆余年 第二季 第01集 1080p", 0.95),
		followCand(makeHash('3'), sourceHeima, "庆余年 第二季 第02集 4K", 0.98),
		followCand(makeHash('4'), sourceNyaa, "庆余年 第二季 第03集 1080p", 0.90),
		followCand(makeHash('5'), sourceBitsearch, "庆余年 全46集 4K", 0.99),
		followCand(makeHash('6'), sourceBitsearch, "庆余年 更新至12集 4K", 0.99),
		followCand(makeHash('7'), sourceHeima, "庆余年 发布会 花絮", 0.99),
	}
	targets := BuildFollowTargets("庆余年", cands)
	if len(targets) != 3 {
		t.Fatalf("got %d targets (want 3 singles, no pack): %+v", len(targets), targets)
	}
	wantKeys := []string{"s02-e001", "s02-e002", "s02-e003"}
	for i, want := range wantKeys {
		if targets[i].Key != want {
			t.Errorf("target[%d].Key = %s, want %s", i, targets[i].Key, want)
		}
	}
	if len(targets[0].Candidates) != 2 || targets[0].Candidates[0].ID != makeHash('1') || targets[0].Candidates[1].ID != makeHash('2') {
		t.Errorf("episode 1 should contain both releases sorted by score: %+v", targets[0].Candidates)
	}
	if len(targets[0].Recommended) != 2 || targets[0].Recommended[0] != makeHash('1') {
		t.Errorf("recommended = %v", targets[0].Recommended)
	}
	if targets[0].Label != "第2季 第1集" {
		t.Errorf("label = %q", targets[0].Label)
	}
}

func TestBuildFollowTargetsSeasonNormalization(t *testing.T) {
	cands := []Candidate{
		followCand(makeHash('a'), sourceHeima, "庆余年2 第03集 4K", 0.99),
		followCand(makeHash('b'), sourceBitsearch, "庆余年 第二季 第04集 1080p", 0.96),
		followCand(makeHash('c'), sourceBitsearch, "庆余年 第三季 第01集 1080p", 0.97),
		followCand(makeHash('d'), sourceNyaa, "庆余年 S02E05 1080p", 0.92),
	}
	targets := BuildFollowTargets("庆余年 第二季", cands)
	if len(targets) != 3 {
		t.Fatalf("got %d targets, want 3: %+v", len(targets), targets)
	}
	got := []string{}
	for _, tg := range targets {
		got = append(got, tg.Key+"|"+tg.Label)
	}
	want := []string{"s02-e003|第2季 第3集", "s02-e004|第2季 第4集", "s02-e005|第2季 第5集"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("targets = %v, want %v", got, want)
		}
	}
}

func TestBuildFollowTargetsPackOnly(t *testing.T) {
	cands := []Candidate{
		followCand(makeHash('e'), sourceHeima, "庆余年 全46集 4K", 0.99),
		followCand(makeHash('f'), sourceBitsearch, "庆余年 更新至20集", 0.99),
	}
	targets := BuildFollowTargets("庆余年", cands)
	if len(targets) != 1 || targets[0].Key != "s00-pack" || !targets[0].Pack {
		t.Fatalf("unexpected pack targets: %+v", targets)
	}
}
