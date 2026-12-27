package main

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// EpisodeRef describes the episode or season pack a release title refers to.
type EpisodeRef struct {
	Key            string
	Season         int
	Episode        int
	Order          int
	Pack           bool
	ExplicitSeason bool
	Label          string
}

var (
	epSERe       = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])s(\d{1,2})[\s._-]*e(\d{1,3})(?:[^0-9]|$)`)
	seasonSRe    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])s(\d{1,2})(?:[^0-9]|$)`)
	seasonWordRe = regexp.MustCompile(`(?i)\bseason[\s._-]*(\d{1,2})\b`)
	seasonCNRe   = regexp.MustCompile(`第\s*([0-9]{1,2}|[一二三四五六七八九十]+)\s*季`)
	episodeCNRe  = regexp.MustCompile(`第\s*([0-9]{1,4}|[一二三四五六七八九十百]+)\s*[集话話期]`)
	episodeENRe  = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:episode|ep|e)[\s._-]*(\d{1,3})(?:[^0-9]|$)`)
	packCNRe     = regexp.MustCompile(`全\s*\d{1,4}\s*[集话話]|全集|完结|完整版`)
	packENRe     = regexp.MustCompile(`(?i)\b(complete|batch)\b`)
	updatingRe   = regexp.MustCompile(`更新至|更至|连载至|更新到`)
	episodeStrip = []*regexp.Regexp{
		epSERe,
		seasonWordRe,
		seasonCNRe,
		episodeCNRe,
		packCNRe,
		regexp.MustCompile(`(?i)(?:^|[^a-z0-9])s\d{1,2}(?:[^0-9]|$)`),
		regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:episode|ep|e)[\s._-]*\d{1,3}(?:[^0-9]|$)`),
		regexp.MustCompile(`(?i)\b(complete|batch)\b`),
		regexp.MustCompile(`(?i)(?:更新至|更至|连载至|更新到)\s*第?\s*[\d一二三四五六七八九十百]+\s*[集话話期]?`),
		regexp.MustCompile(`全\s*[集话話]`),
	}
)

// stripEpisodeMarkers removes season/episode/pack markers so the remaining
// text is the series name and release tags only.
func stripEpisodeMarkers(title string) string {
	out := " " + title + " "
	for _, re := range episodeStrip {
		out = re.ReplaceAllString(out, " ")
	}
	return strings.Join(strings.Fields(out), " ")
}

func chineseNumber(s string) int {
	s = strings.TrimSpace(s)
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	digits := map[rune]int{'零': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9}
	total := 0
	current := 0
	for _, r := range s {
		switch r {
		case '十':
			if current == 0 {
				current = 1
			}
			total += current * 10
			current = 0
		case '百':
			if current == 0 {
				current = 1
			}
			total += current * 100
			current = 0
		default:
			if d, ok := digits[r]; ok {
				current = d
			}
		}
	}
	return total + current
}

// parseSeasonFromQuery extracts an explicit season such as 第二季 or S02.
func parseSeasonFromQuery(query string) int {
	if m := seasonCNRe.FindStringSubmatch(query); len(m) == 2 {
		return chineseNumber(m[1])
	}
	if m := seasonWordRe.FindStringSubmatch(query); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n
		}
	}
	if m := seasonSRe.FindStringSubmatch(query); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n
		}
	}
	return 0
}

func makeEpisodeKey(season, episode int, pack bool) (string, int) {
	if pack {
		return fmt.Sprintf("s%02d-pack", season), season*10000 + 9999
	}
	return fmt.Sprintf("s%02d-e%03d", season, episode), season*10000 + episode
}

func episodeLabel(season, episode int, pack bool) string {
	if pack {
		if season > 0 {
			return fmt.Sprintf("第%d季 合集", season)
		}
		return "合集"
	}
	if season > 0 {
		return fmt.Sprintf("第%d季 第%d集", season, episode)
	}
	return fmt.Sprintf("第%d集", episode)
}

// ParseEpisode identifies a single episode or a season pack in a title.
// "更新至N集" style partial packs are ignored because they are re-released
// after every new episode and would cause duplicate downloads.
func ParseEpisode(title string) (EpisodeRef, bool) {
	if updatingRe.MatchString(title) {
		return EpisodeRef{}, false
	}
	ref := EpisodeRef{}
	// SxxEyy first: it carries both season and episode unambiguously.
	if m := epSERe.FindStringSubmatch(title); len(m) == 3 {
		season, _ := strconv.Atoi(m[1])
		ep, _ := strconv.Atoi(m[2])
		if ep > 0 {
			ref.Season, ref.Episode, ref.ExplicitSeason = season, ep, season > 0
			ref.Key, ref.Order = makeEpisodeKey(season, ep, false)
			ref.Label = episodeLabel(season, ep, false)
			return ref, true
		}
	}
	// Explicit season markers.
	if m := seasonCNRe.FindStringSubmatch(title); len(m) == 2 {
		ref.Season = chineseNumber(m[1])
		ref.ExplicitSeason = ref.Season > 0
	} else if m := seasonWordRe.FindStringSubmatch(title); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			ref.Season, ref.ExplicitSeason = n, true
		}
	} else if m := seasonSRe.FindStringSubmatch(title); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			ref.Season, ref.ExplicitSeason = n, true
		}
	}
	// Episode marker (Chinese or English).
	if m := episodeCNRe.FindStringSubmatch(title); len(m) == 2 {
		if ep := chineseNumber(m[1]); ep > 0 {
			ref.Episode = ep
			ref.Key, ref.Order = makeEpisodeKey(ref.Season, ref.Episode, false)
			ref.Label = episodeLabel(ref.Season, ref.Episode, false)
			return ref, true
		}
	}
	if m := episodeENRe.FindStringSubmatch(title); len(m) == 2 {
		if ep, err := strconv.Atoi(m[1]); err == nil && ep > 0 {
			ref.Episode = ep
			ref.Key, ref.Order = makeEpisodeKey(ref.Season, ref.Episode, false)
			ref.Label = episodeLabel(ref.Season, ref.Episode, false)
			return ref, true
		}
	}
	// No episode number: accept complete season packs only.
	if packCNRe.MatchString(title) || packENRe.MatchString(title) || ref.ExplicitSeason {
		ref.Pack = true
		ref.Key, ref.Order = makeEpisodeKey(ref.Season, 0, true)
		ref.Label = episodeLabel(ref.Season, 0, true)
		return ref, true
	}
	return EpisodeRef{}, false
}

// FollowTarget groups all releases for one episode, best release first.
type FollowTarget struct {
	Key         string      `json:"key"`
	Label       string      `json:"label"`
	Title       string      `json:"title"`
	Order       int         `json:"order"`
	Pack        bool        `json:"pack,omitempty"`
	Season      int         `json:"season,omitempty"`
	Candidates  []Candidate `json:"-"`
	Recommended []string    `json:"-"`
}

// removeSeasonFromQuery turns "庆余年 第二季" into "庆余年" for matching
// releases that write the season as a trailing digit ("庆余年2 第03集").
func removeSeasonFromQuery(query string) string {
	for _, re := range []*regexp.Regexp{seasonCNRe, seasonWordRe, regexp.MustCompile(`(?i)(?:^|[^a-z0-9])s\d{1,2}(?:[^0-9]|$)`)} {
		if loc := re.FindStringIndex(query); loc != nil {
			removed := query[:loc[0]] + " " + query[loc[1]:]
			if strings.TrimSpace(removed) != "" {
				query = removed
			}
		}
	}
	return strings.Join(strings.Fields(query), " ")
}

// followTitleMatches decides whether a release title belongs to the followed
// series. It accepts both "庆余年 第二季 第03集" and the shorter "庆余年2 第03集".
func followTitleMatches(query string, qp ParsedQuery, title string) bool {
	if sc := ScoreTitle(qp, title); sc.Accurate && !sc.Junk {
		return true
	}
	forced := parseSeasonFromQuery(query)
	base := removeSeasonFromQuery(query)
	if forced <= 0 || base == "" || base == query {
		return false
	}
	// Asking for season 2 must not pick up an explicitly different season.
	if ep, ok := ParseEpisode(title); ok && ep.ExplicitSeason && ep.Season != forced {
		return false
	}
	// Drop a season digit glued to the series name before removing episode
	// markers: 庆余年2 第03集 -> 庆余年 第03集. A following digit (庆余年20) does
	// not match, so real titles containing numbers are left alone.
	seasonDigit := regexp.MustCompile(`(` + regexp.QuoteMeta(base) + `\s*` + strconv.Itoa(forced) + `)(\s*|[^\d]|$)`)
	adjusted := seasonDigit.ReplaceAllString(title, base+" ${2}")
	cleaned := stripEpisodeMarkers(adjusted)
	if strings.TrimSpace(cleaned) == "" {
		return false
	}
	sc := ScoreTitle(ParseQuery(base), cleaned)
	return sc.Accurate && !sc.Junk
}

// BuildFollowTargets filters search results down to accurate releases of the
// followed series that carry an episode marker, grouped by episode.
func BuildFollowTargets(query string, cands []Candidate) []FollowTarget {
	qp := ParseQuery(query)
	forcedSeason := parseSeasonFromQuery(query)
	groups := map[string][]Candidate{}
	for _, c := range cands {
		if candidateIsAdult(c) {
			continue
		}
		if !followTitleMatches(query, qp, c.Title) {
			continue
		}
		ep, ok := ParseEpisode(c.Title)
		if !ok {
			continue
		}
		if forcedSeason > 0 && !ep.ExplicitSeason {
			ep.Season = forcedSeason
			ep.Key, ep.Order = makeEpisodeKey(ep.Season, ep.Episode, ep.Pack)
			ep.Label = episodeLabel(ep.Season, ep.Episode, ep.Pack)
		}
		groups[ep.Key] = append(groups[ep.Key], c)
	}
	// Prefer numbered single episodes over packs when both exist.
	seasonsWithSingles := map[int]bool{}
	anySingle := false
	meta := map[string]EpisodeRef{}
	for key, list := range groups {
		if len(list) == 0 {
			continue
		}
		ep, _ := ParseEpisode(list[0].Title)
		if forcedSeason > 0 && !ep.ExplicitSeason {
			ep.Season = forcedSeason
			ep.Pack = strings.Contains(key, "pack")
		}
		meta[key] = ep
		if !strings.Contains(key, "pack") {
			seasonsWithSingles[ep.Season] = true
			anySingle = true
		}
	}
	targets := make([]FollowTarget, 0, len(groups))
	for key, list := range groups {
		ep := meta[key]
		if strings.Contains(key, "pack") && (seasonsWithSingles[ep.Season] || (ep.Season == 0 && anySingle)) {
			continue
		}
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].Score != list[j].Score {
				return list[i].Score > list[j].Score
			}
			if list[i].Match != list[j].Match {
				return list[i].Match > list[j].Match
			}
			return list[i].ID < list[j].ID
		})
		if len(list) > 5 {
			list = list[:5]
		}
		rec := make([]string, 0, len(list))
		for _, c := range list {
			rec = append(rec, c.ID)
		}
		targets = append(targets, FollowTarget{
			Key: key, Label: episodeLabel(ep.Season, ep.Episode, ep.Pack), Title: list[0].Title,
			Order: ep.Order, Pack: ep.Pack, Season: ep.Season, Candidates: list, Recommended: rec,
		})
	}
	sort.SliceStable(targets, func(i, j int) bool {
		if targets[i].Order != targets[j].Order {
			return targets[i].Order < targets[j].Order
		}
		return targets[i].Key < targets[j].Key
	})
	return targets
}
