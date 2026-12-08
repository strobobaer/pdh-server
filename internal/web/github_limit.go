package web

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// githubRateLimitError: GitHub lässt ohne Anmeldung nur 60 Abfragen je Stunde und
// Internet-Adresse zu (alle Rechner hinter einer Adresse teilen sich das).
type githubRateLimitError struct {
	Reset time.Time // Zeitpunkt, ab dem es wieder geht; Null = unbekannt
}

func (e *githubRateLimitError) Error() string {
	msg := "GitHub lässt gerade keine weiteren Abfragen zu (Grenze von 60 je Stunde für dieses Netz erreicht)."
	if !e.Reset.IsZero() {
		msg += " Wieder möglich ab " + githubResetLabel(e.Reset, time.Now()) + "."
	}
	return msg
}

// githubResetLabel: Ortszeit; an einem anderen Tag mit Datum.
func githubResetLabel(reset, now time.Time) string {
	reset, now = reset.Local(), now.Local()
	if reset.Format("2006-01-02") == now.Format("2006-01-02") {
		return reset.Format("15:04") + " Uhr"
	}
	return reset.Format("02.01.2006 15:04") + " Uhr"
}

// githubLimitFrom erkennt die Abfragegrenze an Statuscode und Kopfzeilen:
// 403/429 mit X-RateLimit-Remaining: 0 oder mit Retry-After.
func githubLimitFrom(resp *http.Response, now time.Time) (*githubRateLimitError, bool) {
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusTooManyRequests {
		return nil, false
	}
	retry := strings.TrimSpace(resp.Header.Get("Retry-After"))
	remaining := strings.TrimSpace(resp.Header.Get("X-RateLimit-Remaining"))
	if retry == "" && remaining != "0" && resp.StatusCode != http.StatusTooManyRequests {
		return nil, false
	}
	e := &githubRateLimitError{}
	if retry != "" {
		if s, err := strconv.Atoi(retry); err == nil && s >= 0 {
			e.Reset = now.Add(time.Duration(s) * time.Second)
		} else if t, err := http.ParseTime(retry); err == nil {
			e.Reset = t
		}
	}
	if e.Reset.IsZero() {
		if s, err := strconv.ParseInt(strings.TrimSpace(resp.Header.Get("X-RateLimit-Reset")), 10, 64); err == nil && s > 0 {
			e.Reset = time.Unix(s, 0)
		}
	}
	return e, true
}

const githubRetryKey = "update_github_retry_at"

// githubRetryAt: gemerkter Zeitpunkt, vor dem keine API-Abfrage gesendet wird.
func (h *Handler) githubRetryAt(ctx context.Context) time.Time {
	t, _ := time.Parse(time.RFC3339, h.getUpdateSetting(ctx, githubRetryKey, ""))
	return t
}

// githubBlocked: Sperre aktiv? Liefert den Fehler mit dem Zeitpunkt.
func (h *Handler) githubBlocked(ctx context.Context) error {
	if t := h.githubRetryAt(ctx); t.After(time.Now()) {
		return &githubRateLimitError{Reset: t}
	}
	return nil
}

// noteGitHubLimit merkt den Zeitpunkt (mindestens eine Minute, höchstens 2 Stunden voraus).
func (h *Handler) noteGitHubLimit(ctx context.Context, e *githubRateLimitError) {
	t := e.Reset
	now := time.Now()
	if t.Before(now.Add(time.Minute)) {
		t = now.Add(time.Minute)
	}
	if t.After(now.Add(2 * time.Hour)) {
		t = now.Add(2 * time.Hour)
	}
	e.Reset = t
	_ = h.setUpdateSetting(ctx, githubRetryKey, t.UTC().Format(time.RFC3339))
}

// handleGitHubLimit: Die API ist gesperrt. Die Version (VERSION, CHANGELOG) kommt trotzdem über
// raw.githubusercontent.com; gespeichert wird nur der Hinweis, keine rohe HTTP-Meldung.
func (h *Handler) handleGitHubLimit(ctx context.Context, e *githubRateLimitError) error {
	h.noteGitHubLimit(ctx, e)
	h.recordUpdateCheckError(ctx, fmt.Errorf("%s Die Version wurde trotzdem geprüft; die Liste der Änderungen (Commits) fehlt bis dahin.", e.Error()))
	h.checkGitHubVersion(ctx)
	return e
}
