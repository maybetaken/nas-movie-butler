package main

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var (
	sizeRe        = regexp.MustCompile(`(?i)(\d+(?:[.,]\d+)?)\s*(tib|tb|gib|gb|mib|mb|kib|kb|b)\b`)
	yearRe        = regexp.MustCompile(`(?:^|[^\d])((?:19|20)\d{2})(?:[^\d]|$)`)
	videoExtRe    = regexp.MustCompile(`(?i)\.(mp4|mkv|avi|mov|wmv|flv|rmvb|rm|ts|m2ts|m4v|mpg|mpeg|webm|vob|iso|bdmv|mkv3d)$`)
	junkExtRe     = regexp.MustCompile(`(?i)\.(srt|ass|ssa|sub|idx|sup|vtt|txt|nfo|jpg|jpeg|png|gif|webp|pdf|epub|mobi|exe|apk|msi|bat|cmd|url|lnk)$`)
	proprietaryRe = regexp.MustCompile(`(?i)\.(qsv|kux|qlv)(?:[.\s_-]|$)`)
	seasonRe      = regexp.MustCompile(`^s\d{1,2}`)
	sitePrefixRe  = regexp.MustCompile(`(?i)^(\s*\[[a-z0-9-]+(?:\.[a-z0-9-]+)+\]\s*)+`)
	// Chinese-bracket ad tags use masked domains, so match on the promo wording
	// instead of requiring a literal URL.
	leadingAdPrefixRe = regexp.MustCompile(`(?i)^(?:\s*【[^】]*(?:访问|手机搜|手机看|扫码|官网|www\.|https?://|\bapp\b|直播|免费看|下载|短爽剧|高清影视)[^】]*】\s*)+`)
	releaseTagRe      = regexp.MustCompile(`(?i)\b(2160p|1080p|1080i|720p|576p|480p|4k|uhd|hdr10\+?|hdr|dv|dolby[ ._-]?vision|bluray|blu-ray|bdrip|brrip|bdremux|remux|web-?dl|webrip|web|hdtv|hdrip|dvdrip|dvdscr|hdcam|hdts|hdtc|x264|x265|h\.?264|h\.?265|hevc|avc|av1|xvid|divx|aac|ac3|eac3|dts(?:-hd)?|truehd|atmos|flac|mp3|ddp?5\.?1|5\.1|7\.1|2\.0|10bit|8bit|hq|hc)\b`)
	tokenSplitRe      = regexp.MustCompile(`[^\p{L}\p{N}]+`)
	episodeRe         = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:s\d{1,2}(?:e\d{1,3})?|e\d{2,3}|ep\d{1,3}|第\d+[集季话話]|全\d+集|complete)(?:[^a-z0-9]|$)`)
)

var junkPhrases = []string{
	"预告片", "预告", "花絮", "幕后", "解说", "影评", "速看", "混剪", "精彩片段", "片段",
	"枪版", "抢先版", "抢先", "偷拍", "盗摄", "tc版", "ts版", "cam版", "抢先观看",
	"原声带", "主题曲", "片尾曲", "插曲", "片花", "拍摄现场", "开机仪式",
	"trailer", "teaser", "featurette", "sample", "soundtrack", "ost", "camrip", "hdcam", "hdts", "hdtc", "telesync", "telecine", "cam/ts",
}

var extraSequelWords = map[string]bool{
	"2": true, "3": true, "4": true, "5": true, "6": true, "7": true, "8": true, "9": true,
	"ii": true, "iii": true, "iv": true, "v": true, "vi": true, "vii": true, "viii": true, "ix": true,
	"reloaded": true, "revolutions": true, "resurrections": true, "returns": true, "begins": true,
	"rises": true, "awakens": true, "sequel": true, "part": true, "chapter": true, "forever": true,
}

var stopWords = map[string]bool{"the": true, "a": true, "an": true, "of": true, "and": true, "to": true, "in": true, "on": true}

var sequelCJKPrefixes = []string{
	"前传", "续集", "外传", "后传", "新传",
	"2", "3", "4", "5", "6", "7", "8", "9", "二", "三", "四", "五", "六", "七", "八", "九",
	"ⅰ", "ⅱ", "ⅲ", "ⅳ", "ⅴ", "ⅵ", "ⅶ", "ⅷ", "ⅸ", "ⅹ",
	"ii", "iii", "iv", "vi", "vii", "viii", "ix",
}

var genericNames = map[string]bool{
	"video": true, "movie": true, "film": true, "download": true, "index": true, "stream": true,
	"main": true, "title": true, "disc": true, "disk": true, "bdmv": true, "clip": true,
	"full": true, "hd": true, "fhd": true, "uhd": true,
}

type ParsedQuery struct {
	Raw        string
	Compact    string
	Tokens     []string
	Year       int
	HasCJK     bool
	CJKBigrams []string
}

// ParseQuery prepares a search phrase for matching.
func ParseQuery(raw string) ParsedQuery {
	raw = strings.TrimSpace(raw)
	p := ParsedQuery{Raw: raw}
	p.Compact = compactText(raw)
	p.Tokens = titleTokens(raw)
	p.Year = findYear(raw)
	if p.Year > 0 {
		trimmed := make([]string, 0, len(p.Tokens))
		for _, t := range p.Tokens {
			if t != strconv.Itoa(p.Year) {
				trimmed = append(trimmed, t)
			}
		}
		if len(trimmed) > 0 {
			p.Tokens = trimmed
		}
	}
	for _, r := range raw {
		if isCJK(r) {
			p.HasCJK = true
			break
		}
	}
	p.CJKBigrams = cjkBigrams(p.Compact)
	return p
}

func compactText(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		// IsNumber (not just IsDigit) keeps Unicode Roman numerals such as Ⅱ,
		// which are common in Chinese sequel titles.
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
}

func cjkRun(r rune) bool { return unicode.Is(unicode.Han, r) }

func cjkBigrams(compact string) []string {
	runes := []rune(compact)
	var out []string
	for i := 0; i+1 < len(runes); i++ {
		if cjkRun(runes[i]) && cjkRun(runes[i+1]) {
			out = append(out, string(runes[i:i+2]))
		}
	}
	return out
}

func hasCJK(s string) bool {
	for _, r := range s {
		if isCJK(r) {
			return true
		}
	}
	return false
}

func titleTokens(s string) []string {
	s = stripReleaseTags(strings.ToLower(s))
	parts := tokenSplitRe.Split(s, -1)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		if len(p) == 1 && !cjkRun([]rune(p)[0]) {
			continue
		}
		out = append(out, p)
	}
	return out
}

func stripReleaseTags(s string) string {
	// Scene groups are appended as -GROUP after a release tag (x264-RARBG).
	// They are not part of the film title.
	if releaseTagRe.MatchString(s) {
		s = regexp.MustCompile(`(?i)-[a-z0-9@]+$`).ReplaceAllString(strings.TrimSpace(s), "")
	}
	s = strings.ReplaceAll(s, "_", " ")
	s = strings.ReplaceAll(s, ".", " ")
	return releaseTagRe.ReplaceAllString(s, " ")
}

func findYear(s string) int {
	m := yearRe.FindStringSubmatch(s)
	if len(m) < 2 {
		return 0
	}
	y, _ := strconv.Atoi(m[1])
	if y >= 1900 && y <= 2100 {
		return y
	}
	return 0
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func round2(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return float64(int(v*100+0.5)) / 100
}

// MatchResult is the accuracy judgement for one title.
type MatchResult struct {
	Match      float64
	Label      string
	Accurate   bool
	Junk       bool
	JunkReason string
	Sequel     bool
}

var junkTokenSet = map[string]bool{
	"trailer": true, "teaser": true, "featurette": true, "sample": true, "soundtrack": true,
	"cam": true, "camrip": true, "hdcam": true, "hdts": true, "hdtc": true, "ts": true, "tc": true,
	"telesync": true, "telecine": true, "ost": true,
}

// ScoreTitle compares a torrent title with the search phrase. It deliberately
// prefers exact title matches over sequels, cam copies, trailers and unrelated films.
func ScoreTitle(q ParsedQuery, rawTitle string) MatchResult {
	res := MatchResult{}
	lower := strings.ToLower(strings.TrimSpace(rawTitle))
	if lower == "" {
		res.Label = "可能不是这部"
		return res
	}

	// Junk check first: these should never be auto-downloaded.
	for _, phrase := range junkPhrases {
		if strings.Contains(lower, phrase) {
			if phrase == "ost" {
				if !hasWordToken(lower, "ost") {
					continue
				}
			}
			res.Junk = true
			res.JunkReason = "标题看起来是预告、花絮、枪版或原声，不是正片"
			break
		}
	}
	for _, tok := range tokenSplitRe.Split(lower, -1) {
		if junkTokenSet[tok] {
			res.Junk = true
			res.JunkReason = "标题带有预告/枪版/样片标记"
			break
		}
	}
	if junkExtRe.MatchString(lower) {
		res.Junk = true
		res.JunkReason = "看起来是字幕、说明或程序文件，不是视频"
	}
	if proprietaryRe.MatchString(lower) {
		res.Junk = true
		res.JunkReason = "这是专有视频格式，普通播放器可能打不开"
	}

	titleCompact := compactText(rawTitle)
	if titleCompact == "" {
		res.Match = 0
		res.Label = "可能不是这部"
		return res
	}
	qc := q.Compact
	if qc == "" {
		res.Label = "可能不是这部"
		return res
	}

	match := 0.0
	seq := false
	if strings.Contains(titleCompact, qc) {
		match = 1.0
		// Find the occurrence that looks most like the main title (first one).
		idx := strings.Index(titleCompact, qc)
		after := titleCompact[idx+len(qc):]
		if isSequelContinuation(after) {
			seq = true
			match -= 0.5
		}
		// A title that is only the query plus a year is still exact.
		if q.HasCJK && match > 0 {
			// A compilation or a title stuffed with several other film names is
			// not a clean copy of the requested film.
			if isCompilation(rawTitle) && !isCompilation(q.Raw) {
				match -= 0.5
			}
			extra := extraCJKCharacters(rawTitle, qc)
			if extra >= 4 {
				match -= 0.12 * float64(extra)
				if match < 0.3 {
					match = 0.3
				}
			}
		}
	} else if q.HasCJK && len(q.CJKBigrams) > 0 {
		hits := 0
		for _, bg := range q.CJKBigrams {
			if strings.Contains(titleCompact, bg) {
				hits++
			}
		}
		recall := float64(hits) / float64(len(q.CJKBigrams))
		match = recall * 0.66
		if recall >= 0.999 && len(q.CJKBigrams) == 1 && len([]rune(qc)) <= 2 {
			match = 0.9
		}
		// Mixed titles can also match on an English alias.
		if !hasCJK(qc) || recall < 0.5 {
			alt := tokenOverlap(q, titleTokens(rawTitle))
			if alt > match {
				match = alt
			}
		}
	} else {
		match = tokenOverlap(q, titleTokens(rawTitle))
	}

	// Sequel check for tokenized titles whose query appears verbatim but has
	// extra meaningful title words (The Matrix Reloaded vs The Matrix).
	if !q.HasCJK && match >= 0.75 {
		extra := extraTitleTokens(q, titleTokens(rawTitle))
		for _, tok := range extra {
			if extraSequelWords[tok] {
				seq = true
				match -= 0.42
				break
			}
		}
		if len(extra) > 0 && !seq {
			match -= 0.08 * float64(minInt(len(extra), 3))
		}
	}

	// Year mismatch is a strong hint of a remake or a wrong film.
	if q.Year > 0 {
		years := allYears(rawTitle)
		if len(years) > 0 && !containsInt(years, q.Year) {
			match -= 0.2
		}
	}

	if match < 0 {
		match = 0
	}
	if match > 1 {
		match = 1
	}
	res.Match = round2(match)
	res.Sequel = seq
	if res.Junk {
		res.Label = "不是正片"
		res.Accurate = false
		return res
	}
	switch {
	case res.Match >= 0.70:
		res.Label = "高度匹配"
		res.Accurate = true
	case res.Match >= 0.50:
		res.Label = "可能相关"
		res.Accurate = false
	default:
		res.Label = "可能不是这部"
		res.Accurate = false
	}
	return res
}

var releasePrefixRe = regexp.MustCompile(`^(2160p|1080[pi]|720p|576p|480p|360p|4k|uhd|hdr10\+?|hdr|dv|dolby|bluray|blu-ray|bdrip|brrip|remux|bdremux|web-?dl|webrip|web|hdtv|hdrip|dvdrip|x264|x265|h\.?264|h\.?265|hevc|avc|av1|10bit|8bit|aac|ac3|dts|truehd|atmos|flac)`)

// titleModifiers are words commonly added around a film name on Chinese
// torrent sites. They are ignored when judging whether a title contains
// several different film names.
var titleModifiers = []string{
	"中文字幕", "导演剪辑版", "未删减版", "加长版", "修复版", "重制版", "重映版", "收藏版", "典藏版", "完整版", "高清版",
	"普通话", "国语", "粤语", "英语", "原声", "配音", "双语", "国英", "中英", "简繁", "简体", "繁体",
	"中字", "字幕", "高清", "超清", "蓝光", "原盘", "电影", "影片", "正片", "限免", "免费", "在线", "观看", "下载",
	"迅雷", "磁力", "最新", "经典", "热播", "动作", "科幻", "冒险", "灾难", "剧情", "喜剧", "国产", "华语",
	"内地", "大陆", "香港", "台湾", "美国", "英国", "日本", "韩国", "片", "版",
}

// extraCJKCharacters counts CJK characters left after removing the query,
// common release modifiers and punctuation. Four or more usually means the
// title lists another film or a compilation.
func extraCJKCharacters(rawTitle, queryCompact string) int {
	// Season/episode markers are metadata, not extra film names.
	text := compactText(stripEpisodeMarkers(rawTitle))
	if i := strings.Index(text, queryCompact); i >= 0 {
		text = text[:i] + text[i+len(queryCompact):]
	}
	// Drop non-CJK letters/digits that belong to tags, years and aliases.
	var b strings.Builder
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			b.WriteRune(r)
		}
	}
	rest := b.String()
	for _, mod := range titleModifiers {
		rest = strings.ReplaceAll(rest, mod, "")
	}
	return len([]rune(rest))
}

func isCompilation(s string) bool {
	return strings.Contains(s, "合集") || strings.Contains(s, "合辑") || strings.Contains(s, "系列全集")
}

func isSequelContinuation(after string) bool {
	if after == "" {
		return false
	}
	// A four digit year right after the title is not a sequel number.
	if len(after) >= 4 {
		if y, err := strconv.Atoi(after[:4]); err == nil && y >= 1900 && y <= 2100 {
			return false
		}
	}
	// Release tags directly after the title: "流浪地球 2019 1080p" has query
	// "流浪地球 2019" and "1080p" after it, which is not a sequel marker.
	if releasePrefixRe.MatchString(after) {
		return false
	}
	// Season markers such as 流浪地球S02 are not the movie we searched for.
	if seasonRe.MatchString(after) {
		return true
	}
	for _, p := range sequelCJKPrefixes {
		if strings.HasPrefix(after, p) {
			return true
		}
	}
	// "2" right after the title is the most common CJK sequel form.
	r, _ := firstRune(after)
	if r >= '0' && r <= '9' {
		return true
	}
	return false
}

func firstRune(s string) (rune, int) {
	for _, r := range s {
		return r, len(string(r))
	}
	return 0, 0
}

func hasWordToken(s, token string) bool {
	for _, t := range tokenSplitRe.Split(s, -1) {
		if t == token {
			return true
		}
	}
	return false
}

func tokenOverlap(q ParsedQuery, tokens []string) float64 {
	if len(q.Tokens) == 0 {
		return 0
	}
	set := map[string]bool{}
	for _, t := range tokens {
		set[t] = true
	}
	hits := 0
	for _, qt := range q.Tokens {
		if set[qt] {
			hits++
		}
	}
	coverage := float64(hits) / float64(len(q.Tokens))
	if hits == 0 {
		return 0
	}
	if hits == len(q.Tokens) {
		return 1.0
	}
	// Missing a word is a meaningful mismatch: "The Matrix" vs "Matrix Reloaded"
	// should not score as a near match.
	return 0.72 * coverage
}

func extraTitleTokens(q ParsedQuery, tokens []string) []string {
	qset := map[string]bool{}
	for _, t := range q.Tokens {
		qset[t] = true
	}
	extra := []string{}
	for _, t := range tokens {
		if qset[t] || stopWords[t] {
			continue
		}
		if isYearToken(t) {
			continue
		}
		if releaseTagRe.MatchString(t) || junkTokenSet[t] {
			continue
		}
		extra = append(extra, t)
	}
	return extra
}

func isYearToken(t string) bool {
	if len(t) != 4 {
		return false
	}
	v, err := strconv.Atoi(t)
	return err == nil && v >= 1900 && v <= 2100
}

func allYears(s string) []int {
	var out []int
	for _, m := range yearRe.FindAllStringSubmatch(s, -1) {
		y, _ := strconv.Atoi(m[1])
		if y >= 1900 && y <= 2100 && !containsInt(out, y) {
			out = append(out, y)
		}
	}
	return out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ParseSize finds a human readable byte size in free text.
func ParseSize(s string) int64 {
	m := sizeRe.FindStringSubmatch(s)
	if len(m) < 3 {
		return 0
	}
	numStr := strings.ReplaceAll(m[1], ",", ".")
	v, err := strconv.ParseFloat(numStr, 64)
	if err != nil {
		return 0
	}
	mult := float64(1)
	switch strings.ToLower(m[2]) {
	case "tb", "tib":
		mult = 1024 * 1024 * 1024 * 1024
	case "gb", "gib":
		mult = 1024 * 1024 * 1024
	case "mb", "mib":
		mult = 1024 * 1024
	case "kb", "kib":
		mult = 1024
	case "b":
		mult = 1
	}
	return int64(v * mult)
}

// FormatSize renders bytes in the same compact style used by the UI.
func FormatSize(n int64) string {
	if n <= 0 {
		return ""
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
		tb = 1024 * gb
	)
	switch {
	case n >= tb:
		return trimFloat(float64(n)/float64(tb)) + " TB"
	case n >= gb:
		return trimFloat(float64(n)/float64(gb)) + " GB"
	case n >= mb:
		return trimFloat(float64(n)/float64(mb)) + " MB"
	case n >= kb:
		return trimFloat(float64(n)/float64(kb)) + " KB"
	default:
		return strconv.FormatInt(n, 10) + " B"
	}
}

func trimFloat(v float64) string {
	if v >= 100 {
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	if v >= 10 {
		return strconv.FormatFloat(v, 'f', 1, 64)
	}
	return strconv.FormatFloat(v, 'f', 2, 64)
}

// QualityTags derives a short list of human-friendly tags from a torrent title.
func QualityTags(title string, size int64) []string {
	lower := strings.ToLower(title)
	tags := []string{}
	add := func(t string) {
		for _, e := range tags {
			if e == t {
				return
			}
		}
		tags = append(tags, t)
	}
	switch {
	case regexp.MustCompile(`2160p|4k|uhd`).MatchString(lower):
		add("4K")
	case strings.Contains(lower, "1080p") || strings.Contains(lower, "1080i"):
		add("1080P")
	case strings.Contains(lower, "720p"):
		add("720P")
	}
	if regexp.MustCompile(`bluray|blu-ray|bdrip|brrip|remux|bdremux`).MatchString(lower) {
		add("蓝光")
	} else if regexp.MustCompile(`web-?dl|webrip`).MatchString(lower) {
		add("WEB")
	} else if strings.Contains(lower, "hdtv") {
		add("HDTV")
	}
	if regexp.MustCompile(`x265|h\.?265|hevc`).MatchString(lower) {
		add("H.265")
	} else if regexp.MustCompile(`x264|h\.?264|avc`).MatchString(lower) {
		add("H.264")
	}
	if regexp.MustCompile(`中字|中英|简繁|简体|繁体|国语|双语|内封|内嵌|chs|cht|chinese`).MatchString(lower) {
		add("中字")
	}
	if size > 0 {
		add(FormatSize(size))
	}
	if len(tags) > 5 {
		tags = tags[:5]
	}
	return tags
}

// QualityScore gives a gentle preference to common, playable movie releases.
func QualityScore(title string, size int64, seeders int) float64 {
	lower := strings.ToLower(title)
	q := 0.5
	if videoExtRe.MatchString(lower) {
		q += 0.18
	}
	switch {
	case regexp.MustCompile(`2160p|4k|uhd`).MatchString(lower):
		q += 0.14
	case strings.Contains(lower, "1080p") || strings.Contains(lower, "1080i"):
		q += 0.14
	case strings.Contains(lower, "720p"):
		q += 0.04
	case regexp.MustCompile(`480p|360p`).MatchString(lower):
		q -= 0.08
	default:
		q += 0.02
	}
	if regexp.MustCompile(`bluray|blu-ray|bdrip|brrip|remux|web-?dl|webrip`).MatchString(lower) {
		q += 0.06
	}
	if regexp.MustCompile(`中字|中英|简繁|简体|繁体|国语|双语|内封|内嵌|chs|cht`).MatchString(lower) {
		q += 0.03
	}
	switch {
	case size <= 0:
		// Unknown size is common for a raw magnet; stay neutral.
	case size >= 700*1024*1024 && size <= 40*1024*1024*1024:
		q += 0.08
	case size >= 250*1024*1024:
		q += 0.01
	case size < 100*1024*1024:
		q -= 0.3
	default:
		q -= 0.03
	}
	if seeders > 0 {
		q += 0.05
	}
	if q < 0 {
		return 0
	}
	if q > 1 {
		return 1
	}
	return q
}

func sourceBonus(source string) float64 {
	switch source {
	case "heima":
		return 1.0
	case "bitsearch":
		return 0.8
	case "nyaa":
		return 0.55
	default:
		return 0.4
	}
}

// FinalizeCandidate computes labels, quality tags and the overall rank score.
func FinalizeCandidate(q ParsedQuery, c *Candidate) {
	mr := ScoreTitle(q, c.Title)
	c.Match = mr.Match
	c.MatchLabel = mr.Label
	c.Accurate = mr.Accurate
	c.Quality = QualityTags(c.Title, c.SizeBytes)
	quality := QualityScore(c.Title, c.SizeBytes, c.Seeders)
	c.Score = round2(0.75*mr.Match + 0.20*quality + 0.05*sourceBonus(c.Source))
	if mr.Junk {
		c.Accurate = false
		c.Score = round2(c.Score * 0.2)
	}
}

// CheckResolvedContent verifies the file names Xunlei resolved from a magnet.
// allow=false is reserved for files that clearly belong to another title, or
// are trailers / cam copies / non-video extras.
func CheckResolvedContent(q ParsedQuery, res XResolution) (allow bool, reason string, bestMatch float64) {
	names, _ := flattenResolution(res)
	if len(names) == 0 {
		return true, "", 0
	}
	if IsAdultText(strings.Join(names, " ")) {
		return false, "解析出的文件包含不适宜内容", 0
	}
	// Clean promo prefixes first and score only real feature names together.
	// Releases often bundle the real video with ad PNGs; joining a ".png" into
	// the same title made ScoreTitle flag the whole torrent as a subtitle/readme
	// file and rejected valid releases.
	best := 0.0
	meaningful := false
	hasJunk := false
	nonJunkCount := 0
	junkReason := ""
	resolvedHasCJK := false
	nonJunkNames := make([]string, 0, len(names))
	for _, rawName := range names {
		name := cleanTitle(rawName)
		if hasCJK(name) {
			resolvedHasCJK = true
		}
		sc := ScoreTitle(q, name)
		if sc.Junk {
			hasJunk = true
			if junkReason == "" {
				junkReason = sc.JunkReason
			}
			continue
		}
		nonJunkCount++
		nonJunkNames = append(nonJunkNames, name)
		if sc.Match > best {
			best = sc.Match
		}
		if nameIsMeaningful(name) {
			meaningful = true
		}
	}
	// File names can be split across a folder and a generic file name; allow
	// the joined text to confirm a match, but never let a trailer/sample file
	// poison an otherwise valid main feature.
	joinedScore := ScoreTitle(q, strings.Join(nonJunkNames, " "))
	if !joinedScore.Junk && joinedScore.Match > best {
		best = joinedScore.Match
	}
	if joinedScore.Junk {
		hasJunk = true
		if junkReason == "" {
			junkReason = joinedScore.JunkReason
		}
	}
	if best >= 0.60 {
		return true, "", best
	}
	if !meaningful {
		if hasJunk && nonJunkCount == 0 {
			// Only junk-named files (trailer/sample/cover) and nothing that
			// looks like a real feature.
			return false, junkReason, best
		}
		// Names like video.mp4 or BDMV carry no title information. Let the
		// actual speed test decide rather than rejecting a valid release.
		return true, "", best
	}
	if hasJunk && best <= 0 {
		return false, junkReason, best
	}
	// An alias in another script (e.g. a Chinese query resolving to an English
	// scene filename) cannot be judged without a movie database. Trust the
	// source title for those and only reject same-script mismatches.
	if q.HasCJK && !resolvedHasCJK {
		return true, "", best
	}
	if !q.HasCJK && resolvedHasCJK {
		return true, "", best
	}
	return false, "迅雷解析出来的文件内容和片名不一致", best
}

func flattenResolution(res XResolution) ([]string, int64) {
	var names []string
	var total int64
	seen := map[string]bool{}
	var walk func(r XResource)
	walk = func(r XResource) {
		if r.Name != "" && !seen[r.Name] {
			seen[r.Name] = true
			names = append(names, r.Name)
		}
		if len(r.Resources) == 0 && r.SizeBytes != nil && *r.SizeBytes > 0 {
			total += *r.SizeBytes
		}
		for _, child := range r.Resources {
			walk(child)
		}
	}
	for _, r := range res.Resources {
		walk(r)
	}
	return names, total
}

func nameIsMeaningful(name string) bool {
	normalized := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), "\\", "/")
	parts := strings.Split(normalized, "/")
	base := parts[len(parts)-1]
	if i := strings.LastIndex(base, "."); i > 0 {
		base = base[:i]
	}
	compact := compactText(base)
	if len([]rune(compact)) < 4 {
		return false
	}
	allDigits := true
	for _, r := range compact {
		if !unicode.IsDigit(r) {
			allDigits = false
			break
		}
	}
	if allDigits {
		return false
	}
	if genericNames[compact] {
		return false
	}
	for g := range genericNames {
		rest := strings.TrimPrefix(compact, g)
		if rest != compact && len(rest) <= 2 && strings.IndexFunc(rest, func(r rune) bool { return !unicode.IsDigit(r) }) == -1 {
			return false
		}
	}
	return true
}
