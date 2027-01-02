package web

// Sicherheitspaket 7: Dateien unter /uploads nur mit Anmeldung und mit Sichtprüfung je Datei.
//
// Der Weg /uploads/* bestimmt je Abruf die Klasse der Datei (aus der Zeile in attachments bzw. dem ersten
// Ordnernamen, nie aus der Endung) und prüft, ob die Person den zugehörigen Datensatz sehen darf – mit denselben
// Funktionen wie die Detailseiten (uploads_sight.go). Der Schalter security.uploads_mode wirkt so:
//
//	off      wie bisher: jeder ruft jede Datei ab (Notbremse, ohne Zählen)
//	report   (Vorgabe) wie bisher ausliefern, aber zählen, was künftig abgewiesen würde
//	enforce  ohne Anmeldung oder ohne Sicht: nicht ausliefern
//
// Öffentlich bleiben nur Firmenlogos (branding/) und Signaturbilder (signatures/); Profilbilder, Office-Vorlagen und
// die Scans der KI-Erfassung haben eigene Wege und sind unter /uploads gesperrt.

import (
	"context"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/users"
)

// Klassen und Gründe (security_uploads_hits).
const (
	upClassPublic  = "public"
	upClassRecord  = "record"  // Datei an einem Datensatz
	upClassShared  = "shared"  // für alle Angemeldeten (Handbuch, Dokumente für Dashboard und Leitstand)
	upClassOrphan  = "orphan"  // kein Datensatz mehr, unbekannter Ordner oder unbekannte Art
	upClassPrivate = "private" // nur über einen eigenen Weg

	upReasonOK        = "ok"
	upReasonAnon      = "anon"      // ohne Anmeldung
	upReasonNoSight   = "nosight"   // angemeldet, aber ohne Sicht auf den Datensatz
	upReasonOrphan    = "orphan"    // verwaist, nur Administratoren
	upReasonUnchecked = "unchecked" // Datenbankfehler: nicht prüfbar
	upReasonBlocked   = "blocked"   // gesperrter Ordner (Profilbilder, Vorlagen, Scans)

	uploadsSightTTL   = 30 * time.Second
	uploadsSightMax   = 20000
	uploadsFlushEvery = 60 * time.Second
	uploadsMaxKeys    = 400 // verschiedene Zählschlüssel je Tag
	uploadsLogPerMin  = 30
)

// uploadsBlockedDirs: Ordner unter uploads, die /uploads nie herausgibt, solange der Schutz nicht „aus“ ist
// (sie haben eigene, geprüfte Wege: /avatar/{id}, /m365/templates/{id}/download, /inventory/scan/{id}/file/{n},
// /app/setup/android.apk).
var uploadsBlockedDirs = []string{"avatars", "office-templates", "inventory-scans", mailinDir, appPackageDir, appWebDir}

// uploadsPublicDirs: öffentlich (Anmeldeseite, Mail-Kopf, Signaturen in fremden Postfächern).
var uploadsPublicDirs = []string{"branding", "signatures"}

type uploadSight int

const (
	sightYes  uploadSight = iota
	sightNo               // Datensatz da, Person darf ihn nicht sehen
	sightGone             // Datensatz gelöscht oder Art unbekannt: wie verwaist
)

type uploadFile struct {
	ID, RefType, RefID, Filename, DocKind string
}

type uploadSightEntry struct {
	res   uploadSight
	until time.Time
}

// uploadsState: Zwischenspeicher der Sichtprüfung und Zähler (je Server).
type uploadsState struct {
	mu       sync.Mutex
	buf      map[[3]string]int
	flushAt  time.Time
	flushing bool
	logFrom  time.Time
	logN     int
	cacheMu  sync.Mutex
	cache    map[string]uploadSightEntry
}

// UploadsHandler: /uploads/* mit Prüfung von Anmeldung und Sicht (siehe Kopf dieser Datei).
func (h *Handler) UploadsHandler(dir string) http.Handler {
	return newUploadsHandler(dir, h.uploadsGuard)
}

// uploadsActor: die Person der Anfrage wie in der Oberfläche (Cookie, Terminal- und Kurzsitzung, Rückzug) oder
// mit Zugangsschlüssel (Bearer) wie an der Schnittstelle. nil = nicht angemeldet.
func (h *Handler) uploadsActor(r *http.Request) *users.User {
	if hd := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(hd, "Bearer ") {
		claims, _, ok := h.apiTokenClaims(r)
		if !ok {
			return nil
		}
		if sc, _ := claims["scope"].(string); sc != "" {
			return nil // zweckgebundenes Token (Fertigmeldung am Leitstand) ist keine Sitzung
		}
		sub, _ := claims["sub"].(string)
		iat, _ := claims["iat"].(float64)
		if sub == "" {
			return nil
		}
		if _, status := h.apiAccount(r, sub, int64(iat)); status != 0 {
			return nil
		}
		u, err := h.userByID(r.Context(), sub)
		if err != nil || u == nil {
			return nil
		}
		// Wie sessionUser: eine PDH-Sitzung am Terminal muss noch gelten, ein Gerät muss aktiv und mit dieser
		// Person gekoppelt sein (Sicherheitspaket 8).
		device, _ := claims["device"].(string)
		tsess, _ := claims["tsess"].(string)
		tdev, _ := claims["tdev"].(string)
		if tsess != "" && !h.pdhHandoffCheck(r, tsess, sub, tdev) {
			return nil
		}
		if device != "" && !terminalDevices.active(r.Context(), device, sub, h.deviceByID) {
			return nil
		}
		return u
	}
	return h.sessionUser(r)
}

func uploadsFirst(rel string) string {
	first, _, _ := strings.Cut(rel, "/")
	return first
}

func uploadsIn(first string, list []string) bool {
	for _, d := range list {
		if first == d {
			return true
		}
	}
	return false
}

// uploadsGuard: die Prüfung vor der Auslieferung (uploadsGuard in uploads.go).
func (h *Handler) uploadsGuard(w http.ResponseWriter, r *http.Request, rel string) (uploadsGrant, bool) {
	first := uploadsFirst(rel)
	key := uploadsDirKey(first)
	// Gesperrte Ordner gelten immer – auch in der Notbremse „aus“ (die betrifft nur Anmeldung und Sicht). Verglichen
	// wird wie Windows den Ordner öffnet (Groß-/Kleinschreibung, Punkte und Leerzeichen am Ende, „:“-Strom).
	if uploadsIn(key, uploadsBlockedDirs) {
		h.uploadsCount(upClassPrivate, upReasonBlocked, "")
		uploadsDeny(w)
		http.NotFound(w, r)
		return uploadsGrant{}, false
	}
	if uploadsIn(key, uploadsPublicDirs) {
		if first != key { // eine andere Schreibweise desselben Ordners ist keine öffentliche Datei
			uploadsDeny(w)
			http.NotFound(w, r)
			return uploadsGrant{}, false
		}
		return uploadsGrant{cache: "public, max-age=3600"}, true
	}
	mode := h.secCfg().Uploads
	if mode == "off" {
		return uploadsGrant{cache: "private, no-cache"}, true // Notbremse: keine Prüfung, aber kein gemeinsamer Zwischenspeicher
	}
	enforce := mode == "enforce"
	user := h.uploadsActor(r)
	v := h.uploadJudge(r, user, rel)
	grant := uploadsGrant{filename: v.filename, cache: "private, no-cache"}
	if v.reason == upReasonOK {
		return grant, true
	}
	h.uploadsCount(v.class, v.reason, v.refType)
	h.uploadsLog(r, user, v)
	if !enforce {
		return grant, true
	}
	uploadsDeny(w)
	switch {
	case v.reason == upReasonUnchecked:
		w.Header().Set("Retry-After", "5")
		http.Error(w, "Die Datei kann gerade nicht geprüft werden.", http.StatusServiceUnavailable)
	case user == nil && uploadsIsDocumentRequest(r):
		http.Redirect(w, r, "/login?next="+url.QueryEscape(loginNext(r.URL.RequestURI())), http.StatusFound)
	case user == nil:
		http.Error(w, "Bitte anmelden.", http.StatusUnauthorized)
	default:
		http.NotFound(w, r)
	}
	return uploadsGrant{}, false
}

// uploadsDeny: jede Ablehnung (Umleitung, 401, 404, 503) darf kein Zwischenspeicher (z. B. Cloudflare) behalten –
// sonst bekäme auch die berechtigte Person später dieselbe Ablehnung.
func uploadsDeny(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store")
}

// uploadsIsDocumentRequest: öffnet der Browser die Datei als Seite (Adresse eingetippt oder angeklickt) statt sie in
// eine Seite einzubetten (<img>, fetch)?
func uploadsIsDocumentRequest(r *http.Request) bool {
	if d := r.Header.Get("Sec-Fetch-Dest"); d != "" {
		return d == "document"
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

type uploadVerdict struct {
	class, reason, refType, filename string
}

// uploadJudge: Klasse und Urteil für diese Datei und Person.
func (h *Handler) uploadJudge(r *http.Request, user *users.User, rel string) uploadVerdict {
	v := uploadVerdict{class: upClassOrphan, reason: upReasonOrphan}
	if h.db == nil {
		v.reason = upReasonUnchecked
		return v
	}
	rows, err := h.uploadRows(r.Context(), rel)
	if err != nil {
		componentLog("uploads").Error().Err(err).Msg("datei der anfrage nachschlagen")
		v.reason = upReasonUnchecked
		return v
	}
	if len(rows) > 0 {
		v.class, v.refType, v.filename = upClassRecord, uploadKnownRef(rows[0].RefType), rows[0].Filename
		if rows[0].RefType == "help" || rows[0].RefType == "display" {
			v.class = upClassShared
		}
	}
	if user == nil {
		v.reason = upReasonAnon
		return v
	}
	admin := user.Role == users.RoleAdmin
	req := r.WithContext(withAdminActorWay(context.WithValue(r.Context(), "user", user), user.ID, adminFPOf(r), adminWayOf(r), r.URL.Path)) // Stammabteilung gilt auch für Dateien
	gone, failed := true, false
	for _, f := range rows {
		res, err := h.uploadRowSight(req, rel, f)
		if err != nil {
			componentLog("uploads").Error().Err(err).Str("art", f.RefType).Msg("sicht auf die datei prüfen")
			failed = true
			continue
		}
		switch res {
		case sightYes:
			v.reason, v.class, v.refType, v.filename = upReasonOK, upClassRecord, uploadKnownRef(f.RefType), f.Filename
			if f.RefType == "help" || f.RefType == "display" {
				v.class = upClassShared
			}
			return v
		case sightNo:
			gone = false
		}
	}
	switch {
	case failed:
		v.reason = upReasonUnchecked
	case gone: // kein Datensatz mehr oder keine Zeile: nur Administratoren
		v.class = upClassOrphan
		if admin {
			v.reason = upReasonOK
		} else {
			v.reason = upReasonOrphan
		}
	default:
		v.reason = upReasonNoSight
	}
	return v
}

// uploadRows: die Zeilen in attachments zu diesem Pfad (Kopien teilen sich eine Datei).
func (h *Handler) uploadRows(ctx context.Context, rel string) ([]uploadFile, error) {
	if rel == "" {
		return nil, nil
	}
	rs, err := h.db.Query(ctx, `SELECT id::text, ref_type, ref_id::text, filename, COALESCE(doc_kind, '')
		  FROM attachments WHERE replace(filepath, E'\\', '/') = ANY($1::text[]) ORDER BY created_at LIMIT 20`,
		[]string{rel, "uploads/" + rel, "/uploads/" + rel})
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []uploadFile
	for rs.Next() {
		var f uploadFile
		if err := rs.Scan(&f.ID, &f.RefType, &f.RefID, &f.Filename, &f.DocKind); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rs.Err()
}

// uploadKnownRef: nur bekannte Arten kommen in den Zähler (kein freier Text aus der Datenbank).
func uploadKnownRef(t string) string {
	if _, ok := uploadRefTables[t]; ok {
		return t
	}
	switch t {
	case "help", "display", "maint_check_item", "maint_check_result":
		return t
	}
	return ""
}

// ── Zähler ──────────────────────────────────────────────────────────────────

func (h *Handler) uploadsCount(class, reason, refType string) {
	s := &h.uploads
	s.mu.Lock()
	if s.buf == nil {
		s.buf = map[[3]string]int{}
	}
	k := [3]string{class, reason, refType}
	if _, known := s.buf[k]; known || len(s.buf) < uploadsMaxKeys {
		s.buf[k]++
	}
	due := !s.flushing && time.Since(s.flushAt) >= uploadsFlushEvery
	if due {
		s.flushing = true
	}
	s.mu.Unlock()
	if due {
		go h.uploadsFlush()
	}
}

// uploadsFlush schreibt die gesammelten Zähler gebündelt (nie je Anfrage). Am Spiegel (nur lesen) bleibt es beim
// Server-Protokoll.
func (h *Handler) uploadsFlush() {
	s := &h.uploads
	s.mu.Lock()
	buf := s.buf
	s.buf = nil
	s.flushAt = time.Now()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.flushing = false
		s.mu.Unlock()
	}()
	if h.db == nil || len(buf) == 0 || h.Mirror().On {
		return
	}
	cs, rs, ts, ns := make([]string, 0, len(buf)), make([]string, 0, len(buf)), make([]string, 0, len(buf)), make([]int32, 0, len(buf))
	for k, n := range buf {
		cs, rs, ts, ns = append(cs, k[0]), append(rs, k[1]), append(ts, k[2]), append(ns, int32(n))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := h.db.Exec(ctx, `
		INSERT INTO security_uploads_hits (day, class, reason, ref_type, hits)
		SELECT CURRENT_DATE, n.c, n.r, n.t, n.h FROM unnest($1::text[], $2::text[], $3::text[], $4::int[]) AS n(c, r, t, h)
		ON CONFLICT (day, class, reason, ref_type) DO UPDATE SET hits = security_uploads_hits.hits + EXCLUDED.hits`, cs, rs, ts, ns)
	if err != nil {
		componentLog("uploads").Debug().Err(err).Msg("zähler der dateiabrufe speichern")
		return
	}
	_, _ = h.db.Exec(ctx, `DELETE FROM security_uploads_hits WHERE day < CURRENT_DATE - 30`)
}

// uploadsLog: je abgewiesenem Abruf eine Zeile im Server-Protokoll (Stufe Info), höchstens 30 je Minute.
func (h *Handler) uploadsLog(r *http.Request, u *users.User, v uploadVerdict) {
	s := &h.uploads
	s.mu.Lock()
	if time.Since(s.logFrom) > time.Minute {
		s.logFrom, s.logN = time.Now(), 0
	}
	s.logN++
	ok := s.logN <= uploadsLogPerMin
	s.mu.Unlock()
	if !ok {
		return
	}
	ev := componentLog("uploads").Info().Str("pfad", r.URL.Path).Str("klasse", v.class).Str("grund", v.reason).Str("art", v.refType)
	if u != nil {
		ev = ev.Str("user", u.ID)
	}
	ev.Msg("datei unter /uploads würde beim durchsetzen abgewiesen")
}

// uploadsSummary: Zahlen der Security-Seite (letzte 7 Tage).
type uploadsSummary struct {
	Anon, NoSight, Orphan, Unchecked, Blocked int64
	Top                                       []uploadsTop
}

type uploadsTop struct {
	RefType string
	Hits    int
}

func (h *Handler) uploadsStats(r *http.Request) uploadsSummary {
	var out uploadsSummary
	h.uploadsFlush()
	if h.db == nil {
		return out
	}
	rows, err := h.db.Query(r.Context(), `SELECT reason, COALESCE(SUM(hits), 0)::bigint FROM security_uploads_hits
		 WHERE day >= CURRENT_DATE - 6 GROUP BY reason`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var reason string
			var n int64
			if rows.Scan(&reason, &n) != nil {
				continue
			}
			switch reason {
			case upReasonAnon:
				out.Anon = n
			case upReasonNoSight:
				out.NoSight = n
			case upReasonOrphan:
				out.Orphan = n
			case upReasonUnchecked:
				out.Unchecked = n
			case upReasonBlocked:
				out.Blocked = n
			}
		}
	}
	tr2, err := h.db.Query(r.Context(), `SELECT ref_type, SUM(hits)::int AS n FROM security_uploads_hits
		 WHERE day >= CURRENT_DATE - 6 AND ref_type <> '' AND reason IN ('anon', 'nosight', 'orphan')
		 GROUP BY ref_type ORDER BY n DESC, ref_type LIMIT 5`)
	if err == nil {
		defer tr2.Close()
		for tr2.Next() {
			var x uploadsTop
			if tr2.Scan(&x.RefType, &x.Hits) == nil {
				out.Top = append(out.Top, x)
			}
		}
	}
	return out
}

// uploadBase: Dateiname ohne Ordner (für die Regeln je Dateiart).
func uploadBase(rel string) string { return path.Base(rel) }
