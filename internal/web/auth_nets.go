package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"pdh/internal/core/cache"
)

// Innen und außen (0.82.112, Migration 255): Welche Netze zählen als „innerhalb“
// des Firmennetzes und von welchen Netzen dürfen Karten angemeldet werden, legt die
// Seite „Netzwerk“ je Netz fest (net_segments.counts_inside / cards_allowed, dazu
// weitere Adressbereiche in extra_subnets). Ist nichts eingestellt, gilt jede
// private Adresse als innen – wie bisher. Im Zweifel gilt immer „außerhalb“.

// keyAuthCardsTailnetOnly: „1“ = Karten nur aus dem Tailnet (app_settings).
const keyAuthCardsTailnetOnly = "auth_cards_tailnet_only"

// keyAuthCardNetsExplicit: „1“ = Kartennetze sind ausdrücklich gewählt (app_settings). Gesetzt mit dem
// ersten Haken „Karten erlaubt“; bleibt, wenn der letzte Haken ohne Zutun eines Administrators wegfällt
// (Übernahme aus UniFi/Omada). Dann gehen Karte und Namensauswahl nur noch an gekoppelten Terminals –
// nie zurück auf „jede private Adresse“. Zurück auf „0“ nur, wenn ein Administrator den letzten Haken
// selbst abwählt oder das Netz selbst löscht (network.go). Fehlt der Stand, gilt eine vorhandene
// Auswahl als ausdrücklich (cardNetsExplicit). Jede Änderung an den Haken „Karten erlaubt“ nimmt
// die Sperre cardNetsLockName (lockCardNetsTx), damit zwei gleichzeitige Änderungen einander sehen.
const keyAuthCardNetsExplicit = "auth_card_nets_explicit"

// cardNetsLockName: Name der Transaktionssperre für Änderungen an den Kartennetzen.
const cardNetsLockName = "auth_card_nets"

const (
	authNetsTTL       = 30 * time.Second // so lange gilt ein gelesener Stand je Server
	authNetsBrokenTTL = 2 * time.Second  // ein Lesefehler wird nur kurz gemerkt
)

type namedPrefix struct {
	P    netip.Prefix
	Name string
}

// authNetConfig ist der gelesene Stand der Netz-Einstellungen.
type authNetConfig struct {
	Inside, Cards []namedPrefix
	TailnetOnly   bool
	// Broken: die Einstellungen waren nicht lesbar – dann ist nichts innen oder ein Kartennetz.
	Broken bool
	// InsideBad/CardsBad: ein Netz ist dafür angehakt, hat aber keinen (ganz) lesbaren
	// oder zulässigen Bereich. Dann zählt „eingestellt“, damit nie auf „jede private
	// Adresse“ ausgeweitet wird.
	InsideBad, CardsBad bool
	// CardsExplicit: Kartennetze sind ausdrücklich gewählt (keyAuthCardNetsExplicit) – auch wenn gerade
	// keines den Haken hat. Dann ist kein Netz ein Kartennetz.
	CardsExplicit bool
	// Auto: die Netze, an denen der Server selbst hängt (auth_autonets.go). Sie gelten zusätzlich zu
	// Inside und nur für „innerhalb“ – nie als Kartennetz.
	Auto []namedPrefix
	// AutoOff: ein Administrator hat die Erkennung des eigenen Netzes ausgeschaltet (keyAuthAutoNets = „0“).
	AutoOff bool
}

// AnyInside: gibt es eine ausdrückliche Einstellung für „innerhalb“?
func (c authNetConfig) AnyInside() bool { return len(c.Inside) > 0 || c.InsideBad }

// AutoFound: hat die Erkennung ein eigenes Netz des Servers gefunden (nur für Anzeige und Meldungen)?
func (c authNetConfig) AutoFound() bool { return len(c.Auto) > 0 }

// AnyCards: gibt es eine ausdrückliche Einstellung für Kartennetze?
func (c authNetConfig) AnyCards() bool { return len(c.Cards) > 0 || c.CardsBad || c.CardsExplicit }

// NoCardNets: Kartennetze sind ausdrücklich gewählt, aber keines hat mehr den Haken.
func (c authNetConfig) NoCardNets() bool { return c.CardsExplicit && len(c.Cards) == 0 && !c.CardsBad }

// authNetsCache: Zwischenspeicher je Server (wie session_revoke.go).
type authNetsCache struct {
	mu     sync.Mutex
	cfg    authNetConfig
	at     time.Time
	valid  bool
	gen    uint64          // zählt Verwerfen – eine ältere Abfrage speichert dann nicht mehr
	warned map[string]bool // schon gemeldete unlesbare Bereiche (je Prozess einmal)
}

func (c *authNetsCache) warnOnce(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.warned[key] {
		return false
	}
	if c.warned == nil {
		c.warned = map[string]bool{}
	}
	c.warned[key] = true
	return true
}

// authNets liefert die Netz-Einstellungen, höchstens 30 s alt. Ohne Datenbank (Tests)
// ist die Einstellung leer. Ein Datenbankfehler ergibt Broken und wird nur 2 s gemerkt,
// damit sich eine erholte Datenbank schnell wieder auswirkt und eine gestörte nicht bei
// jeder Anmeldung neu gefragt wird.
func (h *Handler) authNets(ctx context.Context) authNetConfig {
	if h.authNetsFn != nil { // nur Tests
		return h.authNetsFn(ctx)
	}
	if h.db == nil {
		return authNetConfig{}
	}
	cfg := h.authNetsStored(ctx)
	if !cfg.Broken && !cfg.AutoOff {
		cfg.Auto = h.serverNets()
	}
	return cfg
}

// authNetsStored: der gelesene (zwischengespeicherte) Stand der eingestellten Netze, ohne die
// automatisch erkannten.
func (h *Handler) authNetsStored(ctx context.Context) authNetConfig {
	c := &h.authNetCache
	c.mu.Lock()
	if c.valid {
		ttl := authNetsTTL
		if cacheOn() {
			ttl = time.Second // Zwischenspeicher Valkey davor: der Speicher des Servers gilt nur kurz
		}
		if c.cfg.Broken {
			ttl = authNetsBrokenTTL
		}
		if time.Since(c.at) < ttl {
			cfg := c.cfg
			c.mu.Unlock()
			return cfg
		}
	}
	gen := c.gen
	c.mu.Unlock()

	// eigener Kontext: eine abgebrochene Anfrage soll den Stand nicht als „gestört“ prägen
	qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	// Zwischenspeicher Valkey (Fail-closed): jeder Fehler heißt „nicht gefunden“ – dann liest die Datenbank, und ein
	// gestörter Stand wird nie als Treffer ausgegeben.
	var cgen string
	useCache := cacheOn()
	var cfg authNetConfig
	hit := false
	if useCache {
		cctx, ccancel := cacheCtx(ctx)
		if b, ok, err := cache.Default().Get(cctx, cacheAreaNets, "cfg"); err == nil && ok {
			var cc authNetConfig
			if json.Unmarshal(b, &cc) == nil && !cc.Broken {
				cfg, hit = cc, true
			}
		} else if err != nil {
			cache.Default().NoteFallback()
		}
		if !hit {
			g, err := cache.Default().Generation(cctx, cacheAreaNets)
			if err != nil {
				useCache = false
			}
			cgen = g
		}
		ccancel()
	}
	if !hit {
		cfg = h.loadAuthNets(qctx)
		if useCache && !cfg.Broken {
			if b, err := json.Marshal(cfg); err == nil {
				cctx, ccancel := cacheCtx(ctx)
				_ = cache.Default().SetAt(cctx, cacheAreaNets, cgen, "cfg", b, cache.MaxTTL)
				ccancel()
			}
		}
	}

	c.mu.Lock()
	if c.gen == gen {
		c.cfg, c.at, c.valid = cfg, time.Now(), true
	}
	c.mu.Unlock()
	return cfg
}

// forgetAuthNets verwirft den Zwischenspeicher (nach dem Speichern der Netze, in Tests).
// Reihenfolge: ZUERST den Zwischenspeicher Valkey entwerten (neues Token), DANN den Speicher des Servers leeren. So kann ein
// Leser dazwischen keinen alten Stand mehr ablegen (SetAt prüft das Token, der Server-Speicher prüft c.gen). Scheitert
// der Bump, bleibt der Bereich gesperrt; mit getrennten Valkey-Instanzen (Spiegel) gilt als Grenze die Lebensdauer
// von höchstens 5 Sekunden.
func (h *Handler) forgetAuthNets() {
	if cacheOn() {
		cctx, cancel := cacheCtx(context.Background())
		defer cancel()
		if err := cache.Default().Bump(cctx, cacheAreaNets); err != nil {
			cache.Default().NoteFallback()
		}
	}
	c := &h.authNetCache
	c.mu.Lock()
	c.valid = false
	c.gen++
	c.mu.Unlock()
}

func (h *Handler) loadAuthNets(ctx context.Context) authNetConfig {
	var cfg authNetConfig
	rows, err := h.db.Query(ctx, `SELECT name, subnet, array_remove(extra_subnets, NULL), counts_inside, cards_allowed
		FROM net_segments WHERE counts_inside OR cards_allowed ORDER BY name`)
	if err != nil {
		log.Warn().Err(err).Str("bereich", "auth").Msg("netze für innen/außen nicht lesbar")
		return authNetConfig{Broken: true}
	}
	defer rows.Close()
	for rows.Next() {
		var name, subnet string
		var extra []string
		var inside, cards bool
		if err := rows.Scan(&name, &subnet, &extra, &inside, &cards); err != nil {
			log.Warn().Err(err).Str("bereich", "auth").Msg("netze für innen/außen nicht lesbar")
			return authNetConfig{Broken: true}
		}
		ps, perr := segmentPrefixes(subnet, extra)
		bad := perr != nil
		if perr != nil && h.authNetCache.warnOnce("parse:"+name+":"+subnet+"|"+strings.Join(extra, ",")) {
			log.Warn().Err(perr).Str("bereich", "auth").Str("netz", name).Msg("netz: adressbereich unlesbar, wird übersprungen")
		}
		usable := 0
		for _, p := range ps {
			if ok, why := authRangeOK(p); !ok {
				bad = true
				if h.authNetCache.warnOnce("range:" + name + ":" + p.String()) {
					log.Warn().Str("bereich", "auth").Str("netz", name).Str("adressbereich", p.String()).Str("grund", why).Msg("netz: adressbereich nicht zulässig, wird übersprungen")
				}
				continue
			}
			usable++
			if inside {
				cfg.Inside = append(cfg.Inside, namedPrefix{P: p, Name: name})
			}
			if cards {
				cfg.Cards = append(cfg.Cards, namedPrefix{P: p, Name: name})
			}
		}
		if usable == 0 {
			bad = true
		}
		if bad {
			cfg.InsideBad = cfg.InsideBad || inside
			cfg.CardsBad = cfg.CardsBad || cards
		}
	}
	if err := rows.Err(); err != nil {
		log.Warn().Err(err).Str("bereich", "auth").Msg("netze für innen/außen nicht lesbar")
		return authNetConfig{Broken: true}
	}
	var tailOnly, explicit, autoSet *string
	if err := h.db.QueryRow(ctx, `SELECT (SELECT value FROM app_settings WHERE key = $1), (SELECT value FROM app_settings WHERE key = $2),
		(SELECT value FROM app_settings WHERE key = $3)`,
		keyAuthCardsTailnetOnly, keyAuthCardNetsExplicit, keyAuthAutoNets).Scan(&tailOnly, &explicit, &autoSet); err != nil {
		log.Warn().Err(err).Str("bereich", "auth").Msg("einstellungen für karten nicht lesbar")
		return authNetConfig{Broken: true}
	}
	cfg.TailnetOnly = tailOnly != nil && strings.TrimSpace(*tailOnly) == "1"
	cfg.CardsExplicit = cardNetsExplicit(explicit, cfg)
	cfg.AutoOff = autoSet != nil && strings.TrimSpace(*autoSet) == "0"
	return cfg
}

// cardNetsExplicit: Sind Kartennetze ausdrücklich gewählt? Gespeichert „1“/„0“ gilt. Fehlt der Stand
// (Installationen von vor 0.82.112), gilt eine vorhandene Auswahl als ausdrücklich: Hat ein Netz den
// Haken „Karten erlaubt“, wurde er bewusst gesetzt.
func cardNetsExplicit(setting *string, cfg authNetConfig) bool {
	if setting != nil {
		return strings.TrimSpace(*setting) == "1"
	}
	return len(cfg.Cards) > 0 || cfg.CardsBad
}

// defaultPrivate: ohne Haken gilt eine private Adresse als innen und als Kartennetz – das Tailnet
// nicht, weder über IPv4 (100.64.0.0/10 ist ohnehin nicht privat) noch über IPv6 (fd7a:115c:a1e0::/48
// läge sonst in fc00::/7). So behandelt das PDH ein Terminal über beide Adressarten gleich.
func defaultPrivate(a netip.Addr) bool {
	return a.IsPrivate() && !isTailnetAddr(a)
}

// segmentPrefixes liest den Hauptbereich und die weiteren Bereiche eines Netzes.
// Leere Einträge zählen nicht. Lesbare Bereiche werden immer geliefert (Hostbits
// abgeschnitten); gibt es unlesbare, kommt zusätzlich ein Fehler.
func segmentPrefixes(subnet string, extra []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	var errs []error
	for _, s := range append([]string{subnet}, extra...) {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		p = p.Masked()
		if p.Addr().Is4In6() {
			errs = append(errs, errors.New("IPv4 in IPv6 verpackt: "+s))
			continue
		}
		out = append(out, p)
	}
	return out, errors.Join(errs...)
}

var authPrivateBlocks = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("fc00::/7"),
}

func prefixWithin(p, block netip.Prefix) bool {
	return block.Bits() <= p.Bits() && block.Contains(p.Addr())
}

// Gründe, aus denen ein Adressbereich nicht als „innerhalb“ oder Kartennetz taugt. Die Seite
// „Netzwerk“ zeigt sie über den Index (authRangeWhys), nie als frei gewählten Text.
var authRangeWhys = []string{
	"Der Adressbereich ist nicht lesbar.",
	"Dieser Bereich (Loopback, unbestimmt, Multicast oder Link-Local) ist für „innerhalb“ nicht erlaubt.",
	"Bereiche größer als /8 sind für „innerhalb“ nicht erlaubt.",
	"IPv6-Bereiche größer als /32 sind für „innerhalb“ nicht erlaubt.",
	"Nur private Bereiche (10.x, 172.16–31.x, 192.168.x, fd…) und das Tailnet sind für „innerhalb“ erlaubt.",
	"Für einen Haken braucht das Netz mindestens einen Adressbereich.",
}

const (
	whyUnreadable = iota
	whyReserved
	whyTooBigV4
	whyTooBigV6
	whyNotPrivate
	whyNoRange
)

// authRangeOK prüft, ob ein Adressbereich als „innerhalb“ oder Kartennetz erlaubt ist:
// nur ganz private Bereiche oder Tailnet, nicht zu groß.
func authRangeOK(p netip.Prefix) (ok bool, why string) {
	i := authRangeWhy(p)
	if i < 0 {
		return true, ""
	}
	return false, authRangeWhys[i]
}

// authRangeWhy liefert den Index des Grundes in authRangeWhys, -1 = erlaubt.
func authRangeWhy(p netip.Prefix) int {
	if !p.IsValid() || p.Addr().Is4In6() {
		return whyUnreadable
	}
	a := p.Addr()
	if a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() {
		return whyReserved
	}
	if a.Is4() && p.Bits() < 8 {
		return whyTooBigV4
	}
	if a.Is6() && p.Bits() < 32 {
		return whyTooBigV6
	}
	for _, b := range authPrivateBlocks {
		if prefixWithin(p, b) {
			return -1
		}
	}
	for _, b := range tailnetPrefixes {
		if prefixWithin(p, b) {
			return -1
		}
	}
	return whyNotPrivate
}

// requestOrigin beschreibt, woher eine Anfrage kommt.
type requestOrigin struct {
	Addr    netip.Addr
	Via     originVia
	Inside  bool   // zählt als innerhalb des Firmennetzes
	CardNet bool   // aus einem Netz, in dem Karten angemeldet werden dürfen
	Tailnet bool   // aus dem Tailnet
	Net     string // Name des Netzes (längster passender Bereich)
}

// classifyOrigin teilt eine Anfrage ein. Im Zweifel außerhalb: Cloudflare, fremde
// Kopfzeilen, unbekannter Weg, ungültige Adresse oder gestörte Einstellungen ergeben
// nie innen, Kartennetz oder Tailnet. Nur der Server selbst (Loopback ohne
// Weiterleitung) ist innen.
func classifyOrigin(a netip.Addr, via originVia, cfg authNetConfig) requestOrigin {
	o := requestOrigin{Addr: a, Via: via}
	if via == viaServer {
		// „dieser Server“ nur mit einer Loopback-Adresse; sonst im Zweifel außerhalb
		if a.IsValid() && normAddr(a).IsLoopback() {
			o.Inside = true
			o.Net = "dieser Server"
			return o
		}
		o.Via = viaUnknown
		return o
	}
	if (via != viaDirect && via != viaProxy) || !a.IsValid() || cfg.Broken {
		return o
	}
	a = normAddr(a)
	o.Tailnet = isTailnetAddr(a)
	best := -1
	pick := func(list []namedPrefix) bool {
		hit := false
		for _, np := range list {
			if np.P.Contains(a) {
				hit = true
				if np.P.Bits() > best {
					best, o.Net = np.P.Bits(), np.Name
				}
			}
		}
		return hit
	}
	if cfg.AnyInside() {
		o.Inside = pick(cfg.Inside)
	} else {
		o.Inside = defaultPrivate(a)
	}
	// das eigene Netz des Servers: zusätzlich, nie weniger als eingestellt; nur „innerhalb“, nie Kartennetz
	if !o.Inside && !o.Tailnet && pickAuto(a, cfg.Auto) {
		o.Inside, o.Net = true, autoNetName
	}
	if cfg.AnyCards() {
		o.CardNet = pick(cfg.Cards)
	} else {
		o.CardNet = defaultPrivate(a)
	}
	return o
}

// Zone: „server“, „innen“ oder „aussen“.
func (o requestOrigin) Zone() string {
	switch {
	case o.Via == viaServer:
		return "server"
	case o.Inside:
		return "innen"
	}
	return "aussen"
}

// Label beschreibt die Herkunft in Worten (für Anzeigen und Protokolle).
func (o requestOrigin) Label(lang string) string {
	addr := ""
	if o.Addr.IsValid() {
		addr = normAddr(o.Addr).String()
	}
	switch {
	case o.Via == viaServer:
		return tr(lang, "dieser Server")
	case o.Via == viaCloudflare:
		if addr == "" {
			return tr(lang, "außerhalb über Cloudflare")
		}
		return tr(lang, "außerhalb über Cloudflare (%s)", addr)
	case addr == "" || o.Via == viaUnknown:
		return tr(lang, "außerhalb (Herkunft unbekannt)")
	case o.Inside && o.Net == autoNetName:
		return tr(lang, "Firmennetz – eigenes Netz des Servers (%s)", addr)
	case o.Inside && o.Net != "":
		return tr(lang, "Firmennetz „%s“ (%s)", o.Net, addr)
	case o.Inside:
		return tr(lang, "Firmennetz (%s)", addr)
	case o.Tailnet:
		return tr(lang, "Tailnet (%s)", addr)
	case o.CardNet && o.Net != "":
		return tr(lang, "Kartennetz „%s“ (%s)", o.Net, addr)
	}
	return tr(lang, "außerhalb (%s)", addr)
}

// requestOrigin bestimmt die Herkunft einer Anfrage nach den Netz-Einstellungen.
func (h *Handler) requestOrigin(r *http.Request) requestOrigin {
	a, via := originAddr(r)
	if via != viaDirect && via != viaProxy {
		return classifyOrigin(a, via, authNetConfig{})
	}
	return classifyOrigin(a, via, h.authNets(r.Context()))
}
