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
			if !strings.Contains(msg, "Grenze von 60 je Stunde") || !strings.Contains(msg, "Wieder möglich ab ") || strings.Contains(msg, "HTTP") {
				t.Errorf("%s: Text %q", c.name, msg)
			}
		} else if !strings.Contains(err.Error(), "GitHub antwortet mit HTTP") {
			t.Errorf("%s: alter Text fehlt: %v", c.name, err)
		}
	}
}

func itoa64(n int64) string    { return strconv.FormatInt(n, 10) }
func formatInt(n int64) string { return strconv.FormatInt(n, 10) }

// Grenze erreicht: Version kommt über raw, Hinweis statt HTTP-Meldung, danach keine API-Abfrage mehr bis zum Reset.
func TestCheckGitHubUpdateLimitFallbackAndBlock(t *testing.T) {
	var api, raw atomic.Int32
	reset := time.Now().Add(30 * time.Minute)
	ghTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", formatInt(reset.Unix()))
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
	h.checkUpdateIfDue(ctx)
	if api.Load() != apiBefore || raw.Load() != rawBefore {
		t.Errorf("trotz Sperre gesendet: API %d→%d, raw %d→%d", apiBefore, api.Load(), rawBefore, raw.Load())
	}
	// Sperre abgelaufen: es wird wieder gefragt
	_ = h.setUpdateSetting(ctx, githubRetryKey, time.Now().Add(-time.Minute).UTC().Format(time.RFC3339))
	_ = h.checkGitHubUpdate(ctx)
	if api.Load() != apiBefore+1 {
		t.Errorf("nach Ablauf keine Abfrage")
	}
}
