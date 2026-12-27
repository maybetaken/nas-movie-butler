package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const maxQueryRunes = 60

var (
	errSearchExpired = errors.New("search results have expired")
	errNoCandidate   = errors.New("candidate was not found in the search results")
)

// SelectionError carries a user-facing reason why a job cannot start.
type SelectionError struct {
	Code    string
	Message string
	Status  int
}

func (e *SelectionError) Error() string { return e.Message }

type searchEntry struct {
	ID          string
	Query       string
	Candidates  []Candidate
	Recommended []string
	Sources     []SourceStatus
	Notice      string
	CreatedAt   time.Time
	ExpiresAt   time.Time
}

// SearchEngine queries all configured sources and caches their magnet results
// server-side so the browser only ever sees opaque candidate IDs.
type SearchEngine struct {
	cfg      Config
	sources  []Source
	problems []SourceStatus
	now      func() time.Time

	mu    sync.Mutex
	cache map[string]*searchEntry
}

func NewSearchEngine(cfg Config) *SearchEngine {
	if cfg.SearchCacheTTL <= 0 {
		cfg.SearchCacheTTL = 30 * time.Minute
	}
	if cfg.MaxSearchResults <= 0 {
		cfg.MaxSearchResults = 12
	}
	if cfg.SourceTimeout <= 0 {
		cfg.SourceTimeout = 12 * time.Second
	}
	sources, problems := BuildSources(cfg)
	return &SearchEngine{
		cfg: cfg, sources: sources, problems: problems, now: time.Now, cache: map[string]*searchEntry{},
	}
}

func normalizeQuery(raw string) (string, error) {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if unicode.IsControl(r) {
			continue
		}
		if unicode.IsSpace(r) {
			if b.Len() > 0 && !strings.HasSuffix(b.String(), " ") {
				b.WriteByte(' ')
			}
			continue
		}
		b.WriteRune(r)
	}
	q := strings.TrimSpace(b.String())
	if q == "" {
		return "", &SelectionError{Code: "empty_query", Message: "请输入电影名字", Status: 400}
	}
	if utf8.RuneCountInString(q) > maxQueryRunes {
		return "", &SelectionError{Code: "query_too_long", Message: "片名太长了，请控制在 60 个字以内", Status: 400}
	}
	if IsAdultText(q) {
		return "", blockedContentError()
	}
	return q, nil
}

// Search queries every source concurrently and merges the results.
func (e *SearchEngine) Search(ctx context.Context, rawQuery string) (SearchResponse, error) {
	started := e.now()
	query, err := normalizeQuery(rawQuery)
	if err != nil {
		return SearchResponse{}, err
	}
	candidates, statuses, notice, _, err := e.gather(ctx, query, e.cfg.MaxSearchResults)
	if err != nil {
		return SearchResponse{}, err
	}
	recommended := buildRecommended(candidates, queryMaxAttempts(e.cfg))
	resp := SearchResponse{
		Query:       query,
		Candidates:  candidates,
		Recommended: recommended,
		Sources:     statuses,
		Notice:      notice,
		ElapsedMS:   e.now().Sub(started).Milliseconds(),
	}
	entry := &searchEntry{
		ID: newRandomID(12), Query: query, Candidates: append([]Candidate(nil), candidates...),
		Recommended: append([]string(nil), recommended...), Sources: append([]SourceStatus(nil), statuses...),
		Notice: notice, CreatedAt: e.now(), ExpiresAt: e.now().Add(e.cfg.SearchCacheTTL),
	}
	resp.SearchID = entry.ID
	e.store(entry)
	return resp, nil
}

// SearchForFollow returns the complete merged result set for a query instead
// of the dozen or so entries shown on screen. Auto-follow uses it to see every
// episode currently available. It does not touch the browser search cache.
func (e *SearchEngine) SearchForFollow(ctx context.Context, rawQuery string) (string, []Candidate, string, error) {
	query, err := normalizeQuery(rawQuery)
	if err != nil {
		return "", nil, "", err
	}
	limit := e.cfg.FollowMaxCandidates
	if limit <= 0 {
		limit = 80
	}
	cands, _, notice, _, err := e.gather(ctx, query, limit)
	if err != nil {
		return "", nil, "", err
	}
	return query, cands, notice, nil
}

// StoreCandidates creates a short-lived search token for an exact candidate
// list. Background features use it to submit a job without exposing magnets.
func (e *SearchEngine) StoreCandidates(query string, candidates []Candidate, recommendedIDs []string) string {
	clean := make([]Candidate, 0, len(candidates))
	allowed := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		if candidateIsAdult(c) {
			continue
		}
		clean = append(clean, c)
		allowed[c.ID] = true
	}
	rec := make([]string, 0, len(recommendedIDs))
	for _, id := range recommendedIDs {
		if allowed[id] {
			rec = append(rec, id)
		}
	}
	entry := &searchEntry{
		ID: newRandomID(12), Query: query, Candidates: clean,
		Recommended: rec, CreatedAt: e.now(), ExpiresAt: e.now().Add(e.cfg.SearchCacheTTL),
	}
	e.store(entry)
	return entry.ID
}

func (e *SearchEngine) gather(ctx context.Context, query string, limit int) ([]Candidate, []SourceStatus, string, ParsedQuery, error) {
	parsed := ParseQuery(query)

	type srcResult struct {
		idx  int
		src  Source
		cand []Candidate
		err  error
	}
	results := make(chan srcResult, len(e.sources))
	var wg sync.WaitGroup
	for i, src := range e.sources {
		wg.Add(1)
		go func(idx int, s Source) {
			defer wg.Done()
			sctx, cancel := context.WithTimeout(ctx, e.cfg.SourceTimeout)
			defer cancel()
			cands, err := s.Search(sctx, query)
			results <- srcResult{idx: idx, src: s, cand: cands, err: err}
		}(i, src)
	}
	wg.Wait()
	close(results)

	collected := make([]srcResult, 0, len(e.sources))
	for r := range results {
		collected = append(collected, r)
	}
	sort.Slice(collected, func(i, j int) bool { return collected[i].idx < collected[j].idx })

	statuses := append([]SourceStatus(nil), e.problems...)
	merged := map[string]int{}
	candidates := []Candidate{}
	for _, r := range collected {
		st := SourceStatus{ID: r.src.ID(), Label: r.src.Label(), OK: r.err == nil}
		if r.err != nil {
			var se *SourceError
			if errors.As(r.err, &se) {
				st.Error = se.Message
				st.Blocked = se.Blocked
			} else {
				st.Error = "搜索失败"
			}
			slog.Warn("source search failed", "source", r.src.ID(), "error", r.err.Error())
			statuses = append(statuses, st)
			continue
		}
		statuses = append(statuses, st)
		for _, c := range r.cand {
			// Check adult ad markers before cleanTitle strips promo prefixes;
			// the prefix is sometimes the only place the marker appears.
			rawTitle := validUTF8(c.Title)
			if IsAdultText(rawTitle) {
				continue
			}
			c.Title = cleanTitle(rawTitle)
			if candidateIsAdult(c) {
				continue
			}
			c.Magnet = enrichMagnet(c.Magnet, c.Title)
			c.Source = r.src.ID()
			c.SourceLabel = r.src.Label()
			c.sourceRank = sourceRankNumber(r.src.ID())
			if c.ID == "" || c.Title == "" || c.Magnet == "" {
				continue
			}
			if mi, ok := merged[c.ID]; ok {
				existing := &candidates[mi]
				if existing.Source != c.Source && !containsString(existing.AlsoOn, c.SourceLabel) {
					existing.AlsoOn = append(existing.AlsoOn, c.SourceLabel)
				}
				if existing.SizeBytes == 0 && c.SizeBytes > 0 {
					existing.SizeBytes = c.SizeBytes
				}
				if c.Seeders > existing.Seeders {
					existing.Seeders = c.Seeders
				}
				if existing.Published == "" && c.Published != "" {
					existing.Published = c.Published
				}
				continue
			}
			merged[c.ID] = len(candidates)
			candidates = append(candidates, c)
		}
	}

	// Score, hide junk and adult content, sort.
	filtered := candidates[:0]
	for _, c := range candidates {
		if candidateIsAdult(c) {
			continue
		}
		mr := ScoreTitle(parsed, c.Title)
		if mr.Junk {
			continue
		}
		FinalizeCandidate(parsed, &c)
		filtered = append(filtered, c)
	}
	candidates = filtered
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.Match != b.Match {
			return a.Match > b.Match
		}
		if a.sourceRank != b.sourceRank {
			return a.sourceRank > b.sourceRank
		}
		return a.Title < b.Title
	})
	if limit > 0 && len(candidates) > limit {
		candidates = candidates[:limit]
	}

	// Recount per-source after junk filtering and truncation.
	counts := map[string]int{}
	for _, c := range candidates {
		counts[c.Source]++
	}
	for i := range statuses {
		if statuses[i].OK {
			statuses[i].Count = counts[statuses[i].ID]
		}
	}

	return candidates, statuses, buildNotice(query, statuses, len(candidates)), parsed, nil
}

func queryMaxAttempts(cfg Config) int {
	if cfg.MaxAttempts <= 0 {
		return 5
	}
	return cfg.MaxAttempts
}

func (e *SearchEngine) store(entry *searchEntry) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()
	for id, old := range e.cache {
		if !now.Before(old.ExpiresAt) {
			delete(e.cache, id)
		}
	}
	// Hard cap to keep memory bounded even under heavy use.
	for len(e.cache) >= 80 {
		var oldestID string
		var oldest time.Time
		for id, old := range e.cache {
			if oldestID == "" || old.CreatedAt.Before(oldest) {
				oldestID, oldest = id, old.CreatedAt
			}
		}
		delete(e.cache, oldestID)
	}
	e.cache[entry.ID] = entry
}

// CandidatesForJob resolves a search token and, optionally, a chosen candidate.
// auto=true uses the smart fallback list; auto=false starts with the chosen
// candidate and then falls back through the smart list.
func (e *SearchEngine) CandidatesForJob(searchID, candidateID string, auto bool) (string, []Candidate, error) {
	e.mu.Lock()
	entry := e.cache[searchID]
	now := e.now()
	if entry == nil || !now.Before(entry.ExpiresAt) {
		if entry != nil {
			delete(e.cache, searchID)
		}
		e.mu.Unlock()
		return "", nil, &SelectionError{Code: "search_expired", Message: "搜索结果已经过期，请重新搜索一次", Status: 410}
	}
	// Copy under lock.
	entryCopy := *entry
	entryCopy.Candidates = append([]Candidate(nil), entry.Candidates...)
	entryCopy.Recommended = append([]string(nil), entry.Recommended...)
	e.mu.Unlock()

	byID := map[string]Candidate{}
	for _, c := range entryCopy.Candidates {
		if candidateIsAdult(c) {
			continue
		}
		byID[c.ID] = c
	}
	maxAttempts := queryMaxAttempts(e.cfg)
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	out := make([]Candidate, 0, maxAttempts)
	seen := map[string]bool{}
	if auto {
		for _, id := range entryCopy.Recommended {
			if c, ok := byID[id]; ok && !seen[id] && len(out) < maxAttempts {
				out = append(out, c)
				seen[id] = true
			}
		}
		if len(out) == 0 {
			return "", nil, &SelectionError{Code: "no_recommendation", Message: "没有找到和片名高度匹配的版本，请从列表里手动选一个", Status: 409}
		}
		return entryCopy.Query, out, nil
	}
	if candidateID == "" {
		return "", nil, &SelectionError{Code: "candidate_required", Message: "请选择一个要下载的版本", Status: 400}
	}
	chosen, ok := byID[candidateID]
	if !ok {
		// A candidate that was filtered out as adult content should not be
		// reported as merely expired.
		for _, c := range entryCopy.Candidates {
			if c.ID == candidateID && candidateIsAdult(c) {
				return "", nil, blockedContentError()
			}
		}
		return "", nil, &SelectionError{Code: "candidate_not_found", Message: "这个版本已经不在搜索结果里了，请重新搜索", Status: 404}
	}
	out = append(out, chosen)
	seen[chosen.ID] = true
	for _, id := range entryCopy.Recommended {
		if len(out) >= maxAttempts {
			break
		}
		if c, ok := byID[id]; ok && !seen[id] {
			out = append(out, c)
			seen[id] = true
		}
	}
	return entryCopy.Query, out, nil
}

// buildRecommended interleaves sources so a slow primary source is abandoned
// early for the best candidate from another source.
func buildRecommended(candidates []Candidate, max int) []string {
	buckets := map[string][]Candidate{}
	for _, c := range candidates {
		if !c.Accurate {
			continue
		}
		buckets[c.Source] = append(buckets[c.Source], c)
	}
	order := []string{sourceHeima, sourceBitsearch, sourceNyaa}
	known := map[string]bool{}
	for _, s := range order {
		known[s] = true
	}
	for s := range buckets {
		if !known[s] {
			order = append(order, s)
		}
	}
	out := make([]string, 0, max)
	for round := 0; len(out) < max; round++ {
		added := false
		for _, src := range order {
			if round < len(buckets[src]) {
				out = append(out, buckets[src][round].ID)
				added = true
				if len(out) >= max {
					break
				}
			}
		}
		if !added {
			break
		}
	}
	return out
}

func buildNotice(query string, statuses []SourceStatus, resultCount int) string {
	heimaOK := true
	heimaFound := false
	heimaConfigured := false
	heimaReason := ""
	anyOK := false
	anyFallbackFound := false
	for _, s := range statuses {
		if s.ID == sourceHeima {
			heimaConfigured = true
			heimaOK = s.OK
			heimaFound = s.OK && s.Count > 0
			heimaReason = s.Error
		}
		if s.OK {
			anyOK = true
			if s.ID != sourceHeima && s.Count > 0 {
				anyFallbackFound = true
			}
		}
	}
	if !anyOK && resultCount == 0 {
		return "片源网站暂时都连不上，请稍后再试。"
	}
	if resultCount == 0 {
		return fmt.Sprintf("没有找到和《%s》相关的版本，换个片名试试。", query)
	}
	if heimaConfigured && !heimaOK && anyFallbackFound {
		if heimaReason != "" {
			return fmt.Sprintf("黑马磁力这次没连上（%s），已自动从备用片源找到结果。", heimaReason)
		}
		return "黑马磁力这次没连上，已自动从备用片源找到结果。"
	}
	if heimaConfigured && heimaOK && !heimaFound && anyFallbackFound {
		return "黑马磁力没有搜到相关版本，备用片源找到了这些结果。"
	}
	return ""
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

func newRandomID(bytesLen int) string {
	if bytesLen <= 0 {
		bytesLen = 12
	}
	b := make([]byte, bytesLen)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failing is practically impossible; fall back to time.
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
