package web

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"pdh/internal/hostnet"
)

// Bindung von Vorschau und Auftrag bei „Adresse bearbeiten“: Die Vorschau (step=check) stellt eine
// kurzlebige Marke aus, die an die Sitzung, den Server, die vereinheitlichten Werte und den Ausgangszustand
// gebunden ist. Angewendet wird nur mit gültiger Marke, und jede Marke gilt genau einmal – ein erneutes
// Absenden desselben Auftrags (Doppelklick, Neuladen) startet nichts noch einmal, es zeigt den Stand.
// Die Marke liegt nur im Speicher des PDH; nach einem Neustart muss die Vorschau neu geholt werden.

const (
	netPreviewTTL = 5 * time.Minute
	netPreviewMax = 256
)

type netPreviewEntry struct {
	user, sess, fp string
	exp            time.Time
	used           bool
}

type netPreviewStore struct {
	mu sync.Mutex
	m  map[string]*netPreviewEntry
}

// netPreviewState: Ergebnis von consume.
type netPreviewState int

const (
	netPreviewOK   netPreviewState = iota // Marke gültig, jetzt verbraucht
	netPreviewUsed                        // schon verbraucht (von derselben Sitzung): Stand zeigen
	netPreviewBad                         // unbekannt, abgelaufen, fremd oder zu anderen Werten gehörig
)

func (s *netPreviewStore) purge(now time.Time) {
	for k, e := range s.m {
		if now.After(e.exp) {
			delete(s.m, k)
		}
	}
}

// issue stellt eine Marke für Benutzer, Sitzung und Fingerabdruck aus.
func (s *netPreviewStore) issue(user, sess, fp string) string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	tok := hex.EncodeToString(b[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]*netPreviewEntry{}
	}
	now := time.Now()
	s.purge(now)
	if len(s.m) >= netPreviewMax { // Schutz vor unbegrenztem Wachstum: die ältesten Marken weg
		for k := range s.m {
			delete(s.m, k)
			if len(s.m) < netPreviewMax/2 {
				break
			}
		}
	}
	s.m[tok] = &netPreviewEntry{user: user, sess: sess, fp: fp, exp: now.Add(netPreviewTTL)}
	return tok
}

// consume prüft und verbraucht die Marke.
func (s *netPreviewStore) consume(tok, user, sess, fp string) netPreviewState {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.m[tok]
	if tok == "" || e == nil || time.Now().After(e.exp) || e.user != user || e.sess != sess {
		return netPreviewBad
	}
	if e.used {
		return netPreviewUsed
	}
	if e.fp != fp {
		return netPreviewBad
	}
	e.used = true
	return netPreviewOK
}

// usedBy: die Marke wurde von dieser Sitzung schon verbraucht (ohne etwas zu verbrauchen).
func (s *netPreviewStore) usedBy(tok, user, sess string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.m[tok]
	return tok != "" && e != nil && e.used && !time.Now().After(e.exp) && e.user == user && e.sess == sess
}

// drop: Marke vergessen (der Agent hat den Auftrag abgelehnt – nichts wurde geändert).
func (s *netPreviewStore) drop(tok string) {
	s.mu.Lock()
	delete(s.m, tok)
	s.mu.Unlock()
}

// netSessionKey: Kennung der Sitzung für die Bindung (Prüfsumme des Sitzungs-Cookies, nie der Wert selbst).
func netSessionKey(r *http.Request) string {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(c.Value))
	return hex.EncodeToString(sum[:8])
}

// netEditFingerprint: Fingerabdruck des Auftrags – Art, vereinheitlichte Werte, dieser Server und sein
// Ausgangszustand (Karte, Adresse, Gateway, DNS, Suchdomänen, Art, Rolle im Verbund). Ändert sich der Zustand
// zwischen Vorschau und Anwenden, gilt die Vorschau nicht mehr.
func netEditFingerprint(v NetServerView, e *NetEditView) string {
	// Server: beständige Kennung (Knoten-ID bzw. Rechnername), nicht der Anzeigename der Karte.
	parts := []string{"server=" + v.node, "mode=" + e.Mode, "ip=" + e.Addr, "gw=" + e.Gateway,
		"dns=" + strings.Join([]string{e.DNS1, e.DNS2, e.DNS3}, ","), "search=" + e.Search,
		"searchclear=" + strconv.FormatBool(e.SearchClear), "expect=" + netExpect(v)}
	if n := v.Cards[0].Net; n != nil {
		parts = append(parts, "if="+n.Iface)
	}
	switch {
	case v.PassiveInCluster:
		parts = append(parts, "passive")
	case v.InCluster:
		parts = append(parts, "cluster")
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// netExpect: der Stand dieses Servers (Adresse, Gateway, Art, DNS, Suchdomänen, letzte Änderung) in der Form, die
// der Update-Agent beim Start noch einmal nachrechnet (hostnet.Generation). "" = unbekannt.
func netExpect(v NetServerView) string {
	n := v.Cards[0].Net
	if n == nil {
		return ""
	}
	last := ""
	if v.agent != nil {
		last = v.agent.ID
	}
	return hostnet.Generation(*n, last)
}
