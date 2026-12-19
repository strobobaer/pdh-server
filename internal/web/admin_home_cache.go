package web

// Freigaben der Abteilungsgrenze im Zwischenspeicher Valkey (Entwurf Valkey, „kleine Fassung“, Stelle 1).
//
// Ist der Zwischenspeicher eingeschaltet, ist er für die Freigaben maßgeblich (adminHomeGrantedUntil liest nur von dort).
// Fail-closed: Ist Valkey nicht erreichbar oder der Bereich nach einem gescheiterten Zurückziehen gesperrt, gibt es keine
// Freigabe – die Person gibt das Kennwort neu ein (lästig, nie unsicherer). Die Freigaben stehen zusätzlich im Speicher
// des Servers (adminHomeGrants); sie werden nur gelesen, wenn der Zwischenspeicher aus ist.
//
// Aufbau: Bereich „grants:<Person>“, Schlüssel = Fingerabdruck der Sitzung, Wert = {Abteilung: Ablauf in Unix-Sekunden}.
// Zurückziehen einer Person = den Bereich entwerten (alle ihre Sitzungen), einer Sitzung = den Eintrag löschen; scheitert
// das Löschen, wird der Bereich entwertet, scheitert auch das, bleibt der Bereich gesperrt (cache.Manager).

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"pdh/internal/core/cache"
)

func adminGrantArea(uid string) string { return "grants:" + uid }

func adminHomeGrantedCache(uid, fp string) ([]string, time.Time) {
	ctx, cancel := cacheCtx(context.Background())
	defer cancel()
	b, ok, err := cache.Default().Get(ctx, adminGrantArea(uid), fp)
	if err != nil {
		cache.Default().NoteFallback()
		return nil, time.Time{} // Fail-closed: keine Freigabe
	}
	if !ok {
		return nil, time.Time{}
	}
	var m map[string]int64
	if json.Unmarshal(b, &m) != nil {
		return nil, time.Time{}
	}
	now := time.Now()
	var out []string
	var until time.Time
	for dept, exp := range m {
		t := time.Unix(exp, 0)
		if !t.After(now) {
			continue
		}
		out = append(out, dept)
		if until.IsZero() || t.Before(until) {
			until = t
		}
	}
	return out, until
}

func adminHomeGrantCache(uid, fp, dept string) {
	if !cacheOn() {
		return
	}
	ctx, cancel := cacheCtx(context.Background())
	defer cancel()
	area := adminGrantArea(uid)
	m := map[string]int64{}
	if b, ok, err := cache.Default().Get(ctx, area, fp); err == nil && ok {
		_ = json.Unmarshal(b, &m)
	}
	now := time.Now()
	for d, exp := range m {
		if !time.Unix(exp, 0).After(now) {
			delete(m, d)
		}
	}
	m[dept] = now.Add(adminHomeTTL).Unix()
	b, _ := json.Marshal(m)
	if err := cache.Default().Set(ctx, area, fp, b, adminHomeTTL); err != nil {
		cache.Default().NoteFallback()
		componentLog("cache").Warn().Err(err).Msg("freigabe nicht im zwischenspeicher – die person muss das kennwort erneut eingeben")
	}
}

func adminHomeRevokeCache(uid, fp string) {
	if !cacheOn() {
		return
	}
	ctx, cancel := cacheCtx(context.Background())
	defer cancel()
	area := adminGrantArea(uid)
	if fp != "" {
		if err := cache.Default().Del(ctx, area, fp); err == nil {
			return
		}
	}
	// ganze Person, oder Löschen gescheitert: den Bereich entwerten (scheitert auch das, bleibt er gesperrt)
	if err := cache.Default().Bump(ctx, area); err != nil {
		cache.Default().NoteFallback()
		componentLog("cache").Warn().Err(err).Str("person", uid).Msg("freigabe nicht zurückgezogen – bereich bleibt gesperrt, bis valkey wieder antwortet")
	}
}

// adminHomeGrantsFlush: „Leeren“ – alle Freigaben dieses Servers gelten als zurückgezogen.
func adminHomeGrantsFlush() {
	adminHomeGrants.Lock()
	uids := map[string]bool{}
	for k := range adminHomeGrants.m {
		if uid, _, ok := strings.Cut(k, "|"); ok {
			uids[uid] = true
		}
	}
	adminHomeGrants.m = map[string]time.Time{}
	adminHomeGrants.Unlock()
	for uid := range uids {
		adminHomeRevokeCache(uid, "")
	}
	adminHomeCacheClear()
}
