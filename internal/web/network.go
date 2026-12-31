package web

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// Server-Seite „Netzwerk“: die Netze (VLANs) und WLANs des Betriebs an einer
// Stelle. Andere Bereiche wählen daraus (z. B. ESPPDH für das WLAN eines Geräts).
//
//	GET  /admin/network                       Seite
//	POST /admin/network/segments              Netz anlegen
//	POST /admin/network/segments/{id}         Netz ändern
//	POST /admin/network/segments/{id}/delete  Netz löschen (system.network_admin)
//	POST /admin/network/wlans                 WLAN anlegen
//	POST /admin/network/wlans/{id}            WLAN ändern (leeres Kennwort = behalten)
//	POST /admin/network/wlans/{id}/delete     WLAN löschen (system.network_admin)
//
// Ansehen und pflegen mit system.network; endgültig löschen nur der
// Bereichsadministrator (system.network_admin, Regeln in gateRules).
// WLAN-Kennwörter stehen verschlüsselt in der Datenbank und werden nie angezeigt. In der
// Firmware von ESPPDH-Geräten steht das Kennwort aber lesbar – ESPPDH bietet deshalb nur WLANs
// mit Haken „Für ESPPDH-Geräte nutzbar“ an (esppdh_ok, Migration 181; setzen nur mit
// system.network über NetworkWLANSaveWeb).

const (
	permNetwork      = "system.network"
	permNetworkAdmin = "system.network_admin"
)

// networkKey: Schlüssel für die WLAN-Kennwörter (wie bei den Verbindungen aus dem
// eigenen Schlüssel PDH_CREDENTIALS_KEY, sonst aus dem JWT-Secret abgeleitet).
func (h *Handler) networkKey() secretKey {
	return h.purposeKey(purposeNetwork, "pdh-network")
}

type NetSegment struct {
	ID, Name, Subnet, Purpose, Note string
	VLAN                            string // "" = ohne VLAN-Nummer
	WLANs                           int
	Source, ExtID                   string   // Herkunft: "", "unifi", "omada" und Kennung beim Controller
	ESPPDH                          bool     // ESPPDH-Geräte nutzen das Netz (freigegebenes WLAN oder Gerät am Kabel)
	FwTicket                        string   // offenes Ticket „Firewall-Freigabe für ESPPDH-Updates“ ("" = keins)
	ExtraSubnets                    []string // weitere Adressbereiche (IPv4 und IPv6)
	CountsInside, CardsAllowed      bool     // Haken „Gilt als innerhalb“ und „Karten erlaubt“ (auth_nets.go)
}

// Flagged: das Netz hat einen der beiden Haken – dann sind Haken und Bereiche geschützt.
func (s NetSegment) Flagged() bool { return s.CountsInside || s.CardsAllowed }

// ExtraText: die weiteren Adressbereiche, eine Zeile je Bereich (für das Formular).
func (s NetSegment) ExtraText() string { return strings.Join(s.ExtraSubnets, "\n") }

type NetWLAN struct {
	ID, SSID, SegmentID, SegmentName, Note string
	HasPassword, Hidden                    bool
	ESPPDH                                 bool // für ESPPDH-Geräte freigegeben (esppdh_ok)
	Source, ExtID                          string
}

// netSourceLabel: Anzeigename der Herkunft, "" für von Hand angelegte Einträge.
func netSourceLabel(source string) string {
	switch source {
	case "unifi":
		return "UniFi"
	case "omada":
		return "Omada"
	}
	return ""
}

func (s NetSegment) SourceLabel() string { return netSourceLabel(s.Source) }
func (w NetWLAN) SourceLabel() string    { return netSourceLabel(w.Source) }

type NetworkPageData struct {
	BaseData
	Notice, Err string
	CanDelete   bool
	CanAuth     bool // Haken „innerhalb“ und „Karten erlaubt“ setzen (system.server_config, Administrator)
	CanFw       bool // Knopf „Freigabe für ESPPDH-Updates in UniFi anlegen“ (system.network_admin, esppdh_fw.go)
	HasCtl      bool // UniFi oder Omada ist eingerichtet: Block „Vom Controller gefunden“ nachladen
	Segments    []NetSegment
	WLANs       []NetWLAN
	CardMode    cardModeView // Karte „Anmeldung mit Karte“ (auth_card_mode.go)
	Origin      string       // „Du kommst gerade aus“ (widgets/origin_hint.gohtml)
	AutoNets    []string     // eigene Netze des Servers, automatisch innen (auth_autonets.go)
	AutoDocker  bool         // Docker-Betrieb: keine automatische Erkennung
	AutoOn      bool         // Schalter „Eigenes Netz automatisch als innen zählen“ (Vorgabe: an)
	AutoList    bool         // es gibt eine eingestellte Liste „innerhalb“ – sonst zählt jede private Adresse
	AutoBroken  bool         // die Netze sind gerade nicht lesbar: nichts gilt als innerhalb
	AutoActive  bool         // die Erkennung ist an und hat ein Netz gefunden
}

var networkNotices = map[string]string{
	"seg-new": "Netz angelegt.", "seg-saved": "Netz gespeichert.", "seg-deleted": "Netz gelöscht.",
	"wlan-new": "WLAN angelegt.", "wlan-saved": "WLAN gespeichert.", "wlan-deleted": "WLAN gelöscht.",
	"sugg-adopted": "Vom Controller übernommen.", "sugg-all": "Alle Vorschläge der Quelle übernommen.", "sugg-hidden": "Vorschlag ausgeblendet.",
	"auto-on": "Das eigene Netz des Servers zählt jetzt automatisch als innen.",
	"auto-on-broken": "Die Netze sind gerade nicht lesbar – bis das wieder geht, gilt keine Adresse als innerhalb. Die Erkennung ist eingeschaltet.",
	"auto-on-none": "Die Erkennung ist eingeschaltet, hat aber gerade kein eigenes Netz erkannt – es gilt nur, was bei den Netzen eingestellt ist (ohne Haken „innerhalb“: jede private Adresse).", "auto-off": "Das eigene Netz des Servers zählt nicht mehr automatisch als innen – es gilt nur noch die eingestellte Liste „innerhalb“ (ohne Liste: jede private Adresse).",
	"card-on": "Karten gehen jetzt nur noch über das Tailnet.", "card-cf": "Karten gehen jetzt über das Tailnet und an gekoppelten Terminals über Cloudflare.", "card-off": "Karten gehen wieder wie in den Netzen eingestellt.",
	"cards-private":  "Kein Netz hat mehr den Haken „Karten erlaubt“ – Karte und Namensauswahl gehen jetzt wieder aus jedem privaten Netz. Soll das nicht sein, bei einem Netz den Haken wieder setzen.",
	"fw-created":     "Freigabe für ESPPDH-Updates in UniFi angelegt (Regel „PDH – ESPPDH-Update …“).",
	"fw-exists":      "Die Freigabe für ESPPDH-Updates ist in UniFi schon vorhanden.",
	"fw-notneeded":   "Keine Freigabe nötig: Der Server liegt im selben Netz oder in derselben Firewall-Zone wie die Geräte.",
	"fw-ticket":      "Die Freigabe ließ sich nicht selbst in UniFi eintragen – es gibt jetzt ein Ticket an die IT mit allen Angaben und dem Grund.",
	"fw-ticket-open": "Für dieses Netz ist schon ein Ticket „Firewall-Freigabe für ESPPDH-Updates“ offen – kein zweites angelegt.",
}

var networkErrors = map[string]string{
	"name":             "Name des Netzes: bitte 2 bis 80 Zeichen eingeben.",
	"vlan":             "VLAN-Nummer: bitte 1 bis 4094 eingeben oder das Feld leer lassen.",
	"subnet":           "Adressbereich: bitte in der Form 10.10.20.0/24 eingeben oder das Feld leer lassen.",
	"text":             "Zweck und Notiz dürfen höchstens 200 Zeichen lang sein.",
	"seg-dup":          "Ein Netz mit diesem Namen oder dieser VLAN-Nummer gibt es schon.",
	"ssid":             "WLAN-Name (SSID): bitte 1 bis 32 Zeichen eingeben.",
	"password":         "WLAN-Kennwort: bitte 8 bis 63 Zeichen eingeben – oder leer lassen für ein offenes WLAN.",
	"segment":          "Das gewählte Netz gibt es nicht (mehr).",
	"wlan-dup":         "Ein WLAN mit diesem Namen gibt es schon.",
	"gone":             "Diesen Eintrag gibt es nicht mehr.",
	"save":             "Der Eintrag konnte nicht gespeichert werden.",
	"sugg-stale":       "Der Vorschlag hat sich inzwischen geändert – bitte die Liste ansehen und erneut wählen. Es wurde nichts übernommen.",
	"sugg-ctl":         "Der Controller ist gerade nicht erreichbar – es wurde nichts übernommen.",
	"extra":            "Weitere Adressbereiche: bitte höchstens 8, je Zeile einer in der Form 10.10.21.0/24 oder fd00:20::/64.",
	"auth-range":       "Der Adressbereich passt nicht zu „innerhalb“ oder „Karten erlaubt“.",
	"card-none":        "Noch kein Terminal kommt über das Tailnet. Dafür muss Tailscale auf jedem PDH-Server angemeldet sein.",
	"card-none-cf":     "Noch kein Terminal ist in den letzten zehn Minuten mit seinem eigenen Zugang über Cloudflare gekommen. Eingerichtet wird er unter Netzwerk › Cloudflare-Geräte.",
	"card-read":        "Die Terminals sind gerade nicht lesbar – bitte später erneut versuchen.",
	"auth-perm":        "Haken und Bereiche von Netzen mit Haken ändert nur, wer die Server-Einstellungen bearbeiten darf.",
	"fw-nosubnet":      "Für die Freigabe braucht das Netz einen Adressbereich – bitte zuerst eintragen.",
	"fw-ro":            "Am Spiegel und während der Wartung wird keine Freigabe angelegt.",
	"fw-ticket-failed": "Die Freigabe ließ sich weder eintragen noch als Ticket melden. Näheres steht im Server-Protokoll.",
	"fw-v4":            "Die Freigabe für ESPPDH-Updates gibt es nur für IPv4-Netze.",
	"fw-broad":         "Der Adressbereich ist zu groß für eine Freigabe (höchstens /16) – bitte den Adressbereich des Netzes prüfen.",
	"fw-notesppdh":     "Dieses Netz nutzen keine ESPPDH-Geräte (kein freigegebenes WLAN, kein Gerät am Kabel) – keine Freigabe nötig.",
}

// networkErrText: der Text zu einem Fehlerschlüssel der Adresse. „auth-range:N“ nimmt den Grund
// aus der festen Liste authRangeWhys (nie einen Text aus der Adresse); ein unlesbares N zeigt den ersten Grund.
func networkErrText(lang, key string) string {
	if rest, ok := strings.CutPrefix(key, "auth-range:"); ok {
		i, err := strconv.Atoi(rest)
		if err != nil || i < 0 || i >= len(authRangeWhys) {
			i = whyUnreadable
		}
		return tr(lang, authRangeWhys[i])
	}
	return networkErrors[key]
}

func networkBack(w http.ResponseWriter, r *http.Request, notice, errKey string) {
	v := url.Values{}
	if notice != "" {
		v.Set("n", notice)
	}
	if errKey != "" {
		v.Set("e", errKey)
	}
	target := "/admin/network"
	if len(v) > 0 {
		target += "?" + v.Encode()
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// NetworkPage: GET /admin/network.
func (h *Handler) NetworkPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permNetwork) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	d := NetworkPageData{
		BaseData:  h.baseData(r, "network", "Netzwerk", "Server"),
		Notice:    networkNotices[q.Get("n")],
		Err:       networkErrText(h.requestLang(r), q.Get("e")),
		CanAuth:   h.canServerConfig(r),
		CanDelete: h.hasPerm(r, permNetworkAdmin),
		CanFw:     h.hasPerm(r, permNetworkAdmin),
		HasCtl:    len(h.netCtlConfigured(r.Context())) > 0,
		CardMode:  h.cardModeFor(r),
		Origin:    h.requestOrigin(r).Label(h.requestLang(r)),
	}
	acfg := h.authNets(r.Context())
	d.AutoOn, d.AutoList, d.AutoBroken = !acfg.AutoOff, acfg.AnyInside(), acfg.Broken
	for _, np := range acfg.Auto {
		d.AutoNets = append(d.AutoNets, np.P.String())
	}
	d.AutoActive = len(d.AutoNets) > 0
	d.AutoDocker = inDocker()
	var err error
	if d.Segments, d.WLANs, err = h.networkLists(r.Context()); err != nil {
		componentLog("netzwerk").Error().Err(err).Msg("netze lesen")
		http.Error(w, "Die Netze konnten nicht gelesen werden", http.StatusInternalServerError)
		return
	}
	h.render(w, "network", d)
}

// networkLists: alle Netze und WLANs, nach Namen sortiert. Kennwörter kommen nie mit.
func (h *Handler) networkLists(ctx context.Context) ([]NetSegment, []NetWLAN, error) {
	var segs []NetSegment
	rows, err := h.db.Query(ctx, `SELECT s.id::text, s.name, COALESCE(s.vlan_id::text, ''), s.subnet, s.purpose, s.note,
			(SELECT count(*) FROM net_wlans w WHERE w.segment_id = s.id), s.source, s.ext_id,
			EXISTS (SELECT 1 FROM net_wlans w WHERE w.segment_id = s.id AND w.esppdh_ok)
				OR EXISTS (SELECT 1 FROM esppdh_devices d WHERE d.wired AND d.segment_id = s.id),
			COALESCE((SELECT t.id::text FROM tickets t WHERE t.tags @> jsonb_build_array('esppdh-freigabe:' || s.id::text)
				AND t.status IN ('open', 'in_progress', 'pending') AND t.archived_at IS NULL ORDER BY t.created_at DESC LIMIT 1), ''),
			array_remove(s.extra_subnets, NULL), s.counts_inside, s.cards_allowed
		FROM net_segments s ORDER BY s.vlan_id NULLS LAST, lower(s.name)`)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var s NetSegment
		if err := rows.Scan(&s.ID, &s.Name, &s.VLAN, &s.Subnet, &s.Purpose, &s.Note, &s.WLANs, &s.Source, &s.ExtID, &s.ESPPDH, &s.FwTicket, &s.ExtraSubnets, &s.CountsInside, &s.CardsAllowed); err != nil {
			rows.Close()
			return nil, nil, err
		}
		segs = append(segs, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var wlans []NetWLAN
	rows, err = h.db.Query(ctx, `SELECT w.id::text, w.ssid, COALESCE(w.segment_id::text, ''), COALESCE(s.name, ''), w.note,
			w.password_enc <> '', w.hidden, w.esppdh_ok, w.source, w.ext_id
		FROM net_wlans w LEFT JOIN net_segments s ON s.id = w.segment_id ORDER BY lower(w.ssid)`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x NetWLAN
		if err := rows.Scan(&x.ID, &x.SSID, &x.SegmentID, &x.SegmentName, &x.Note, &x.HasPassword, &x.Hidden, &x.ESPPDH, &x.Source, &x.ExtID); err != nil {
			return nil, nil, err
		}
		wlans = append(wlans, x)
	}
	return segs, wlans, rows.Err()
}

func networkPlain(s string, max int) (string, bool) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > max || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return "", false
	}
	return s, true
}

// netSegmentInput: die geprüften Felder des Formulars „Netz“.
type netSegmentInput struct {
	Name, Subnet, Purpose, Note string
	VLAN                        *int     // nil = ohne VLAN-Nummer
	Extra                       []string // weitere Bereiche, normalisiert, ohne Doppelte (höchstens 8)
	Inside, Cards               bool     // Haken „Gilt als innerhalb“ und „Karten erlaubt“
	Why                         string   // bei „auth-range“: der Grund in Worten
	WhyIdx                      int      // und sein Index in authRangeWhys
}

const networkMaxExtra = 8

// netPrefixText schreibt einen Bereich so, wie er gespeichert wird (Hostbits abgeschnitten);
// Unlesbares bleibt als getrimmter Text.
func netPrefixText(s string) string {
	s = strings.TrimSpace(s)
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Masked().String()
	}
	return s
}

// netNormExtra: normalisierte weitere Bereiche ohne Doppelte, auch ohne den Hauptbereich.
func netNormExtra(subnet string, extra []string) []string {
	seen := map[string]bool{}
	if s := netPrefixText(subnet); s != "" {
		seen[s] = true
	}
	out := []string{}
	for _, e := range extra {
		if e = netPrefixText(e); e != "" && !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	return out
}

// netSameRanges: gleiche Bereiche, unabhängig von der Reihenfolge.
func netSameRanges(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// netParseExtra liest das Feld „Weitere Adressbereiche“: eine Zeile je Bereich, höchstens 8.
func netParseExtra(raw string) (extra []string, ok bool) {
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(raw, "\r", ""), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > networkMaxExtra {
		return nil, false
	}
	for _, l := range lines {
		p, err := netip.ParsePrefix(l)
		if err != nil || p.Addr().Is4In6() {
			return nil, false
		}
		extra = append(extra, p.Masked().String())
	}
	return extra, true
}

// authRangeCheck prüft die Bereiche eines Netzes mit Haken: mindestens einer, alle lesbar und
// zulässig. Ergebnis: Index des Grundes in authRangeWhys, -1 = in Ordnung.
func authRangeCheck(subnet string, extra []string) int {
	ps, err := segmentPrefixes(subnet, extra)
	if err != nil {
		return whyUnreadable
	}
	if len(ps) == 0 {
		return whyNoRange
	}
	for _, p := range ps {
		if i := authRangeWhy(p); i >= 0 {
			return i
		}
	}
	return -1
}

// networkSegmentForm prüft die Felder eines Netzes. Die Haken „inside“ und „cards“ stehen nur
// im Formular, wenn sie angehakt sind (deaktivierte Kästchen sendet der Browser nicht) – wer sie
// darf, entscheidet der Aufrufer.
func networkSegmentForm(f url.Values) (seg netSegmentInput, errKey string) {
	seg.WhyIdx = -1
	name, ok := networkPlain(f.Get("name"), 80)
	if !ok || utf8.RuneCountInString(name) < 2 {
		return netSegmentInput{}, "name"
	}
	seg.Name = name
	if v := strings.TrimSpace(f.Get("vlan")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 4094 {
			return netSegmentInput{}, "vlan"
		}
		seg.VLAN = &n
	}
	if seg.Subnet = strings.TrimSpace(f.Get("subnet")); seg.Subnet != "" {
		p, err := netip.ParsePrefix(seg.Subnet)
		if err != nil {
			return netSegmentInput{}, "subnet"
		}
		seg.Subnet = p.Masked().String()
	}
	extra, ok := netParseExtra(f.Get("extra"))
	if !ok {
		return netSegmentInput{}, "extra"
	}
	seg.Extra = netNormExtra(seg.Subnet, extra)
	var ok1, ok2 bool
	seg.Purpose, ok1 = networkPlain(f.Get("purpose"), 200)
	seg.Note, ok2 = networkPlain(f.Get("note"), 200)
	if !ok1 || !ok2 {
		return netSegmentInput{}, "text"
	}
	seg.Inside, seg.Cards = f.Get("inside") != "", f.Get("cards") != ""
	if seg.Inside || seg.Cards {
		if i := authRangeCheck(seg.Subnet, seg.Extra); i >= 0 {
			seg.WhyIdx, seg.Why = i, authRangeWhys[i]
			return seg, "auth-range"
		}
	}
	return seg, ""
}

// networkFormErrKey: der Schlüssel für die Adresse – bei „auth-range“ mit dem Index des Grundes.
func networkFormErrKey(seg netSegmentInput, errKey string) string {
	if errKey == "auth-range" && seg.WhyIdx >= 0 {
		return "auth-range:" + strconv.Itoa(seg.WhyIdx)
	}
	return errKey
}

func networkDup(err error) bool {
	return err != nil && strings.Contains(err.Error(), "23505")
}

// NetworkSegmentSaveWeb: POST /admin/network/segments und /admin/network/segments/{id}.
// Die Haken „innerhalb“ und „Karten erlaubt“ und die Bereiche eines Netzes mit Haken setzt und
// ändert nur, wer die Server-Einstellungen bearbeiten darf (canServerConfig, zusätzlich zu
// system.network). Ohne dieses Recht sind die Kästchen im Formular deaktiviert und kommen nicht
// an: dann bleiben die Haken, wie sie sind. Der Stand „vorher“ wird in derselben Transaktion
// gelesen und gesperrt, damit zwei gleichzeitige Änderungen die Prüfung nicht umgehen.
func (h *Handler) NetworkSegmentSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permNetwork) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	seg, errKey := networkSegmentForm(r.PostForm)
	if errKey != "" {
		networkBack(w, r, "", networkFormErrKey(seg, errKey))
		return
	}
	canAuth := h.canServerConfig(r)
	id := chi.URLParam(r, "id")
	if id != "" && !meterUUIDRe.MatchString(id) {
		networkBack(w, r, "", "gone")
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		componentLog("netzwerk").Error().Err(err).Msg("netz speichern")
		networkBack(w, r, "", "save")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockCardNetsTx(ctx, tx); err != nil {
		componentLog("netzwerk").Error().Err(err).Msg("netz speichern")
		networkBack(w, r, "", "save")
		return
	}
	notice := "seg-new"
	inside, cards := seg.Inside, seg.Cards
	if id == "" {
		if !canAuth && (inside || cards) {
			networkBack(w, r, "", "auth-perm")
			return
		}
		_, err = tx.Exec(ctx, `INSERT INTO net_segments (name, vlan_id, subnet, purpose, note, extra_subnets, counts_inside, cards_allowed)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			seg.Name, seg.VLAN, seg.Subnet, seg.Purpose, seg.Note, seg.Extra, inside, cards)
	} else {
		notice = "seg-saved"
		var oldSub string
		var oldExtra []string
		var oldIn, oldCards bool
		switch e := tx.QueryRow(ctx, `SELECT subnet, array_remove(extra_subnets, NULL), counts_inside, cards_allowed
			FROM net_segments WHERE id = $1::uuid FOR UPDATE`, id).Scan(&oldSub, &oldExtra, &oldIn, &oldCards); {
		case errors.Is(e, pgx.ErrNoRows):
			networkBack(w, r, "", "gone")
			return
		case e != nil:
			componentLog("netzwerk").Error().Err(e).Msg("netz speichern")
			networkBack(w, r, "", "save")
			return
		}
		if !canAuth {
			// Kästchen sind deaktiviert und fehlen im Formular: die Haken bleiben; nur ein Haken,
			// den das Formular zusätzlich setzt, wird abgelehnt
			if (inside && !oldIn) || (cards && !oldCards) {
				networkBack(w, r, "", "auth-perm")
				return
			}
			inside, cards = oldIn, oldCards
		}
		hadFlag, hasFlag := oldIn || oldCards, inside || cards
		flagsChanged := inside != oldIn || cards != oldCards
		rangesChanged := seg.Subnet != netPrefixText(oldSub) || !netSameRanges(seg.Extra, netNormExtra(oldSub, oldExtra))
		if !canAuth && (flagsChanged || ((hadFlag || hasFlag) && rangesChanged)) {
			networkBack(w, r, "", "auth-perm")
			return
		}
		if hasFlag {
			if i := authRangeCheck(seg.Subnet, seg.Extra); i >= 0 {
				networkBack(w, r, "", "auth-range:"+strconv.Itoa(i))
				return
			}
		}
		_, err = tx.Exec(ctx, `UPDATE net_segments SET name = $2, vlan_id = $3, subnet = $4, purpose = $5, note = $6,
				extra_subnets = $7, counts_inside = $8, cards_allowed = $9, updated_at = now() WHERE id = $1::uuid`,
			id, seg.Name, seg.VLAN, seg.Subnet, seg.Purpose, seg.Note, seg.Extra, inside, cards)
		if err == nil && oldCards && !cards {
			// Ein Administrator wählt „Karten erlaubt“ selbst ab: War es der letzte Haken, gilt wieder
			// „jede private Adresse“ – mit Hinweis.
			var last bool
			if last, err = h.lastCardNetGone(ctx, tx); err == nil && last {
				notice = "cards-private"
			}
		}
	}
	if err == nil && cards {
		// Mit dem ersten Haken „Karten erlaubt“ sind Kartennetze ausdrücklich gewählt (auth_nets.go).
		err = setCardNetsExplicitTx(ctx, tx, true)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	switch {
	case networkDup(err):
		networkBack(w, r, "", "seg-dup")
	case err != nil:
		componentLog("netzwerk").Error().Err(err).Msg("netz speichern")
		networkBack(w, r, "", "save")
	default:
		h.forgetAuthNets()
		componentLog("netzwerk").Info().Str("benutzer", getUser(r).ID).Str("netz", seg.Name).Msg("netz gespeichert")
		networkBack(w, r, notice, "")
	}
}

// NetworkSegmentDeleteWeb: POST /admin/network/segments/{id}/delete. Die WLANs des
// Netzes bleiben und stehen danach ohne Netz da.
func (h *Handler) NetworkSegmentDeleteWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permNetworkAdmin) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	if !meterUUIDRe.MatchString(id) {
		networkBack(w, r, "", "gone")
		return
	}
	// ein Netz mit Haken löscht zusätzlich nur, wer die Server-Einstellungen bearbeiten darf –
	// in einer Anweisung, damit kein Haken dazwischenkommt
	ctx := r.Context()
	notice := "seg-deleted"
	tx, err := h.db.Begin(ctx)
	if err != nil {
		componentLog("netzwerk").Error().Err(err).Msg("löschen")
		networkBack(w, r, "", "save")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var hadCards bool
	err = lockCardNetsTx(ctx, tx)
	if err == nil {
		err = tx.QueryRow(ctx, `DELETE FROM net_segments WHERE id = $1::uuid AND ($2 OR NOT (counts_inside OR cards_allowed))
			RETURNING cards_allowed`, id, h.canServerConfig(r)).Scan(&hadCards)
	}
	gone := errors.Is(err, pgx.ErrNoRows)
	if err == nil && hadCards {
		// Ein Administrator löscht das letzte Kartennetz selbst: wieder „jede private Adresse“, mit Hinweis.
		var last bool
		if last, err = h.lastCardNetGone(ctx, tx); err == nil && last {
			notice = "cards-private"
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	switch {
	case gone:
		var exists bool
		if h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM net_segments WHERE id = $1::uuid)`, id).Scan(&exists) == nil && exists {
			networkBack(w, r, "", "auth-perm")
		} else {
			networkBack(w, r, "", "gone")
		}
	case err != nil:
		componentLog("netzwerk").Error().Err(err).Msg("löschen")
		networkBack(w, r, "", "save")
	default:
		h.forgetAuthNets()
		componentLog("netzwerk").Info().Str("benutzer", getUser(r).ID).Str("tabelle", "net_segments").Str("id", id).Msg("eintrag gelöscht")
		networkBack(w, r, notice, "")
	}
}

// lockCardNetsTx: Änderungen an den Haken „Karten erlaubt“ (Speichern, Löschen, Übernahme) laufen
// nacheinander – sonst sähen zwei gleichzeitige Abwahlen je den Haken des anderen, und keine merkte,
// dass sie den letzten entfernt. Die Sperre gilt bis zum Ende der Transaktion, auch über beide Server.
func lockCardNetsTx(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, cardNetsLockName)
	return err
}

// setCardNetsExplicitTx schreibt den Stand „Kartennetze ausdrücklich gewählt“ (keyAuthCardNetsExplicit)
// in der Transaktion.
func setCardNetsExplicitTx(ctx context.Context, tx pgx.Tx, on bool) error {
	v := "0"
	if on {
		v = "1"
	}
	_, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, keyAuthCardNetsExplicit, v)
	return err
}

// lastCardNetGone: Ein Administrator hat einen Haken „Karten erlaubt“ selbst entfernt (abgewählt oder
// Netz gelöscht). Hat danach kein Netz mehr den Haken, gilt wieder „jede private Adresse“ – der Stand
// „ausdrücklich gewählt“ wird in derselben Transaktion zurückgesetzt. true: das war der letzte Haken.
func (h *Handler) lastCardNetGone(ctx context.Context, tx pgx.Tx) (bool, error) {
	var left bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM net_segments WHERE cards_allowed)`).Scan(&left); err != nil {
		return false, err
	}
	if left {
		return false, nil
	}
	return true, setCardNetsExplicitTx(ctx, tx, false)
}

// NetworkWLANDeleteWeb: POST /admin/network/wlans/{id}/delete.
func (h *Handler) NetworkWLANDeleteWeb(w http.ResponseWriter, r *http.Request) {
	h.networkDelete(w, r, "net_wlans", "wlan-deleted")
}

func (h *Handler) networkDelete(w http.ResponseWriter, r *http.Request, table, notice string) {
	if !h.hasPerm(r, permNetworkAdmin) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	if !meterUUIDRe.MatchString(id) {
		networkBack(w, r, "", "gone")
		return
	}
	// table ist einer der beiden festen Namen oben, nie eine Eingabe
	tag, err := h.db.Exec(r.Context(), `DELETE FROM `+table+` WHERE id = $1::uuid`, id)
	switch {
	case err != nil:
		componentLog("netzwerk").Error().Err(err).Msg("löschen")
		networkBack(w, r, "", "save")
	case tag.RowsAffected() == 0:
		networkBack(w, r, "", "gone")
	default:
		componentLog("netzwerk").Info().Str("benutzer", getUser(r).ID).Str("tabelle", table).Str("id", id).Msg("eintrag gelöscht")
		networkBack(w, r, notice, "")
	}
}

// NetworkWLANSaveWeb: POST /admin/network/wlans und /admin/network/wlans/{id}.
// Beim Ändern bleibt das gespeicherte Kennwort, wenn das Feld leer ist; mit
// open=1 wird es entfernt (offenes WLAN). esppdh_ok=on: Haken „Für ESPPDH-Geräte
// nutzbar“ – ohne ihn ist das WLAN für ESPPDH gesperrt (auch beim Ändern: das Formular
// zeigt den Haken immer).
func (h *Handler) NetworkWLANSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permNetwork) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	f := r.PostForm
	ssid := strings.TrimSpace(f.Get("ssid"))
	if ssid == "" || len(ssid) > 32 || strings.IndexFunc(ssid, unicode.IsControl) >= 0 {
		networkBack(w, r, "", "ssid")
		return
	}
	pw := f.Get("password")
	if pw != "" && (len(pw) < 8 || len(pw) > 63 || strings.IndexFunc(pw, unicode.IsControl) >= 0) {
		networkBack(w, r, "", "password")
		return
	}
	note, ok := networkPlain(f.Get("note"), 200)
	if !ok {
		networkBack(w, r, "", "text")
		return
	}
	var seg *string
	if s := strings.TrimSpace(f.Get("segment")); s != "" {
		var exists bool
		if !meterUUIDRe.MatchString(s) || h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM net_segments WHERE id = $1::uuid)`, s).Scan(&exists) != nil || !exists {
			networkBack(w, r, "", "segment")
			return
		}
		seg = &s
	}
	enc := ""
	if pw != "" {
		var err error
		if enc, err = encryptSecret(h.networkKey(), pw); err != nil {
			componentLog("netzwerk").Error().Err(err).Msg("wlan-kennwort verschlüsseln")
			networkBack(w, r, "", "save")
			return
		}
	}
	hidden := f.Get("hidden") == "on"
	esppdhOK := f.Get("esppdh_ok") == "on"
	id := chi.URLParam(r, "id")
	var err error
	notice := "wlan-new"
	if id == "" {
		_, err = h.db.Exec(r.Context(), `INSERT INTO net_wlans (ssid, segment_id, password_enc, hidden, note, esppdh_ok) VALUES ($1, $2::uuid, $3, $4, $5, $6)`,
			ssid, seg, enc, hidden, note, esppdhOK)
	} else {
		notice = "wlan-saved"
		if !meterUUIDRe.MatchString(id) {
			networkBack(w, r, "", "gone")
			return
		}
		// keep: leeres Feld behält das Kennwort – außer das WLAN wird ausdrücklich als offen gespeichert
		keep := pw == "" && f.Get("open") != "1"
		tag, e := h.db.Exec(r.Context(), `UPDATE net_wlans SET ssid = $2, segment_id = $3::uuid,
				password_enc = CASE WHEN $7 THEN password_enc ELSE $4 END, hidden = $5, note = $6, esppdh_ok = $8, updated_at = now()
			WHERE id = $1::uuid`, id, ssid, seg, enc, hidden, note, keep, esppdhOK)
		if err = e; e == nil && tag.RowsAffected() == 0 {
			networkBack(w, r, "", "gone")
			return
		}
	}
	switch {
	case networkDup(err):
		networkBack(w, r, "", "wlan-dup")
	case err != nil:
		componentLog("netzwerk").Error().Err(err).Msg("wlan speichern")
		networkBack(w, r, "", "save")
	default:
		componentLog("netzwerk").Info().Str("benutzer", getUser(r).ID).Str("wlan", ssid).Bool("esppdh", esppdhOK).Msg("wlan gespeichert")
		networkBack(w, r, notice, "")
	}
}

// errNetNoWLAN: das WLAN gibt es nicht (mehr).
var errNetNoWLAN = errors.New("WLAN nicht gefunden")

// networkWLANSecret liefert Name und Kennwort eines WLANs für Bereiche, die es
// brauchen (z. B. ESPPDH beim Bauen der Firmware). Nie für eine Anzeige verwenden.
// Prüft keine Freigabe – ESPPDH prüft esppdh_ok vorher selbst (esppdhResolve).
func (h *Handler) networkWLANSecret(ctx context.Context, id string) (ssid, password string, err error) {
	if !meterUUIDRe.MatchString(id) {
		return "", "", errNetNoWLAN
	}
	var enc string
	if err := h.db.QueryRow(ctx, `SELECT ssid, password_enc FROM net_wlans WHERE id = $1::uuid`, id).Scan(&ssid, &enc); err != nil {
		return "", "", errNetNoWLAN
	}
	if enc == "" {
		return ssid, "", nil
	}
	if password, err = decryptSecret(h.networkKey(), enc); err != nil {
		return "", "", errors.New("WLAN-Kennwort kann nicht entschlüsselt werden – der Schlüssel hat sich geändert. Bitte das Kennwort auf der Seite „Netzwerk“ neu eintragen.")
	}
	return ssid, password, nil
}
