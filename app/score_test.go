package main

import (
	"strings"
	"testing"
)

func TestParseSize(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"2.4 GB", int64(2576980377)},
		{"文件大小：700 MB 收录时间", 700 * 1024 * 1024},
		{"1,5 GB", int64(1610612736)},
		{"17.5 GiB", int64(18790481920)},
		{"no size here", 0},
	}
	for _, c := range cases {
		if got := ParseSize(c.in); got != c.want {
			t.Errorf("ParseSize(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestScoreTitleChinese(t *testing.T) {
	q := ParseQuery("流浪地球")
	cases := []struct {
		title    string
		accurate bool
		junk     bool
		sequel   bool
		min, max float64
	}{
		{"流浪地球.2019.1080p.BluRay.x264.mkv", true, false, false, 0.99, 1.0},
		{"[DBD-Raws][4K_HDR][流浪地球/The Wandering Earth][2160P][HEVC][MKV]", true, false, false, 0.99, 1.0},
		{"流浪地球2.2023.2160p.WEB-DL.H265.mkv", false, false, true, 0.45, 0.55},
		{"[DBD-Raws][4K_HDR][流浪地球2/The Wandering Earth Ⅱ][2160P]", false, false, true, 0.45, 0.55},
		{"流浪地球前传.2024.1080p.mp4", false, false, true, 0.45, 0.55},
		{"流浪地球Ⅱ.4K.mp4", false, false, true, 0.45, 0.55},
		{"流浪地球II.1080p.mp4", false, false, true, 0.45, 0.55},
		{"流浪地球s02.1080p.mp4", false, false, true, 0.45, 0.55},
		{"流浪地球 飞驰人生 疯狂的外星人 2019贺岁新片合集", false, false, false, 0, 0.6},
		{"流浪地球 飞驰人生.2019.1080p.mp4", false, false, false, 0, 0.69},
		{"流浪地球 2019 电影 国语中字 高清", true, false, false, 0.99, 1.0},
		{"流浪地球-国语4K(限免).qsv.flv.mp4", false, true, false, 0, 1},
		{"流浪地球 预告片 1080p.mp4", false, true, false, 0, 1},
		{"流浪地球.TS", false, true, false, 0, 1},
		{"流浪地球 原声带 OST", false, true, false, 0, 1},
		{"流浪地球.2019.1080p.BluRay.x264-CMCT.mkv", true, false, false, 0.99, 1.0},
		{"The Wandering Earth 2019 1080p", false, false, false, 0, 0.2},
	}
	for _, c := range cases {
		got := ScoreTitle(q, c.title)
		if got.Accurate != c.accurate || got.Junk != c.junk || got.Sequel != c.sequel || got.Match < c.min || got.Match > c.max {
			t.Errorf("ScoreTitle(流浪地球, %q) = %+v, want accurate=%v junk=%v sequel=%v match in [%v,%v]", c.title, got, c.accurate, c.junk, c.sequel, c.min, c.max)
		}
	}
}

func TestScoreTitleChineseWithYear(t *testing.T) {
	q := ParseQuery("流浪地球 2019")
	if got := ScoreTitle(q, "流浪地球.2019.1080p.BluRay.mkv"); !got.Accurate {
		t.Errorf("expected accurate match, got %+v", got)
	}
	if got := ScoreTitle(q, "流浪地球2.2023.2160p.WEB-DL.mkv"); got.Accurate {
		t.Errorf("sequel with another year must not be accurate, got %+v", got)
	}

	// A different film with merely similar Chinese characters must stay low.
	q2 := ParseQuery("哪吒之魔童降世")
	if got := ScoreTitle(q2, "哪吒之魔童闹海.2025.1080p.mp4"); got.Accurate || got.Match > 0.6 {
		t.Errorf("different film scored too high: %+v", got)
	}
}

func TestScoreTitleEnglish(t *testing.T) {
	q := ParseQuery("The Matrix")
	cases := []struct {
		title    string
		accurate bool
		sequel   bool
		min, max float64
	}{
		{"Matrix - The Matrix (1999)", true, false, 0.99, 1.0},
		{"The Matrix (1999) [1080p] [BluRay]", true, false, 0.99, 1.0},
		{"The.Matrix.1999.1080p.BluRay.x264-RARBG", true, false, 0.99, 1.0},
		{"The Matrix Reloaded (2003) [1080p]", false, true, 0.5, 0.65},
		{"The Matrix Resurrections (2021) [1080p]", false, true, 0.5, 0.65},
		{"The Matrix 2 1080p", false, true, 0.45, 0.55},
		{"The Matrix 1-4 Pack 1999-2021 REMASTERED 1080p", false, true, 0.3, 0.65},
		{"Matrix Reloaded 1080p", false, false, 0.25, 0.4},
		{"Some Other Film 2020 1080p", false, false, 0, 0.1},
	}
	for _, c := range cases {
		got := ScoreTitle(q, c.title)
		if got.Accurate != c.accurate || got.Sequel != c.sequel || got.Match < c.min || got.Match > c.max {
			t.Errorf("ScoreTitle(The Matrix, %q) = %+v, want accurate=%v sequel=%v match in [%v,%v]", c.title, got, c.accurate, c.sequel, c.min, c.max)
		}
	}

	qy := ParseQuery("The Matrix 1999")
	if got := ScoreTitle(qy, "The Matrix Reloaded (2003) 1080p"); got.Accurate {
		t.Errorf("sequel with wrong year must not be accurate: %+v", got)
	}
	if got := ScoreTitle(qy, "The Matrix (1999) 1080p"); !got.Accurate {
		t.Errorf("expected accurate match with year, got %+v", got)
	}
}

func TestCheckResolvedContent(t *testing.T) {
	res := func(names ...string) XResolution {
		r := XResolution{Resources: []XResource{}}
		for _, n := range names {
			sz := int64(2 * 1024 * 1024 * 1024)
			r.Resources = append(r.Resources, XResource{Name: n, SizeBytes: &sz})
		}
		return r
	}
	cases := []struct {
		query string
		res   XResolution
		allow bool
	}{
		{"流浪地球", res("流浪地球.2019.1080p.BluRay.mkv"), true},
		{"流浪地球", res("流浪地球2.2023.2160p.mkv"), false},
		{"流浪地球", res("流浪地球.2019.1080p.mkv", "预告片.mp4"), true},
		{"流浪地球", res("流浪地球.预告片.1080p.mp4"), false},
		{"流浪地球", res("The.Wandering.Earth.2019.1080p.BluRay.mkv"), true}, // cross-script alias
		{"流浪地球", res("video.mp4"), true},                                 // no title info
		{"流浪地球", res("其他电影.2020.1080p.mkv"), false},
		{"The Matrix", res("The.Matrix.1999.1080p.BluRay.mkv"), true},
		{"The Matrix", res("The.Matrix.Reloaded.2003.1080p.BluRay.mkv"), false},
		{"The Matrix", res("黑客帝国.1999.1080p.mkv"), true}, // cross-script alias
		{"The Matrix", res("Some.Other.Film.2020.1080p.mkv"), false},
		{"The Matrix", res("BDMV/index.bdmv", "BDMV/STREAM/00000.m2ts"), true},
		{"后会友期", res(
			"【更多高清影视请访问 www.0BT9.com】后会友期[第19-20集][国语配音+中文字幕].I.Miss.You.S01.2026.1080p.MGTV.WEB-DL.H265.AAC-DeePTV",
			"后会友期.I.Miss.You.S01E19.2026.1080p.MGTV.WEB-DL.H265.AAC-DeePTV.mkv",
			"后会友期.I.Miss.You.S01E20.2026.1080p.MGTV.WEB-DL.H265.AAC-DeePTV.mkv",
			"更多电视剧集首发下载请访问 高清剧集网官网（www.BPHDTV.com）.png",
		), true},
	}
	for _, c := range cases {
		allow, reason, _ := CheckResolvedContent(ParseQuery(c.query), c.res)
		if allow != c.allow {
			t.Errorf("CheckResolvedContent(%q, %v) allow=%v reason=%q, want allow=%v", c.query, c.res.Resources, allow, reason, c.allow)
		}
	}
}

func TestQualityTagsAndScore(t *testing.T) {
	tags := strings.Join(QualityTags("流浪地球.2019.2160p.BluRay.x265.中字.mkv", 12*1024*1024*1024), ",")
	for _, want := range []string{"4K", "蓝光", "H.265", "中字"} {
		if !strings.Contains(tags, want) {
			t.Errorf("tags %q missing %q", tags, want)
		}
	}
	if QualityScore("流浪地球.2019.1080p.BluRay.x264.mkv", 4*1024*1024*1024, 10) <= QualityScore("流浪地球.2019.HDCAM.1080p.mp4", 500*1024*1024, 0) {
		t.Error("expected a clean 1080p BluRay to score above a tiny HDCAM release")
	}
}

func TestParseMagnet(t *testing.T) {
	raw := `magnet:?xt=urn:btih:4e2d041396f94c562a71a8313d458ec711dd922b&amp;dn=The+Matrix+%281999%29&amp;tr=udp%3A%2F%2Ftracker.example%3A1337%2Fannounce&amp;xl=2147483648`
	m, hash, dn, size, ok := parseMagnet(raw)
	if !ok {
		t.Fatal("parseMagnet failed")
	}
	if hash != "4E2D041396F94C562A71A8313D458EC711DD922B" {
		t.Errorf("hash = %s", hash)
	}
	if dn != "The Matrix (1999)" {
		t.Errorf("dn = %q", dn)
	}
	if size != 2147483648 {
		t.Errorf("size = %d", size)
	}
	// The original encoding must be preserved: UGREEN Xunlei mis-parses a
	// re-encoded xt=urn%3Abtih%3A URI and creates a stuck task.
	if !strings.HasPrefix(m, "magnet:?xt=urn:btih:4e2d041396f94c562a71a8313d458ec711dd922b&dn=The+Matrix+%281999%29") {
		t.Errorf("magnet was re-encoded: %s", m)
	}
	if !strings.Contains(m, "tracker.example") {
		t.Errorf("tracker was lost: %s", m)
	}
	// Base32 infohash should convert to the same 40 hex chars.
	m2, hash2, _, _, ok2 := parseMagnet("magnet:?xt=urn:btih:JZQEEZ6UOR4MVKJUM3IYHNZGGHDZERUL")
	if !ok2 || hash2 == "" || len(hash2) != 40 || m2 == "" {
		t.Errorf("base32 magnet failed: ok=%v hash=%q", ok2, hash2)
	}
	if _, _, _, _, ok := parseMagnet("magnet:?xt=urn:btih:short"); ok {
		t.Error("short infohash must be rejected")
	}
}
