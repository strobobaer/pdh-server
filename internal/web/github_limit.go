package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// githubCheckMu: höchstens eine GitHub-Prüfung zur Zeit (Knopf und Takt).
var githubCheckMu sync.Mutex

// githubRateLimitError: GitHub begrenzt die Abfragen. Primär: ohne Anmeldung nur 60 je Stunde und
// Internet-Adresse (alle Rechner hinter einer Adresse teilen sich das). Sekundär: zu viele Abfragen
// in kurzer Zeit (Remaining > 0), Wartezeit aus Retry-After, sonst eine Minute.
type githubRateLimitError struct {
	Reset     time.Time // Zeitpunkt, ab dem es wieder geht; Null = unbekannt
	Secondary bool
}

func (e *githubRateLimitError) Error() string {
	msg := "GitHub lässt gerade keine weiteren Abfragen zu (Grenze von 60 je Stunde für dieses Netz erreicht)."
	if e.Secondary {
		msg = "GitHub bremst gerade zu viele Abfragen."
	}
	if !e.Reset.IsZero() {
		msg += " Wieder möglich ab " + githubResetLabel(e.Reset, time.Now()) + "."
	}
	return msg
}

// githubResetLabel: Ortszeit, auf die nächste Minute aufgerundet; an einem anderen Tag mit Datum.
func githubResetLabel(reset, now time.Time) string {
	reset, now = reset.Local(), now.Local()
	if t := reset.Truncate(time.Minute); t.Before(reset) {
		reset = t.Add(time.Minute)
	}
	if reset.Format("2006-01-02") == now.Format("2006-01-02") {
		return reset.Format("15:04") + " Uhr"
	}
	return reset.Format("02.01.2006 15:04") + " Uhr"
}

// githubLimitFrom erkennt die Abfragegrenze an Statuscode und Kopfzeilen:
// 403/429 mit X-RateLimit-Remaining: 0 (primär) oder mit Retry-After bzw. 429 (sekundär).
// Bei Remaining 0 gilt der spätere Zeitpunkt aus X-RateLimit-Reset und Retry-After.
// Ein 403 ohne Retry-After und mit Rest-Kontingent gilt nur dann als sekundäre Grenze, wenn die
// Antwort (body, gekürzt) „secondary rate limit“ nennt; andere 403 bleiben Fehler wie bisher.
func githubLimitFrom(resp *http.Response, body []byte, now time.Time) (*githubRateLimitError, bool) {
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusTooManyRequests {
		return nil, false
	}
	retryHdr := strings.TrimSpace(resp.Header.Get("Retry-After"))
	primary := strings.TrimSpace(resp.Header.Get("X-RateLimit-Remaining")) == "0"
	if !primary && retryHdr == "" && resp.StatusCode != http.StatusTooManyRequests &&
		!strings.Contains(strings.ToLower(string(body)), "secondary rate limit") {
		return nil, false
	}
	var retry, reset time.Time
	if s, err := strconv.Atoi(retryHdr); err == nil && s >= 0 {
		retry = now.Add(time.Duration(s) * time.Second)
	} else if t, err := http.ParseTime(retryHdr); err == nil {
		retry = t
	}
	if s, err := strconv.ParseInt(strings.TrimSpace(resp.Header.Get("X-RateLimit-Reset")), 10, 64); err == nil && s > 0 {
		reset = time.Unix(s, 0)
	}
	e := &githubRateLimitError{Secondary: !primary}
	if primary {
		e.Reset = reset
		if retry.After(e.Reset) {
			e.Reset = retry
		}
	} else {
		e.Reset = retry
		if e.Reset.IsZero() {
			e.Reset = now.Add(time.Minute)
		}
	}
	return e, true
}

const (
	// Zeitpunkt und Art in einem Wert („<RFC3339>“ oder „<RFC3339> secondary“), damit beide immer
	// zusammen geschrieben und gelöscht werden.
	githubRetryKey    = "update_github_retry_at"
	githubStepTimeout = 10 * time.Second // Zeitbudget je Schritt
)

// githubStep: eigenes, frisches Zeitbudget für einen Schritt (unabhängig vom Rest der Prüfung).
func githubStep(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), githubStepTimeout)
}

// githubRetryAt: gemerkter Zeitpunkt, vor dem keine API-Abfrage gesendet wird.
func (h *Handler) githubRetryAt(ctx context.Context) time.Time {
	t, _ := parseGitHubRetry(h.getUpdateSetting(ctx, githubRetryKey, ""))
	return t
}

// parseGitHubRetry: Zeitpunkt und ob es die sekundäre Grenze ist.
func parseGitHubRetry(v string) (time.Time, bool) {
	at, kind, _ := strings.Cut(strings.TrimSpace(v), " ")
	t, _ := time.Parse(time.RFC3339, at)
	return t, kind == "secondary"
}

// githubBlocked: Sperre aktiv? Liefert den Fehler mit dem Zeitpunkt.
func (h *Handler) githubBlocked(ctx context.Context) error {
	if t, sec := parseGitHubRetry(h.getUpdateSetting(ctx, githubRetryKey, "")); t.After(time.Now()) {
		return &githubRateLimitError{Reset: t, Secondary: sec}
	}
	return nil
}

// clampGitHubReset: mindestens eine Minute, höchstens 2 Stunden voraus.
func clampGitHubReset(t, now time.Time) time.Time {
	if t.Before(now.Add(time.Minute)) {
		return now.Add(time.Minute)
	}
	if t.After(now.Add(2 * time.Hour)) {
		return now.Add(2 * time.Hour)
	}
	return t
}

// handleGitHubLimit: Die API ist gesperrt. Der Zeitpunkt wird gemerkt, die Version (VERSION,
// CHANGELOG) kommt trotzdem über raw.githubusercontent.com. Gespeichert wird nur der Hinweis, keine
// rohe HTTP-Meldung. Eigenes, frisches Zeitbudget – nicht der Rest der Prüfung.
func (h *Handler) handleGitHubLimit(ctx context.Context, e *githubRateLimitError) error {
	e.Reset = clampGitHubReset(e.Reset, time.Now())
	val := e.Reset.UTC().Format(time.RFC3339)
	if e.Secondary {
		val += " secondary"
	}
	step, cancel := githubStep(ctx)
	err := h.setUpdateSetting(step, githubRetryKey, val)
	cancel()
	if err != nil {
		componentLog("update").Warn().Err(err).Msg("github-sperre konnte nicht gemerkt werden")
	}
	h.recordLimitHint(ctx, e)
	return e
}

// recordLimitHint: Version über raw prüfen und den Hinweis speichern; der Satz „Version geprüft“
// steht nur, wenn wirklich eine gelesen wurde.
func (h *Handler) recordLimitHint(ctx context.Context, e *githubRateLimitError) {
	msg := e.Error() + " Auch die Version konnte nicht geprüft werden."
	// jeder Schritt (VERSION, CHANGELOG, Speichern, Hinweis) mit eigenem Zeitbudget
	if h.checkGitHubVersion(context.WithoutCancel(ctx)) {
		msg = e.Error() + " Die Version wurde trotzdem geprüft; die Liste der Änderungen (Commits) fehlt bis dahin."
	}
	step, cancel := githubStep(ctx)
	defer cancel()
	h.recordUpdateCheckError(step, errors.New(msg))
}
