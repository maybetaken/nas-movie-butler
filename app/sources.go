package main

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"
)

const (
	sourceHeima     = "heima"
	sourceBitsearch = "bitsearch"
	sourceNyaa      = "nyaa"
	maxHTMLBytes    = 6 << 20
)

// SourceError is a failure that can be explained to the user.
type SourceError struct {
	Blocked bool
	Message string
}

func (e *SourceError) Error() string { return e.Message }

// Source searches one magnet index.
type Source interface {
	ID() string
	Label() string
	Search(ctx context.Context, query string) ([]Candidate, error)
}

type sourceHTTP struct {
	id         string
	label      string
	baseURL    *url.URL
	searchPath string
	cookie     string
	userAgent  string
	client     *http.Client
	timeout    time.Duration
}

func newSourceHTTP(id, label, baseRaw, searchPath, cookie, userAgent string, timeout time.Duration) (*sourceHTTP, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	baseRaw = strings.TrimSpace(baseRaw)
	if baseRaw == "" {
		return nil, fmt.Errorf("%s base URL is empty", id)
	}
	u, err := url.Parse(baseRaw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%s base URL must be an http(s) URL without query or credentials", id)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	base := *u
	if searchPath == "" {
		searchPath = "/"
	}
	if userAgent == "" {
		userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = timeout
	client := &http.Client{
		Timeout:   timeout + 2*time.Second,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return http.ErrUseLastResponse
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	return &sourceHTTP{
		id: id, label: label, baseURL: &base, searchPath: searchPath,
		cookie: strings.TrimSpace(cookie), userAgent: userAgent, client: client, timeout: timeout,
	}, nil
}

func (s *sourceHTTP) ID() string    { return s.id }
func (s *sourceHTTP) Label() string { return s.label }

func (s *sourceHTTP) searchURL(query string) string {
	path := strings.ReplaceAll(s.searchPath, "{query}", url.QueryEscape(query))
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return s.baseURL.String() + path
}

func (s *sourceHTTP) fetch(ctx context.Context, target string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, &SourceError{Message: "搜索地址无效"}
	}
	req.Header.Set("User-Agent", s.userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	if s.cookie != "" {
		req.Header.Set("Cookie", s.cookie)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, &SourceError{Message: "连接超时"}
		}
		return nil, &SourceError{Message: "暂时连接不上"}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxHTMLBytes+1))
	if err != nil {
		return nil, &SourceError{Message: "读取搜索结果失败"}
	}
	if len(data) > maxHTMLBytes {
		return nil, &SourceError{Message: "搜索结果页面过大"}
	}
	if blockedPage(resp.StatusCode, data) {
		return nil, &SourceError{Blocked: true, Message: "网站要求人机验证，服务器无法直接搜索"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &SourceError{Message: fmt.Sprintf("网站返回异常状态（HTTP %d）", resp.StatusCode)}
	}
	return data, nil
}

func blockedPage(status int, data []byte) bool {
	if status == http.StatusTooManyRequests {
		return true
	}
	n := len(data)
	if n > 60000 {
		n = 60000
	}
	head := strings.ToLower(string(data[:n]))
	if status == http.StatusForbidden || status == http.StatusServiceUnavailable {
		if strings.Contains(head, "just a moment") || strings.Contains(head, "cf-chl") ||
			strings.Contains(head, "challenge-platform") || strings.Contains(head, "turnstile") ||
			strings.Contains(head, "请稍候") || strings.Contains(head, "安全验证") ||
			strings.Contains(head, "attention required") {
			return true
		}
	}
	return strings.Contains(head, "just a moment...") && strings.Contains(head, "cloudflare")
}

// ---------- HTML helpers ----------

func parseDocument(data []byte) (*xhtml.Node, error) {
	return xhtml.Parse(bytes.NewReader(data))
}

func walkHTML(n *xhtml.Node, fn func(*xhtml.Node) bool) {
	if n == nil {
		return
	}
	if !fn(n) {
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walkHTML(c, fn)
	}
}

func nodeClasses(n *xhtml.Node) []string {
	if n == nil || n.Type != xhtml.ElementNode {
		return nil
	}
	return strings.Fields(attrOf(n, "class"))
}

func hasClass(n *xhtml.Node, class string) bool {
	for _, c := range nodeClasses(n) {
		if c == class {
			return true
		}
	}
	return false
}

func attrOf(n *xhtml.Node, key string) string {
	if n == nil {
		return ""
	}
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func textOf(n *xhtml.Node) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	var rec func(*xhtml.Node)
	rec = func(node *xhtml.Node) {
		if node.Type == xhtml.ElementNode {
			switch node.Data {
			case "script", "style", "noscript", "template":
				return
			}
		}
		if node.Type == xhtml.TextNode {
			b.WriteString(node.Data)
			b.WriteByte(' ')
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			rec(c)
		}
	}
	rec(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

func findHTML(root *xhtml.Node, pred func(*xhtml.Node) bool) []*xhtml.Node {
	var out []*xhtml.Node
	walkHTML(root, func(n *xhtml.Node) bool {
		if n.Type == xhtml.ElementNode && pred(n) {
			out = append(out, n)
		}
		return true
	})
	return out
}

func firstHTML(root *xhtml.Node, pred func(*xhtml.Node) bool) *xhtml.Node {
	var found *xhtml.Node
	walkHTML(root, func(n *xhtml.Node) bool {
		if found != nil {
			return false
		}
		if n.Type == xhtml.ElementNode && pred(n) {
			found = n
			return false
		}
		return true
	})
	return found
}

func findClass(root *xhtml.Node, class string) *xhtml.Node {
	return firstHTML(root, func(n *xhtml.Node) bool { return hasClass(n, class) })
}

func findClasses(root *xhtml.Node, class string) []*xhtml.Node {
	return findHTML(root, func(n *xhtml.Node) bool { return hasClass(n, class) })
}

func countExactClass(root *xhtml.Node, class string) int {
	return len(findClasses(root, class))
}

func hasClassContaining(n *xhtml.Node, part string) bool {
	for _, c := range nodeClasses(n) {
		if strings.Contains(c, part) {
			return true
		}
	}
	return false
}

func docBaseURL(doc *xhtml.Node) string {
	base := firstHTML(doc, func(n *xhtml.Node) bool { return n.Data == "base" && attrOf(n, "href") != "" })
	if base != nil {
		return strings.TrimSpace(attrOf(base, "href"))
	}
	return ""
}

func resolveSameHost(base *url.URL, href string) (string, bool) {
	href = strings.TrimSpace(href)
	if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(strings.ToLower(href), "javascript:") || strings.HasPrefix(strings.ToLower(href), "data:") {
		return "", false
	}
	ref, err := url.Parse(href)
	if err != nil {
		return "", false
	}
	abs := base.ResolveReference(ref)
	if abs.Scheme != "http" && abs.Scheme != "https" {
		return "", false
	}
	if !strings.EqualFold(abs.Hostname(), base.Hostname()) {
		return "", false
	}
	abs.Fragment = ""
	return abs.String(), true
}

// ---------- magnet parsing ----------

var magnetRe = regexp.MustCompile(`magnet:\?[^\s"'<>\\]+`)

func parseMagnet(raw string) (magnet, infohash, dn string, size int64, ok bool) {
	raw = html.UnescapeString(strings.TrimSpace(raw))
	// Some sites put the magnet in an onclick expression or as bare text.
	raw = strings.ReplaceAll(raw, `\/`, `/`)
	if i := strings.Index(raw, "magnet:?"); i > 0 {
		raw = raw[i:]
	}
	m := magnetRe.FindString(raw)
	if m == "" {
		return "", "", "", 0, false
	}
	m = strings.TrimRight(m, ".,;)]}")
	q := m[strings.Index(m, "?")+1:]
	values, err := url.ParseQuery(q)
	if err != nil && values == nil {
		return "", "", "", 0, false
	}
	xt := values.Get("xt")
	if xt == "" {
		for _, v := range values["xt"] {
			if strings.HasPrefix(strings.ToLower(v), "urn:btih:") {
				xt = v
				break
			}
		}
	}
	if !strings.HasPrefix(strings.ToLower(xt), "urn:btih:") {
		return "", "", "", 0, false
	}
	hashRaw := strings.TrimSpace(xt[len("urn:btih:"):])
	hash := ""
	switch len(hashRaw) {
	case 40:
		b, err := hex.DecodeString(hashRaw)
		if err != nil || len(b) != 20 {
			return "", "", "", 0, false
		}
		hash = strings.ToUpper(hashRaw)
	case 32:
		b, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(hashRaw))
		if err != nil || len(b) != 20 {
			return "", "", "", 0, false
		}
		hash = strings.ToUpper(hex.EncodeToString(b))
	default:
		return "", "", "", 0, false
	}
	dn = strings.TrimSpace(values.Get("dn"))
	if dn == "" {
		dn = strings.TrimSpace(values.Get("xl")) // some sites misuse dn/xl; xl often numeric
		if _, e := strconv.ParseInt(dn, 10, 64); e == nil {
			dn = ""
		}
	}
	if len(dn) > 400 {
		dn = dn[:400]
	}
	if xl := strings.TrimSpace(values.Get("xl")); xl != "" {
		if v, e := strconv.ParseInt(xl, 10, 64); e == nil && v > 0 {
			size = v
		}
	}
	// Keep the source's magnet URI untouched. Re-encoding it (for example
	// turning urn:btih: into urn%3Abtih%3A or spaces into +) makes UGREEN's
	// Xunlei resolve the link without a file size and never start downloading.
	return m, hash, dn, size, true
}

// publicTrackers are appended only when a source returns a bare magnet. Heima
// detail pages expose magnet:?xt=urn:btih:<hash> without dn or trackers, and
// UGREEN Xunlei often sits on "已添加" with zero speed until peers can be found
// through trackers.
var publicTrackers = []string{
	"udp://tracker.opentrackr.org:1337/announce",
	"udp://open.stealth.si:80/announce",
	"udp://tracker.torrent.eu.org:451/announce",
	"udp://exodus.desync.com:6969/announce",
	"udp://tracker.openbittorrent.com:6969/announce",
	"udp://tracker.dler.org:6969/announce",
	"udp://opentracker.io:6969/announce",
	"udp://tracker.tiny-vps.com:6969/announce",
	"udp://tracker.moeking.me:6969/announce",
	"udp://explodie.org:6969/announce",
	"udp://tracker.cyberia.is:6969/announce",
	"https://tracker.torrent.eu.org:443/announce",
	"http://tracker.openbittorrent.com:80/announce",
}

func escapeMagnetValue(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// enrichMagnet keeps the source's magnet URI byte-for-byte intact and only
// appends the missing display name and public trackers. Re-encoding the whole
// URI would turn xt=urn:btih:... into xt=urn%3Abtih%3A..., which UGREEN's
// Xunlei fails to resolve properly.
func enrichMagnet(raw, title string) string {
	m, _, dn, _, ok := parseMagnet(raw)
	if !ok {
		return raw
	}
	lower := strings.ToLower(m)
	hasTrackers := strings.Contains(lower, "&tr=") || strings.Contains(lower, "?tr=")
	extra := ""
	if dn == "" {
		name := cleanTitle(title)
		if name != "" {
			extra += "&dn=" + escapeMagnetValue(name)
		}
	}
	if !hasTrackers {
		for _, tr := range publicTrackers {
			extra += "&tr=" + escapeMagnetValue(tr)
		}
	}
	if extra == "" {
		return m
	}
	return m + extra
}

var magnetAttrKeys = []string{
	"href", "data-clipboard-text", "data-clipboard", "data-magnet", "data-url", "data-link",
	"data-href", "value", "onclick",
}

func magnetFromAttrs(n *xhtml.Node) (string, string, string, int64, bool) {
	for _, key := range magnetAttrKeys {
		val := attrOf(n, key)
		if !strings.Contains(val, "magnet:") && !strings.Contains(html.UnescapeString(val), "magnet:") {
			continue
		}
		if m, h, dn, size, ok := parseMagnet(val); ok {
			return m, h, dn, size, true
		}
	}
	return "", "", "", 0, false
}

func firstMagnetInSubtree(root *xhtml.Node) (string, string, string, int64, bool) {
	var found [5]any
	ok := false
	walkHTML(root, func(n *xhtml.Node) bool {
		if ok {
			return false
		}
		if n.Type == xhtml.ElementNode {
			if m, h, dn, size, good := magnetFromAttrs(n); good {
				found = [5]any{m, h, dn, size, true}
				ok = true
				return false
			}
		}
		if n.Type == xhtml.TextNode && strings.Contains(n.Data, "magnet:") {
			if m, h, dn, size, good := parseMagnet(n.Data); good {
				found = [5]any{m, h, dn, size, true}
				ok = true
				return false
			}
		}
		return true
	})
	if !ok {
		return "", "", "", 0, false
	}
	return found[0].(string), found[1].(string), found[2].(string), found[3].(int64), found[4].(bool)
}

func nearestTitle(n *xhtml.Node) string {
	cur := n
	for depth := 0; cur != nil && depth < 5; depth++ {
		// headings and common title classes
		h := firstHTML(cur, func(x *xhtml.Node) bool {
			if x == n {
				return false
			}
			switch x.Data {
			case "h1", "h2", "h3", "h4":
				return true
			}
			return hasClass(x, "result-resource-title") || hasClass(x, "title") || hasClass(x, "torrent-name")
		})
		if h != nil {
			if t := strings.TrimSpace(textOf(h)); t != "" && len(t) < 300 {
				return t
			}
		}
		cur = cur.Parent
	}
	return ""
}

func cleanTitle(t string) string {
	t = html.UnescapeString(t)
	t = strings.Join(strings.Fields(t), " ")
	// Aggregators prefix results with promo tags such as
	// 【更多高清影视请访问 www.example.com】 or [91xinpian.com].
	t = leadingAdPrefixRe.ReplaceAllString(t, "")
	t = sitePrefixRe.ReplaceAllString(t, "")
	return strings.TrimSpace(t)
}

// extractGenericCandidates finds every magnet visible in a page (attributes
// or text) and pairs it with the closest heading/title.
func extractGenericCandidates(doc *xhtml.Node, pageURL string, sourceID, sourceLabel string) []Candidate {
	var out []Candidate
	seen := map[string]bool{}
	add := func(m, hash, dn, title string, size int64) {
		if hash == "" || seen[hash] {
			return
		}
		seen[hash] = true
		// A heading next to the magnet is usually the cleanest title; dn often
		// contains site prefixes or file extensions.
		title = cleanTitle(title)
		if title == "" {
			title = cleanTitle(dn)
		}
		if title == "" {
			title = hash
		}
		if size == 0 {
			size = ParseSize(title)
		}
		out = append(out, Candidate{
			ID: hash, Title: title, SizeBytes: size, Source: sourceID, SourceLabel: sourceLabel,
			Magnet: m, DetailURL: pageURL,
		})
	}
	walkHTML(doc, func(n *xhtml.Node) bool {
		if n.Type == xhtml.ElementNode {
			if m, hash, dn, size, ok := magnetFromAttrs(n); ok {
				add(m, hash, dn, nearestTitle(n), size)
			}
		} else if n.Type == xhtml.TextNode && strings.Contains(n.Data, "magnet:") {
			if m, hash, dn, size, ok := parseMagnet(n.Data); ok {
				add(m, hash, dn, nearestTitle(n.Parent), size)
			}
		}
		return true
	})
	return out
}

// ---------- Heima (黑马磁力) ----------

// HeimaSource scrapes the Heima search page and its detail pages. The site
// uses class names such as .result-resource-title; selectors are kept lenient
// because mirrors occasionally tweak the layout.
type HeimaSource struct {
	*sourceHTTP
}

func NewHeimaSource(cfg SourceConfig) (*HeimaSource, error) {
	h, err := newSourceHTTP(sourceHeima, "黑马磁力", cfg.BaseURL, cfg.SearchPath, cfg.Cookie, cfg.UserAgent, cfg.Timeout)
	if err != nil {
		return nil, err
	}
	// Newer Heima mirrors (heimaoo.top) issue a JSESSIONID and a short-lived
	// LETSCHA clearance cookie. A cookie jar keeps both across the search and
	// the detail-page requests without changing the other sources.
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	h.client.Jar = jar
	return &HeimaSource{sourceHTTP: h}, nil
}

func (s *HeimaSource) getPage(ctx context.Context, target, referer string) ([]byte, string, error) {
	targetURL, _ := url.Parse(target)
	retriedSession := false
	for attempt := 0; attempt < 4; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, "", &SourceError{Message: "搜索地址无效"}
		}
		req.Header.Set("User-Agent", s.userAgent)
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
		if referer != "" {
			req.Header.Set("Referer", referer)
		}
		if s.cookie != "" {
			req.Header.Set("Cookie", s.cookie)
		}
		resp, err := s.client.Do(req)
		if err != nil {
			return nil, "", heimaNetworkError(ctx, err)
		}
		// The rate limiter returns a bare 503 when too many detail pages are
		// requested at once. Retry it briefly instead of dropping the result.
		if resp.StatusCode == http.StatusServiceUnavailable {
			peek, _ := io.ReadAll(io.LimitReader(resp.Body, 60000))
			resp.Body.Close()
			if !blockedPage(resp.StatusCode, peek) && attempt < 3 {
				delay := time.Duration(attempt+1) * 300 * time.Millisecond
				select {
				case <-time.After(delay):
					continue
				case <-ctx.Done():
					return nil, "", heimaNetworkError(ctx, ctx.Err())
				}
			}
			if blockedPage(resp.StatusCode, peek) {
				return nil, "", &SourceError{Blocked: true, Message: "网站要求人机验证，服务器无法直接搜索"}
			}
			return nil, "", &SourceError{Message: "网站返回异常状态（HTTP 503）"}
		}
		data, finalURL, err := readHeimaResponse(resp)
		if err != nil {
			return nil, "", err
		}
		if isLetschaChallenge(data) {
			data, finalURL, err = s.solveLetscha(ctx, finalURL, referer, data)
			if err != nil {
				return nil, "", err
			}
		}
		// A brand new session gets bounced from /search to the home page before
		// the challenge starts. The redirect already set JSESSIONID; try once
		// more with that cookie.
		finalParsed, _ := url.Parse(finalURL)
		if !retriedSession && finalParsed != nil && finalParsed.Path == "/" && targetURL != nil && targetURL.Path != "/" {
			retriedSession = true
			continue
		}
		if isLetschaChallenge(data) {
			continue
		}
		return data, finalURL, nil
	}
	return nil, "", &SourceError{Blocked: true, Message: "网站要求人机验证，服务器无法直接搜索"}
}

func heimaNetworkError(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &SourceError{Message: "连接超时"}
	}
	return &SourceError{Message: "暂时连接不上"}
}

func readHeimaResponse(resp *http.Response) ([]byte, string, error) {
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxHTMLBytes+1))
	if err != nil {
		return nil, "", &SourceError{Message: "读取搜索结果失败"}
	}
	if len(data) > maxHTMLBytes {
		return nil, "", &SourceError{Message: "搜索结果页面过大"}
	}
	if blockedPage(resp.StatusCode, data) {
		return nil, "", &SourceError{Blocked: true, Message: "网站要求人机验证，服务器无法直接搜索"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", &SourceError{Message: fmt.Sprintf("网站返回异常状态（HTTP %d）", resp.StatusCode)}
	}
	finalURL := ""
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	return data, finalURL, nil
}

func isLetschaChallenge(data []byte) bool {
	return bytes.Contains(data, []byte("/letscha/challenge")) &&
		(bytes.Contains(data, []byte(`action="/challenge"`)) || bytes.Contains(data, []byte("name=\"challenge\"")))
}

func (s *HeimaSource) solveLetscha(ctx context.Context, challengeURL, referer string, page []byte) ([]byte, string, error) {
	doc, err := parseDocument(page)
	if err != nil {
		return nil, "", &SourceError{Blocked: true, Message: "网站要求人机验证，服务器无法直接搜索"}
	}
	form := url.Values{}
	walkHTML(doc, func(n *xhtml.Node) bool {
		if n.Type == xhtml.ElementNode && n.Data == "input" {
			if name := attrOf(n, "name"); name != "" {
				form.Set(name, attrOf(n, "value"))
			}
		}
		return true
	})
	if form.Get("r") == "" || form.Get("challenge") == "" || form.Get("csrf") == "" {
		return nil, "", &SourceError{Blocked: true, Message: "网站要求人机验证，服务器无法直接搜索"}
	}
	// The page's auto mode posts response=complete after its one-second timer.
	// There is no interactive puzzle for this particular challenge.
	form.Set("response", "complete")
	postURL := s.baseURL.String() + "/challenge"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, postURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, "", &SourceError{Message: "搜索地址无效"}
	}
	req.Header.Set("User-Agent", s.userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", s.baseURL.Scheme+"://"+s.baseURL.Host)
	if challengeURL != "" {
		req.Header.Set("Referer", challengeURL)
	} else if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if s.cookie != "" {
		req.Header.Set("Cookie", s.cookie)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, "", heimaNetworkError(ctx, err)
	}
	return readHeimaResponse(resp)
}

type heimaHit struct {
	title     string
	detailURL string
	magnet    string
	hash      string
	dn        string
	size      int64
	date      string
}

func (s *HeimaSource) Search(ctx context.Context, query string) ([]Candidate, error) {
	pageURL := s.searchURL(query)
	data, _, err := s.getPage(ctx, pageURL, s.baseURL.String()+"/")
	if err != nil {
		return nil, err
	}
	doc, err := parseDocument(data)
	if err != nil {
		return nil, &SourceError{Message: "搜索结果页面无法解析"}
	}
	if baseHref := docBaseURL(doc); baseHref != "" {
		if u, e := url.Parse(baseHref); e == nil && u.Host != "" {
			pageURL = u.String()
		}
	}
	base, _ := url.Parse(pageURL)

	var hits []heimaHit
	seen := map[string]bool{}
	blocks := findClasses(doc, "result-resource")
	for _, block := range blocks {
		titleNode := findClass(block, "result-resource-title")
		if titleNode == nil {
			titleNode = firstHTML(block, func(n *xhtml.Node) bool {
				return n.Data == "h3" || n.Data == "h2" || n.Data == "h4"
			})
		}
		title := cleanTitle(textOf(titleNode))
		if title == "" {
			continue
		}
		detailHref := ""
		anchor := titleNode
		if anchor != nil && anchor.Data != "a" {
			anchor = firstHTML(titleNode, func(n *xhtml.Node) bool { return n.Data == "a" })
		}
		if anchor == nil {
			anchor = firstHTML(block, func(n *xhtml.Node) bool {
				if n.Data != "a" {
					return false
				}
				href := attrOf(n, "href")
				return strings.Contains(href, "/detail") || strings.Contains(href, "/info") ||
					strings.Contains(href, "/resource") || strings.Contains(href, "/hash")
			})
		}
		if anchor != nil {
			if abs, ok := resolveSameHost(base, attrOf(anchor, "href")); ok {
				detailHref = abs
			}
		}
		m, hash, dn, size, ok := firstMagnetInSubtree(block)
		if !ok {
			// Some mirrors wrap one result and its copy button in a slightly
			// larger container. Only look one level up when that wrapper holds
			// exactly this single result, never across sibling results.
			if p := block.Parent; p != nil && p.Type == xhtml.ElementNode && countExactClass(p, "result-resource") == 1 {
				m, hash, dn, size, ok = firstMagnetInSubtree(p)
			}
		}
		if size == 0 {
			size = ParseSize(textOf(block))
		}
		date := ""
		if node := findClass(block, "result-resource-meta-info"); node != nil {
			date = findDate(textOf(node))
		}
		key := hash
		if key == "" {
			key = detailHref
		}
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		hits = append(hits, heimaHit{title: title, detailURL: detailHref, magnet: m, hash: hash, dn: dn, size: size, date: date})
		if len(hits) >= 10 {
			break
		}
	}

	// heimaoo.top lays each result out as <ul><li><a class="result-resource-title">
	// followed by sibling meta/file items instead of wrapping everything in a
	// .result-resource div. Collect those titles directly so the masked ad
	// prefix, size and date are parsed from the same result block.
	heimaooLayout := false
	if len(blocks) == 0 {
		for _, titleNode := range findClasses(doc, "result-resource-title") {
			anchor := titleNode
			if anchor.Data != "a" {
				anchor = firstHTML(titleNode, func(n *xhtml.Node) bool { return n.Data == "a" })
			}
			if anchor == nil {
				continue
			}
			abs, ok := resolveSameHost(base, attrOf(anchor, "href"))
			if !ok || !detailLinkRe.MatchString(abs) {
				continue
			}
			title := cleanTitle(textOf(titleNode))
			if title == "" || len(title) > 300 || seen[abs] {
				continue
			}
			seen[abs] = true
			container := titleNode
			for p := titleNode.Parent; p != nil; p = p.Parent {
				if p.Type == xhtml.ElementNode && p.Data == "ul" {
					container = p
					break
				}
			}
			metaText := textOf(container)
			hits = append(hits, heimaHit{
				title: title, detailURL: abs, size: ParseSize(metaText), date: findDate(metaText),
			})
			if len(hits) >= 30 {
				break
			}
		}
		heimaooLayout = len(hits) > 0
	}

	// Adult ad results can be rejected before spending a detail request on
	// them; heimaoo puts five of them alongside clean results on page 1.
	if len(hits) > 0 {
		kept := hits[:0]
		for _, h := range hits {
			if IsAdultText(h.title) {
				continue
			}
			kept = append(kept, h)
		}
		hits = kept
	}

	// Fallback for a changed layout: collect detail links and let the detail
	// parser find the magnet.
	if len(blocks) == 0 && len(hits) == 0 {
		generic := extractGenericCandidates(doc, pageURL, sourceHeima, s.Label())
		if len(generic) > 0 {
			return generic, nil
		}
		for _, a := range findHTML(doc, func(n *xhtml.Node) bool { return n.Data == "a" }) {
			abs, ok := resolveSameHost(base, attrOf(a, "href"))
			if !ok || !detailLinkRe.MatchString(abs) {
				continue
			}
			title := cleanTitle(textOf(a))
			if title == "" || len(title) > 300 || strings.Contains(strings.ToLower(title), "复制") {
				continue
			}
			if seen[abs] {
				continue
			}
			seen[abs] = true
			hits = append(hits, heimaHit{title: title, detailURL: abs})
			if len(hits) >= 20 {
				break
			}
		}
	}

	// Resolve detail pages concurrently for hits without a direct magnet.
	type result struct {
		idx    int
		magnet string
		hash   string
		dn     string
		size   int64
	}
	var firstBlockErr error
	if heimaooLayout {
		// heimaoo's rate limiter rejects parallel detail requests with 503, so
		// resolve them one at a time. Adult and promo hits were removed above,
		// which keeps this well within the source timeout.
		for i := range hits {
			if hits[i].magnet != "" || hits[i].detailURL == "" {
				continue
			}
			dctx, cancel := context.WithTimeout(ctx, s.timeout)
			body, _, err := s.getPage(dctx, hits[i].detailURL, pageURL)
			cancel()
			if err != nil {
				if firstBlockErr == nil {
					firstBlockErr = err
				}
				continue
			}
			ddoc, err := parseDocument(body)
			if err != nil {
				continue
			}
			m, hash, dn, size, ok := firstMagnetInSubtree(ddoc)
			if !ok {
				continue
			}
			hits[i].magnet, hits[i].hash, hits[i].dn = m, hash, dn
			if hits[i].size == 0 {
				hits[i].size = size
			}
		}
	} else {
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		var mu sync.Mutex
		results := make([]result, 0)
		for i := range hits {
			if hits[i].magnet != "" || hits[i].detailURL == "" {
				continue
			}
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				dctx, cancel := context.WithTimeout(ctx, s.timeout)
				defer cancel()
				body, _, err := s.getPage(dctx, hits[idx].detailURL, pageURL)
				if err != nil {
					mu.Lock()
					if firstBlockErr == nil {
						firstBlockErr = err
					}
					mu.Unlock()
					return
				}
				ddoc, err := parseDocument(body)
				if err != nil {
					return
				}
				m, hash, dn, size, ok := firstMagnetInSubtree(ddoc)
				if !ok {
					return
				}
				mu.Lock()
				results = append(results, result{idx: idx, magnet: m, hash: hash, dn: dn, size: size})
				mu.Unlock()
			}(i)
		}
		wg.Wait()
		for _, r := range results {
			hits[r.idx].magnet = r.magnet
			hits[r.idx].hash = r.hash
			hits[r.idx].dn = r.dn
			if hits[r.idx].size == 0 {
				hits[r.idx].size = r.size
			}
		}
	}

	out := make([]Candidate, 0, len(hits))
	for _, h := range hits {
		if h.magnet == "" || h.hash == "" {
			continue
		}
		if h.size == 0 {
			h.size = ParseSize(h.title)
		}
		out = append(out, Candidate{
			ID: h.hash, Title: h.title, SizeBytes: h.size, Source: sourceHeima, SourceLabel: s.Label(),
			Published: h.date, Magnet: h.magnet, DetailURL: h.detailURL,
		})
	}
	if len(out) == 0 && firstBlockErr != nil && len(blocks) == 0 {
		return nil, firstBlockErr
	}
	return out, nil
}

var (
	detailLinkRe = regexp.MustCompile(`(?i)/(detail|info|resource|hash|show|torrent|view|magnet)[/?=&_-]`)
	dateRe       = regexp.MustCompile(`(20\d{2}[-/.年]\d{1,2}[-/.月]\d{1,2})`)
)

func findDate(s string) string {
	if m := dateRe.FindStringSubmatch(s); len(m) > 1 {
		return m[1]
	}
	return ""
}

// ---------- Bitsearch ----------

type BitsearchSource struct {
	*sourceHTTP
}

func NewBitsearchSource(cfg SourceConfig) (*BitsearchSource, error) {
	h, err := newSourceHTTP(sourceBitsearch, "备用片源 · Bitsearch", cfg.BaseURL, cfg.SearchPath, cfg.Cookie, cfg.UserAgent, cfg.Timeout)
	if err != nil {
		return nil, err
	}
	return &BitsearchSource{sourceHTTP: h}, nil
}

func (s *BitsearchSource) Search(ctx context.Context, query string) ([]Candidate, error) {
	pageURL := s.searchURL(query)
	data, err := s.fetch(ctx, pageURL)
	if err != nil {
		return nil, err
	}
	doc, err := parseDocument(data)
	if err != nil {
		return nil, &SourceError{Message: "搜索结果页面无法解析"}
	}
	cards := findClasses(doc, "torrent-result-card")
	if len(cards) == 0 {
		cards = findHTML(doc, func(n *xhtml.Node) bool { return hasClassContaining(n, "torrent-result") && n.Data == "div" })
	}
	out := make([]Candidate, 0, len(cards))
	seen := map[string]bool{}
	for _, card := range cards {
		h3 := firstHTML(card, func(n *xhtml.Node) bool { return n.Data == "h3" })
		anchor := firstHTML(h3, func(n *xhtml.Node) bool { return n.Data == "a" })
		if anchor == nil {
			anchor = firstHTML(card, func(n *xhtml.Node) bool {
				return n.Data == "a" && strings.Contains(attrOf(n, "href"), "/torrent/")
			})
		}
		if anchor == nil {
			continue
		}
		title := cleanTitle(textOf(anchor))
		if title == "" {
			title = cleanTitle(attrOf(anchor, "title"))
		}
		m, hash, dn, size, ok := firstMagnetInSubtree(card)
		if !ok {
			continue
		}
		if seen[hash] {
			continue
		}
		seen[hash] = true
		if size == 0 {
			size = ParseSize(title)
		}
		cand := Candidate{
			ID: hash, Title: title, SizeBytes: size, Source: sourceBitsearch, SourceLabel: s.Label(),
			Magnet: m,
		}
		if abs, ok := resolveSameHost(s.baseURL, attrOf(anchor, "href")); ok {
			cand.DetailURL = abs
		}
		// Metadata badges: category, size, date.
		for _, meta := range findClasses(card, "torrent-result-meta") {
			for _, span := range findHTML(meta, func(n *xhtml.Node) bool { return n.Data == "span" }) {
				txt := strings.TrimSpace(textOf(span))
				if txt == "" {
					continue
				}
				if sz := ParseSize(txt); sz > 0 {
					if cand.SizeBytes == 0 {
						cand.SizeBytes = sz
					}
					continue
				}
				low := strings.ToLower(txt)
				if strings.Contains(low, "movie") || strings.Contains(low, "tv") || strings.Contains(low, "anime") ||
					strings.Contains(low, "music") || strings.Contains(low, "game") || strings.Contains(low, "software") ||
					strings.Contains(low, "book") || strings.Contains(low, "doc") || strings.Contains(low, "xxx") {
					cand.Category = txt
					continue
				}
				if findDate(txt) != "" {
					cand.Published = findDate(txt)
				}
			}
		}
		if n := firstHTML(card, func(n *xhtml.Node) bool { return attrOf(n, "data-swarm-field") == "seeders" }); n != nil {
			cand.Seeders, _ = strconv.Atoi(strings.TrimSpace(textOf(n)))
		}
		_ = dn
		out = append(out, cand)
		if len(out) >= 30 {
			break
		}
	}
	if len(out) == 0 {
		if g := extractGenericCandidates(doc, pageURL, sourceBitsearch, s.Label()); len(g) > 0 {
			return g, nil
		}
	}
	return out, nil
}

// ---------- Nyaa ----------

type NyaaSource struct {
	*sourceHTTP
}

func NewNyaaSource(cfg SourceConfig) (*NyaaSource, error) {
	h, err := newSourceHTTP(sourceNyaa, "备用片源 · Nyaa", cfg.BaseURL, cfg.SearchPath, cfg.Cookie, cfg.UserAgent, cfg.Timeout)
	if err != nil {
		return nil, err
	}
	return &NyaaSource{sourceHTTP: h}, nil
}

func (s *NyaaSource) Search(ctx context.Context, query string) ([]Candidate, error) {
	pageURL := s.searchURL(query)
	data, err := s.fetch(ctx, pageURL)
	if err != nil {
		return nil, err
	}
	doc, err := parseDocument(data)
	if err != nil {
		return nil, &SourceError{Message: "搜索结果页面无法解析"}
	}
	table := firstHTML(doc, func(n *xhtml.Node) bool { return n.Data == "table" && hasClass(n, "torrent-list") })
	out := []Candidate{}
	if table != nil {
		seen := map[string]bool{}
		for _, tr := range findHTML(table, func(n *xhtml.Node) bool { return n.Data == "tr" }) {
			tds := []*xhtml.Node{}
			for c := tr.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == xhtml.ElementNode && c.Data == "td" {
					tds = append(tds, c)
				}
			}
			if len(tds) < 7 {
				continue
			}
			titleLink := firstHTML(tr, func(n *xhtml.Node) bool {
				return n.Data == "a" && strings.HasPrefix(attrOf(n, "href"), "/view/")
			})
			if titleLink == nil {
				continue
			}
			title := cleanTitle(textOf(titleLink))
			if title == "" {
				title = cleanTitle(attrOf(titleLink, "title"))
			}
			m, hash, _, size, ok := firstMagnetInSubtree(tr)
			if !ok || seen[hash] {
				continue
			}
			seen[hash] = true
			if size == 0 {
				size = ParseSize(textOf(tds[3]))
			}
			cand := Candidate{
				ID: hash, Title: title, SizeBytes: size, Source: sourceNyaa, SourceLabel: s.Label(), Magnet: m,
			}
			if img := firstHTML(tds[0], func(n *xhtml.Node) bool { return n.Data == "img" }); img != nil {
				cand.Category = cleanTitle(attrOf(img, "title"))
			}
			cand.Published = cleanTitle(textOf(tds[4]))
			cand.Seeders, _ = strconv.Atoi(strings.TrimSpace(textOf(tds[5])))
			if abs, ok := resolveSameHost(s.baseURL, attrOf(titleLink, "href")); ok {
				cand.DetailURL = abs
			}
			out = append(out, cand)
			if len(out) >= 30 {
				break
			}
		}
	}
	if len(out) == 0 {
		if g := extractGenericCandidates(doc, pageURL, sourceNyaa, s.Label()); len(g) > 0 {
			return g, nil
		}
	}
	return out, nil
}

// SourceConfig configures one source.
type SourceConfig struct {
	BaseURL    string
	SearchPath string
	Cookie     string
	UserAgent  string
	Timeout    time.Duration
}

// BuildSources constructs enabled sources in priority order.
func BuildSources(cfg Config) ([]Source, []SourceStatus) {
	var sources []Source
	var configured []SourceStatus
	add := func(src Source, err error) {
		if err != nil {
			configured = append(configured, SourceStatus{ID: "config", Label: "片源配置", OK: false, Error: err.Error()})
			return
		}
		if src != nil {
			sources = append(sources, src)
		}
	}
	if cfg.HeimaBaseURL != "" {
		s, err := NewHeimaSource(SourceConfig{BaseURL: cfg.HeimaBaseURL, SearchPath: cfg.HeimaSearchPath, Cookie: cfg.HeimaCookie, UserAgent: cfg.SourceUserAgent, Timeout: cfg.SourceTimeout})
		add(s, err)
	}
	if cfg.BitsearchBaseURL != "" {
		s, err := NewBitsearchSource(SourceConfig{BaseURL: cfg.BitsearchBaseURL, SearchPath: cfg.BitsearchSearchPath, Cookie: cfg.BitsearchCookie, UserAgent: cfg.SourceUserAgent, Timeout: cfg.SourceTimeout})
		add(s, err)
	}
	if cfg.NyaaBaseURL != "" {
		s, err := NewNyaaSource(SourceConfig{BaseURL: cfg.NyaaBaseURL, SearchPath: cfg.NyaaSearchPath, Cookie: cfg.NyaaCookie, UserAgent: cfg.SourceUserAgent, Timeout: cfg.SourceTimeout})
		add(s, err)
	}
	sort.SliceStable(sources, func(i, j int) bool { return sourcePriority(sources[i].ID()) < sourcePriority(sources[j].ID()) })
	return sources, configured
}

func sourcePriority(id string) int {
	switch id {
	case sourceHeima:
		return 0
	case sourceBitsearch:
		return 1
	case sourceNyaa:
		return 2
	default:
		return 9
	}
}

func sourceRankNumber(id string) int {
	switch id {
	case sourceHeima:
		return 3
	case sourceBitsearch:
		return 2
	case sourceNyaa:
		return 1
	default:
		return 0
	}
}

func validUTF8(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "")
}
