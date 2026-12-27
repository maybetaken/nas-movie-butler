package xunlei

import (
	"context"
	"crypto/md5" // The upstream web protocol requires MD5, not password hashing.
	"encoding/hex"
	"html"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const maxAuthScripts = 4

var (
	tokenPattern           = regexp.MustCompile(`(?s)(?:function\s+uiauth\s*\([^)]*\)|(?:window\.)?uiauth\s*=\s*function\s*\([^)]*\))\s*\{\s*return\s*["']([^"'\r\n]+)["']`)
	scriptPattern          = regexp.MustCompile(`(?is)<script\b([^>]*)>`)
	attributePattern       = regexp.MustCompile(`(?:^|\s)([A-Za-z][A-Za-z0-9_:-]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+)))?`)
	literalFunctionPattern = regexp.MustCompile(`function\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*\(\s*\)\s*\{\s*return\s*(?:"([^"\\\r\n]*)"|'([^'\\\r\n]*)')\s*;?\s*\}`)
	signerPattern          = regexp.MustCompile(`function\s+[A-Za-z_$][A-Za-z0-9_$]*\s*\(\s*([A-Za-z_$][A-Za-z0-9_$]*)\s*\)\s*\{\s*return\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*\+\s*["']\.["']\s*\+\s*[A-Za-z_$][A-Za-z0-9_$]*\s*\(([^{};]{1,1000})\)\s*;?\s*\}`)
	functionCallPattern    = regexp.MustCompile(`^([A-Za-z_$][A-Za-z0-9_$]*)\s*\(\s*\)$`)
	secondsPattern         = regexp.MustCompile(`^[0-9]{1,12}$`)
)

// webAuth describes only the two bundled UI protocols we understand. It never
// executes downloaded JavaScript. All fields remain internal to the client.
type webAuth struct {
	staticToken    string
	seed           string
	serverSeconds  int64
	synchronizedAt time.Time
}

func (a webAuth) available() bool { return a.staticToken != "" || a.seed != "" }

func signature(seconds, seed string) string {
	digest := md5.Sum([]byte(seconds + seed))
	return seconds + "." + hex.EncodeToString(digest[:])
}

func (a webAuth) token(now time.Time) string {
	if a.seed == "" {
		return a.staticToken
	}
	// Match the UI's server-clock adjustment without a network round trip for
	// every operation. Cache expiry/auth rejection resynchronizes this clock.
	elapsed := now.Sub(a.synchronizedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	return signature(strconv.FormatInt(a.serverSeconds+int64(elapsed/time.Second), 10), a.seed)
}

func (a webAuth) matches(token string) bool {
	if a.seed == "" {
		return a.staticToken != "" && a.staticToken == token
	}
	seconds, _, ok := strings.Cut(token, ".")
	return ok && secondsPattern.MatchString(seconds) && signature(seconds, a.seed) == token
}

// dynamicSeed accepts the bounded, sixteen-string concatenation used by the
// bundled ARM UI. Minifier identifiers and declaration order may change. More
// elaborate expressions, escapes, duplicate definitions and ambiguous signers
// fail closed rather than introducing a general JavaScript interpreter.
func dynamicSeed(source []byte) (string, bool) {
	literals := map[string]string{}
	duplicates := map[string]bool{}
	for _, match := range literalFunctionPattern.FindAllSubmatch(source, -1) {
		name := string(match[1])
		if _, present := literals[name]; present {
			duplicates[name] = true
		}
		value := match[2]
		if value == nil {
			value = match[3]
		}
		if len(value) > 4096 {
			continue
		}
		literals[name] = string(value)
	}
	seed := ""
	for _, match := range signerPattern.FindAllSubmatch(source, -1) {
		if string(match[1]) != string(match[2]) {
			continue
		}
		terms := strings.Split(string(match[3]), "+")
		// Upstream UIs have shipped both fifteen-fragment and sixteen-fragment
		// seeds. Anything materially shorter is not a protocol we understand.
		calls := len(terms) - 1
		if (calls != 16 && calls != 15) || strings.TrimSpace(terms[0]) != string(match[1]) {
			continue
		}
		var joined strings.Builder
		used := map[string]bool{}
		valid := true
		for _, term := range terms[1:] {
			call := functionCallPattern.FindStringSubmatch(strings.TrimSpace(term))
			if len(call) != 2 {
				valid = false
				break
			}
			name := call[1]
			value, present := literals[name]
			if !present || duplicates[name] || used[name] {
				valid = false
				break
			}
			used[name] = true
			joined.WriteString(value)
		}
		if !valid || joined.Len() == 0 || joined.Len() > 16<<10 {
			continue
		}
		if seed != "" && seed != joined.String() {
			return "", false
		}
		seed = joined.String()
	}
	return seed, seed != ""
}

func (c *Client) authScripts(page []byte) []*url.URL {
	type script struct {
		url    *url.URL
		module bool
	}
	var scripts []script
	seen := map[string]bool{}
	root := *c.base
	root.Path += "/"
	root.RawPath = ""
	for _, match := range scriptPattern.FindAllSubmatch(page, -1) {
		attributes := map[string]string{}
		for _, attr := range attributePattern.FindAllSubmatch(match[1], -1) {
			value := string(attr[2])
			if attr[3] != nil {
				value = string(attr[3])
			}
			if attr[4] != nil {
				value = string(attr[4])
			}
			attributes[strings.ToLower(string(attr[1]))] = html.UnescapeString(value)
		}
		if _, legacy := attributes["nomodule"]; legacy {
			continue
		}
		src := attributes["src"]
		if src == "" || len(src) > 2048 {
			continue
		}
		ref, err := url.Parse(src)
		if err != nil || ref.User != nil || ref.Fragment != "" {
			continue
		}
		asset := root.ResolveReference(ref)
		if asset.Scheme != root.Scheme || asset.Host != root.Host || path.Clean(asset.Path) != asset.Path || !strings.HasPrefix(asset.Path, root.Path) || !strings.HasSuffix(strings.ToLower(asset.Path), ".js") {
			continue
		}
		if seen[asset.String()] {
			continue
		}
		seen[asset.String()] = true
		scripts = append(scripts, script{asset, strings.EqualFold(attributes["type"], "module")})
	}
	sort.SliceStable(scripts, func(i, j int) bool { return scripts[i].module && !scripts[j].module })
	urls := make([]*url.URL, 0, maxAuthScripts)
	for _, script := range scripts {
		if len(urls) == maxAuthScripts {
			break
		}
		urls = append(urls, script.url)
	}
	return urls
}

func authUnavailable() *Error {
	return &Error{Kind: "unauthorized", Status: 502, Message: "could not discover a supported Xunlei web authentication protocol"}
}

func (c *Client) discoverAuth(ctx context.Context) (webAuth, error) {
	page, err := c.exchange(ctx, http.MethodGet, "/", "", nil, nil, "", false)
	if err != nil {
		return webAuth{}, err
	}
	if match := tokenPattern.FindSubmatch(page); len(match) == 2 {
		token := html.UnescapeString(string(match[1]))
		if token == "" || strings.ContainsAny(token, "\r\n") {
			return webAuth{}, malformed(false)
		}
		return webAuth{staticToken: token}, nil
	}
	seed, found := dynamicSeed(page)
	if !found {
		var firstError error
		for _, asset := range c.authScripts(page) {
			path := strings.TrimPrefix(asset.EscapedPath(), c.base.EscapedPath())
			bundle, fetchErr := c.exchange(ctx, http.MethodGet, path, "", asset.Query(), nil, "", false)
			if fetchErr != nil {
				if firstError == nil {
					firstError = fetchErr
				}
				continue
			}
			if seed, found = dynamicSeed(bundle); found {
				break
			}
		}
		if !found {
			if firstError != nil {
				return webAuth{}, firstError
			}
			return webAuth{}, authUnavailable()
		}
	}
	clock, err := c.exchange(ctx, http.MethodGet, "/device/now", "", nil, nil, "", false)
	if err != nil {
		return webAuth{}, err
	}
	obj, err := decodeResponse(clock, false)
	if err != nil {
		return webAuth{}, err
	}
	seconds := scalar(obj["now"])
	if !secondsPattern.MatchString(seconds) {
		return webAuth{}, malformed(false)
	}
	now, err := strconv.ParseInt(seconds, 10, 64)
	if err != nil || now <= 0 {
		return webAuth{}, malformed(false)
	}
	return webAuth{seed: seed, serverSeconds: now, synchronizedAt: time.Now()}, nil
}
