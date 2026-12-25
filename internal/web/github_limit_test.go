package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// ghRewrite leitet api.github.com und raw.githubusercontent.com an einen Testserver um.
type ghRewrite struct{ target *url.URL }

func (g ghRewrite) RoundTrip(r *http.Request) (*http.Response, error) {
	c := r.Clone(r.Context())
	if r.URL.Host == "raw.githubusercontent.com" {
		c.URL.Path = "/raw" + r.URL.Path
	} else {
		c.URL.Path = "/api" + r.URL.Path
	}
	c.URL.Scheme, c.URL.Host = g.target.Scheme, g.target.Host
	return http.DefaultTransport.RoundTrip(c)
}

func ghTestServer(t *testing.T, api http.HandlerFunc, apiHits, rawHits *atomic.Int32) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/raw/") {
			rawHits.Add(1)
			if strings.HasSuffix(r.URL.Path, "/VERSION") {
				_, _ = w.Write([]byte("99.0.0\n"))
				return
			}
			_, _ = w.Write([]byte("## [99.0.0] – 2099-01-01\n\n### Neu\n\n- Test\n"))
			return
		}
		apiHits.Add(1)
		api(w, r)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	old := http.DefaultClient.Transport
	http.DefaultClient.Transport = ghRewrite{u}
	t.Cleanup(func() { http.DefaultClient.Transport = old })
}

func TestFetchGitHubJSONLimit(t *testing.T) {
	reset := time.Now().Add(20 * time.Minute).Truncate(time.Second)
	for _, c := range []struct {
		name   string
		status int
		hdr    map[string]string
		limit  bool
	}{
		{"403 Remaining 0", 403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": itoa64(reset.Unix())}, true},
		{"429 Retry-After", 429, map[string]string{"Retry-After": "1200"}, true},
		{"403 Retry-After", 403, map[string]string{"Retry-After": "1200"}, true},
		{"403 ohne Grenze", 403, map[string]string{"X-RateLimit-Remaining": "12"}, false},
		{"500", 500, nil, false},
	} {
		var api, raw atomic.Int32
		ghTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			for k, v := range c.hdr {
				w.Header().Set(k, v)
			}
			http.Error(w, "x", c.status)
		}, &api, &raw)
		var out struct{}
		err := fetchGitHubJSON(context.Background(), "https://api.github.com/repos/x/commits/main", &out)
		var rl *githubRateLimitError
		if got := errors.As(err, &rl); got != c.limit {
			t.Fatalf("%s: Grenze erkannt=%v, Fehler %v", c.name, got, err)
		}
		if c.limit {
			if d := time.Until(rl.Reset); d < 15*time.Minute || d > 25*time.Minute {
				t.Errorf("%s: Zeitpunkt %v", c.name, rl.Reset)
			}
			msg := rl.Error()
			wantTxt := "Grenze von 60 je Stunde"
			if rl.Secondary {
				wantTxt = "zu viele Abfragen"
			}
			if !strings.Contains(msg, wantTxt) || (rl.Secondary == strings.Contains(msg, "60 je Stunde")) || !strings.Contains(msg, "Wieder möglich ab ") || strings.Contains(msg, "HTTP") {
				t.Errorf("%s: Text %q", c.name, msg)
			}
		} else if !strings.Contains(err.Error(), "GitHub antwortet mit HTTP") {
			t.Errorf("%s: alter Text fehlt: %v", c.name, err)
		}
	}
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }

func limitResp(status int, hdr map[string]string) *http.Response {
	r := &http.Response{StatusCode: status, Header: http.Header{}}
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	return r
}

// G4/G5/G6: Zeitpunkt aus Reset und Retry-After, sekundäre Grenze, Aufrunden.
func TestGitHubLimitFrom(t *testing.T) {
	now := time.Now()
	// primär: der spätere Zeitpunkt gewinnt
	e, ok := githubLimitFrom(limitResp(403, map[string]string{"X-RateLimit-Remaining": "0",
		"X-RateLimit-Reset": itoa64(now.Add(10 * time.Minute).Unix()), "Retry-After": "1800"}), nil, now)
	if !ok || e.Secondary || e.Reset.Sub(now) < 29*time.Minute {
		t.Errorf("primär: %+v", e)
	}
	e, _ = githubLimitFrom(limitResp(403, map[string]string{"X-RateLimit-Remaining": "0",
		"X-RateLimit-Reset": itoa64(now.Add(40 * time.Minute).Unix()), "Retry-After": "60"}), nil, now)
	if e.Reset.Sub(now) < 39*time.Minute {
		t.Errorf("Reset später als Retry-After: %v", e.Reset.Sub(now))
	}
	// sekundär ohne Retry-After: eine Minute, nicht der Reset des Kontingents
	e, ok = githubLimitFrom(limitResp(429, map[string]string{"X-RateLimit-Remaining": "40",
		"X-RateLimit-Reset": itoa64(now.Add(50 * time.Minute).Unix())}), nil, now)
	if !ok || !e.Secondary || e.Reset.Sub(now) != time.Minute {
		t.Errorf("sekundär: %+v", e)
	}
	if strings.Contains(e.Error(), "60 je Stunde") {
		t.Errorf("Text sekundär: %s", e.Error())
	}
	e, _ = githubLimitFrom(limitResp(403, map[string]string{"X-RateLimit-Remaining": "40", "Retry-After": "300"}), nil, now)
	if !e.Secondary || e.Reset.Sub(now) != 300*time.Second {
		t.Errorf("sekundär mit Retry-After: %+v", e)
	}
	// H1: 403 ohne Retry-After mit Rest-Kontingent – nur mit dem Text der sekundären Grenze
	body := []byte(`{"message":"You have exceeded a secondary rate limit. Please wait a few minutes"}`)
	e, ok = githubLimitFrom(limitResp(403, map[string]string{"X-RateLimit-Remaining": "40"}), body, now)
	if !ok || !e.Secondary || e.Reset.Sub(now) != time.Minute {
		t.Errorf("403 mit Text: %+v ok=%v", e, ok)
	}
	if _, ok = githubLimitFrom(limitResp(403, map[string]string{"X-RateLimit-Remaining": "40"}), []byte(`{"message":"Resource not accessible"}`), now); ok {
		t.Error("anderes 403 darf keine Grenze sein")
	}
	// Aufrunden auf die nächste Minute
	loc := time.Date(2026, 12, 8, 6, 19, 1, 0, time.Local)
	if got := githubResetLabel(loc, loc); got != "06:20 Uhr" {
		t.Errorf("aufrunden: %s", got)
	}
	if got := githubResetLabel(loc.Add(-time.Second), loc); got != "06:19 Uhr" {
		t.Errorf("volle Minute: %s", got)
	}
}

// G1: Eine erfolgreiche, vor der Sperre gestartete Prüfung löscht eine inzwischen gesetzte Sperre nicht;
// parallele Prüfungen laufen nacheinander.
func TestGitHubRetryNotClearedByOlderCheck(t *testing.T) {
	var api, raw atomic.Int32
	h := &Handler{}
	ctx := context.Background()
	newer := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	ghTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/commits/") {
			// während die Prüfung läuft, setzt „jemand anders“ die Sperre
			_ = h.setUpdateSetting(ctx, githubRetryKey, newer)
			_, _ = w.Write([]byte(`{"sha":"abc"}`))
			return
		}
		http.Error(w, "x", 500)
	}, &api, &raw)
	_ = h.checkGitHubUpdate(ctx) // endet mit Fehler beim Vergleich, Sperre bleibt
	if got := h.getUpdateSetting(ctx, githubRetryKey, ""); got != newer {
		t.Errorf("Sperre gelöscht: %q", got)
	}
	h2 := &Handler{buildCommit: ""}
	ghTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = h2.setUpdateSetting(ctx, githubRetryKey, newer)
		_, _ = w.Write([]byte(`{"sha":"abc"}`))
	}, &api, &raw)
	if err := h2.checkGitHubUpdate(ctx); err != nil {
		t.Fatal(err)
	}
	if got := h2.getUpdateSetting(ctx, githubRetryKey, ""); got != newer {
		t.Errorf("erfolgreiche Prüfung hat neuere Sperre gelöscht: %q", got)
	}
}

// G3: Kann die Version nicht gelesen werden, steht der Satz „trotzdem geprüft“ nicht im Hinweis.
func TestGitHubLimitHintWithoutVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", 500) }))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	old := http.DefaultClient.Transport
	http.DefaultClient.Transport = ghRewrite{u}
	defer func() { http.DefaultClient.Transport = old }()
	h := &Handler{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // der Rest der Prüfung ist verbraucht – die Sperre wird trotzdem gemerkt
	_ = h.handleGitHubLimit(ctx, &githubRateLimitError{Reset: time.Now().Add(10 * time.Minute)})
	if h.githubRetryAt(context.Background()).IsZero() {
		t.Error("Sperre nicht gemerkt")
	}
	if msg := h.getUpdateSetting(context.Background(), "update_last_check_error", ""); strings.Contains(msg, "trotzdem geprüft") || !strings.Contains(msg, "nicht geprüft") {
		t.Errorf("Hinweis: %q", msg)
	}
}

// Grenze erreicht: Version kommt über raw, Hinweis statt HTTP-Meldung, danach keine API-Abfrage mehr bis zum Reset.
func TestCheckGitHubUpdateLimitFallbackAndBlock(t *testing.T) {
	var api, raw atomic.Int32
	reset := time.Now().Add(30 * time.Minute)
	ghTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", itoa64(reset.Unix()))
		http.Error(w, "limit", 403)
	}, &api, &raw)
	h := &Handler{}
	ctx := context.Background()
	err := h.checkGitHubUpdate(ctx)
	var rl *githubRateLimitError
	if !errors.As(err, &rl) {
		t.Fatalf("Grenzfehler erwartet: %v", err)
	}
	if api.Load() != 1 || raw.Load() < 1 {
		t.Fatalf("API %d, raw %d", api.Load(), raw.Load())
	}
	if v := h.getUpdateSetting(ctx, "update_latest_version", ""); v != "99.0.0" {
		t.Errorf("Version über raw: %q", v)
	}
	msg := h.getUpdateSetting(ctx, "update_last_check_error", "")
	if !strings.Contains(msg, "Wieder möglich ab") || !strings.Contains(msg, "Commits") || strings.Contains(msg, "HTTP") {
		t.Errorf("Hinweis: %q", msg)
	}
	if h.githubRetryAt(ctx).IsZero() {
		t.Fatal("update_github_retry_at nicht gemerkt")
	}
	// von Hand und automatisch: nichts mehr senden
	apiBefore, rawBefore := api.Load(), raw.Load()
	if err := h.checkGitHubUpdate(ctx); !errors.As(err, &rl) {
		t.Errorf("Sperre erwartet: %v", err)
	}
	if api.Load() != apiBefore || raw.Load() <= rawBefore {
		t.Errorf("von Hand während der Sperre: API %d→%d (keine), raw %d→%d (weiter)", apiBefore, api.Load(), rawBefore, raw.Load())
	}
	rawBefore = raw.Load()
	h.checkUpdateIfDue(ctx)
	if api.Load() != apiBefore || raw.Load() != rawBefore {
		t.Errorf("automatisch trotz Sperre gesendet: API %d→%d, raw %d→%d", apiBefore, api.Load(), rawBefore, raw.Load())
	}
	// Sperre abgelaufen: es wird wieder gefragt
	_ = h.setUpdateSetting(ctx, githubRetryKey, time.Now().Add(-time.Minute).UTC().Format(time.RFC3339))
	_ = h.checkGitHubUpdate(ctx)
	if api.Load() != apiBefore+1 {
		t.Errorf("nach Ablauf keine Abfrage")
	}
}

// H4: Die Art der Grenze wird mit der Sperre gespeichert; githubBlocked stellt den richtigen Text her.
func TestGitHubBlockedKeepsKind(t *testing.T) {
	var api, raw atomic.Int32
	ghTestServer(t, func(w http.ResponseWriter, r *http.Request) {}, &api, &raw)
	ctx := context.Background()
	for _, secondary := range []bool{true, false} {
		h := &Handler{}
		_ = h.handleGitHubLimit(ctx, &githubRateLimitError{Reset: time.Now().Add(10 * time.Minute), Secondary: secondary})
		var rl *githubRateLimitError
		if !errors.As(h.githubBlocked(ctx), &rl) || rl.Secondary != secondary {
			t.Fatalf("Art verloren: %+v", rl)
		}
		if strings.Contains(rl.Error(), "60 je Stunde") == secondary {
			t.Errorf("Text passt nicht zur Art (sekundär=%v): %s", secondary, rl.Error())
		}
	}
}

func TestParseGitHubRetryOneValue(t *testing.T) {
	at, sec := parseGitHubRetry("2026-12-08T06:20:00Z secondary")
	if !sec || at.IsZero() {
		t.Fatalf("sekundär nicht erkannt: %v %v", at, sec)
	}
	at, sec = parseGitHubRetry("2026-12-08T06:20:00Z")
	if sec || at.IsZero() {
		t.Fatalf("primär falsch gelesen: %v %v", at, sec)
	}
	if at, _ = parseGitHubRetry(""); !at.IsZero() {
		t.Fatal("leerer Wert muss keine Sperre sein")
	}
}

// Jede Abfrage bei GitHub hat ihr eigenes Zeitlimit: ein langsamer Vergleich
// darf nicht daran scheitern, dass die Abfrage davor Zeit verbraucht hat.
func TestCheckGitHubUpdateTimeoutPerRequest(t *testing.T) {
	old := githubRequestTimeout
	githubRequestTimeout = 600 * time.Millisecond
	t.Cleanup(func() { githubRequestTimeout = old })
	var api, raw atomic.Int32
	ghTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		if strings.Contains(r.URL.Path, "/compare/") {
			_, _ = w.Write([]byte(`{"status":"ahead","ahead_by":1}`))
			return
		}
		_, _ = w.Write([]byte(`{"sha":"def"}`))
	}, &api, &raw)
	h := &Handler{buildCommit: "abc"}
	if err := h.checkGitHubUpdate(context.Background()); err != nil {
		t.Fatalf("Update-Prüfung: %v", err)
	}
	if got := api.Load(); got != 2 {
		t.Errorf("API-Abfragen: %d, erwartet 2", got)
	}
}
