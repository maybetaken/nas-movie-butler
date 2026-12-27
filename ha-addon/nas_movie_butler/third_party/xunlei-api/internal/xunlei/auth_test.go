package xunlei

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Synthetic UI fragments only. No real device signing seed is checked in.
func dynamicFixture(prefix string) (string, string) {
	var declarations, expression, seed strings.Builder
	expression.WriteString("stamp")
	for i := 0; i < 16; i++ {
		fragment := ""
		if i != 0 {
			fragment = fmt.Sprintf("%s-%02d", prefix, i)
		}
		seed.WriteString(fragment)
		expression.WriteString(fmt.Sprintf("+piece%d()", i))
	}
	// Deliberately reverse declaration order to test actual reference order.
	for i := 15; i >= 0; i-- {
		fragment := ""
		if i != 0 {
			fragment = fmt.Sprintf("%s-%02d", prefix, i)
		}
		fmt.Fprintf(&declarations, "function piece%d(){return%q}", i, fragment)
	}
	fmt.Fprintf(&declarations, `function sign(stamp){return stamp+"."+digest(%s)}`, expression.String())
	return declarations.String(), seed.String()
}

func TestDynamicSeedUsesReferencesWithoutExecutingJavaScript(t *testing.T) {
	fixture, want := dynamicFixture("synthetic")
	if got, ok := dynamicSeed([]byte(fixture)); !ok || got != want {
		t.Fatal("did not recover the ordered sixteen-part fixture")
	}
	other, _ := dynamicFixture("other")
	for name, source := range map[string]string{
		"duplicate definition": fixture + `function piece4(){return"different"}`,
		"duplicate call":       strings.Replace(fixture, "+piece5()", "+piece4()", 1),
		"missing definition":   strings.Replace(fixture, `function piece0(){return""}`, "", 1),
		"argument expression":  strings.Replace(fixture, "piece4()", "piece4(execute())", 1),
		"escaped string":       strings.Replace(fixture, `return"synthetic-04"`, `return"synthetic\x2d04"`, 1),
		"wrong timestamp":      strings.Replace(fixture, `return stamp+"."`, `return other+"."`, 1),
		"too few fragments":    strings.Replace(fixture, "+piece14()+piece15()", "", 1),
		"ambiguous signer":     fixture + other,
	} {
		t.Run(name, func(t *testing.T) {
			if _, ok := dynamicSeed([]byte(source)); ok {
				t.Fatal("unsupported expression was accepted")
			}
		})
	}
}

func TestDynamicTokenUsesServerClockAndRefreshIdentity(t *testing.T) {
	start := time.Now()
	auth := webAuth{seed: "synthetic", serverSeconds: 1234567890, synchronizedAt: start}
	digest := md5.Sum([]byte("1234567892synthetic"))
	want := "1234567892." + hex.EncodeToString(digest[:])
	if got := auth.token(start.Add(2 * time.Second)); got != want {
		t.Fatal("token did not use the server clock")
	}
	if !auth.matches(want) || (webAuth{seed: "rotated"}).matches(want) {
		t.Fatal("refresh identity did not distinguish the seed")
	}
	if auth.token(start.Add(-time.Second)) != signature("1234567890", "synthetic") {
		t.Fatal("clock reversal moved the token backwards")
	}
	if !(webAuth{staticToken: "legacy"}).matches("legacy") || (webAuth{}).matches("") {
		t.Fatal("legacy identity changed")
	}
}

func TestAuthScriptsRemainSameOriginAndUIPath(t *testing.T) {
	c, err := New(Config{BaseURL: "https://example.org/proxy"})
	if err != nil {
		t.Fatal(err)
	}
	page := `<script src="assets/normal.js"></script>
<script nomodule src="assets/legacy.js"></script>
<script type="module" crossorigin src="assets/index.js?v=1&amp;x=2"></script>
<script data-src="assets/hidden.js"></script>
<script src="https://other.example/assets/remote.js"></script>
<script src="//other.example/remote.js"></script>
<script src="../outside.js"></script>
<script src="assets/%2e%2e/%2e%2e/outside.js"></script>
<script src="assets/not-js.json"></script>
<script src="assets/index.js?v=1&amp;x=2"></script>`
	assets := c.authScripts([]byte(page))
	if len(assets) != 2 {
		t.Fatalf("unexpected accepted asset count: %d", len(assets))
	}
	if !strings.Contains(assets[0].Path, "/assets/index.js") || assets[0].Query().Get("x") != "2" {
		t.Fatal("module priority or HTML attributes were lost")
	}
	for _, asset := range assets {
		if asset.Host != c.base.Host || !strings.HasPrefix(asset.Path, c.base.Path+"/") {
			t.Fatal("asset escaped the configured UI")
		}
	}
	var many strings.Builder
	for i := 0; i < 10; i++ {
		fmt.Fprintf(&many, `<script src="assets/%d.js"></script>`, i)
	}
	if len(c.authScripts([]byte(many.String()))) != maxAuthScripts {
		t.Fatal("asset discovery was not bounded")
	}
}

type dynamicBackend struct {
	pages, bundles, clocks, watches, reads, writes atomic.Int32
	denyRead                                       atomic.Bool
	server                                         *httptest.Server
}

func newDynamicBackend(t *testing.T) (*Client, *dynamicBackend) {
	t.Helper()
	b := &dynamicBackend{}
	fixture, seed := dynamicFixture("mock")
	b.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, apiPrefix+"/") {
			t.Error("request escaped UI path")
			http.NotFound(w, r)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, apiPrefix)
		switch path {
		case "/":
			b.pages.Add(1)
			fmt.Fprint(w, `<script type="module" src="assets/index.js"></script><script nomodule src="assets/legacy.js"></script>`)
			return
		case "/assets/index.js":
			b.bundles.Add(1)
			fmt.Fprint(w, fixture)
			return
		case "/device/now":
			b.clocks.Add(1)
			jsonReply(w, map[string]any{"now": 1234567890})
			return
		}
		if r.Header.Get("x-syno-token") != "" {
			t.Error("unexpected platform-session authentication")
		}
		token := r.Header.Get("pan-auth")
		seconds, _, ok := strings.Cut(token, ".")
		stamp, err := strconv.ParseInt(seconds, 10, 64)
		if !ok || err != nil || stamp < 1234567890 || stamp > 1234567900 || signature(seconds, seed) != token || r.URL.Query().Get("pan_auth") != token {
			t.Error("request did not carry a valid dynamic signature in both locations")
			w.WriteHeader(401)
			return
		}
		switch path {
		case "/device/info/watch":
			b.watches.Add(1)
			jsonReply(w, map[string]any{"target": "local-device", "is_connected": true, "user": map[string]string{"id": "synthetic-user"}})
		case "/launcher/status":
			jsonReply(w, map[string]string{"running_version": "3.11.2"})
		case "/drive/v1/tasks":
			b.reads.Add(1)
			if b.denyRead.CompareAndSwap(true, false) {
				w.WriteHeader(401)
				return
			}
			jsonReply(w, map[string]any{"tasks": []any{}})
		case "/method/patch/drive/v1/task":
			b.writes.Add(1)
			w.WriteHeader(401)
		default:
			t.Error("unexpected dynamic backend request")
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(b.server.Close)
	c, err := New(Config{BaseURL: b.server.URL})
	if err != nil {
		t.Fatal(err)
	}
	return c, b
}

func TestDynamicAuthenticationConcurrentClockCacheAndVersion(t *testing.T) {
	c, b := newDynamicBackend(t)
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.ListTasks(context.Background(), ListOptions{}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if b.pages.Load() != 1 || b.bundles.Load() != 1 || b.clocks.Load() != 1 || b.watches.Load() != 1 {
		t.Fatal("concurrent discovery or clock sync was duplicated")
	}
	c.mu.Lock()
	c.auth.synchronizedAt = c.auth.synchronizedAt.Add(-2 * time.Second)
	c.mu.Unlock()
	device, err := c.Device(context.Background())
	if err != nil || device.Version != "3.11.2" || !device.LoggedIn {
		t.Fatalf("dynamic device query failed: %v", err)
	}
	if b.clocks.Load() != 1 {
		t.Fatal("cached server clock caused an extra round trip")
	}
}

func TestDynamicReadRefreshAndMutationNeverRetries(t *testing.T) {
	c, b := newDynamicBackend(t)
	b.denyRead.Store(true)
	if _, err := c.ListTasks(context.Background(), ListOptions{}); err != nil {
		t.Fatal(err)
	}
	if b.reads.Load() != 2 || b.pages.Load() != 2 || b.clocks.Load() != 2 {
		t.Fatal("read did not refresh authentication exactly once")
	}
	err := c.Control(context.Background(), rawTask(t, taskFixture("task-a", "user#download", "PHASE_TYPE_RUNNING")), "pause")
	errorKind(t, err, "unauthorized")
	if b.writes.Load() != 1 || b.pages.Load() != 2 {
		t.Fatal("mutation was replayed after authentication rejection")
	}
}

func TestDynamicAuthenticationRejectsInvalidClock(t *testing.T) {
	fixture, _ := dynamicFixture("clock")
	for _, clock := range []string{`{}`, `{"now":0}`, `{"now":-1}`, `{"now":1.5}`, `{"now":"1234secret"}`, `{"now":9999999999999}`} {
		t.Run(clock, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/device/now") {
					fmt.Fprint(w, clock)
					return
				}
				if strings.HasSuffix(r.URL.Path, "/") {
					fmt.Fprint(w, fixture)
					return
				}
				t.Error("invalid clock reached an authenticated endpoint")
				http.NotFound(w, r)
			}))
			defer s.Close()
			c, _ := New(Config{BaseURL: s.URL})
			_, err := c.Device(context.Background())
			errorKind(t, err, "upstream")
		})
	}
}

func TestStaticLegacyVersionStillAuthenticates(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.URL.Path, apiPrefix) {
		case "/":
			fmt.Fprint(w, `<script>window.uiauth = function(){return 'legacy-token'}</script>`)
		case "/device/info/watch":
			if r.Header.Get("pan-auth") != "legacy-token" {
				t.Error("legacy token changed")
			}
			jsonReply(w, map[string]any{"target": "legacy-device", "is_connected": true})
		case "/launcher/status":
			jsonReply(w, map[string]string{"running_version": "3.23.5"})
		default:
			t.Error("legacy engine received a dynamic-auth request")
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	c, _ := New(Config{BaseURL: s.URL})
	device, err := c.Device(context.Background())
	if err != nil || device.Version != "3.23.5" {
		t.Fatalf("legacy compatibility failed: %v", err)
	}
}

func TestAuthBundleRedirectCannotLeaveUIPath(t *testing.T) {
	var escaped atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case apiPrefix + "/":
			fmt.Fprint(w, `<script type="module" src="assets/redirect.js"></script>`)
		case apiPrefix + "/assets/redirect.js":
			http.Redirect(w, r, "/outside.js", http.StatusFound)
		default:
			escaped.Add(1)
			fmt.Fprint(w, "private-content-must-not-be-fetched")
		}
	}))
	defer s.Close()
	c, _ := New(Config{BaseURL: s.URL})
	_, err := c.Device(context.Background())
	errorKind(t, err, "upstream")
	if escaped.Load() != 0 || strings.Contains(err.Error(), "private-content") {
		t.Fatal("bundle redirect escaped its UI scope or reflected private content")
	}
}
