package web

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
)

// RFID-Karten einlernen (0.82.306, Entwurf docs/superpowers/specs/2026-12-21-rfid-karten-einlernen-design.md).
//
//   - Anlernen: Eintrag „Meine Karten“ im Benutzermenü, nur an einem Terminal, das der Administrator dafür freigegeben
//     hat (terminal_devices.cards_enroll), und nur für eine Person, die dort per „PDH öffnen“ angemeldet ist. Ein USB-Leser
//     tippt die Karten-ID in ein Feld; verlangt wird das Kennwort der Person (Bremse wie bei der Anmeldung).
//   - Mehrere Karten je Person, jede Karte gehört genau einer Person (Hash, eindeutig). Eine doppelte Karte heißt immer
//     „bereits vergeben“ – nie, bei wem.
//   - Personen löschen ihre eigenen Karten selbst auf „Meine Karten“ (nur dort, am freigegebenen Terminal) und lernen sie durch
//     Auflegen wieder an. Das Benutzerformular hat kein Kartenfeld mehr (das alte Feld users.rfid_uid entfiel mit Migration 435).
//   - Verwaltende: Die Seite „Karten“ unter Personal (people.cards.view) zeigt Person, Anzahl und letzte Anmeldung, nie den
//     Karteninhalt; Löschen mit people.cards.delete, Anlernen für andere (Benutzerseite) mit people.cards.add – je für die
//     Abteilung der Person.
//   - Die Karten-ID steht nirgends im Protokoll, im Verlauf, im Export oder in einer Seite – gespeichert wird nur ihr Hash.

const (
	permCardsView   = "people.cards.view"
	permCardsDelete = "people.cards.delete"
	permCardsAdd    = "people.cards.add"

	// cardsPerPerson: so viele Karten darf eine Person anlernen.
	cardsPerPerson = 10
)

// cardTakenLimit zählt „bereits vergeben“ je Person: Wer Kartennummern durchprobiert, erfährt sonst, welche vergeben sind.
var cardTakenLimit = newFailLimiter(5, 15*time.Minute)

// cardSiteLimit: Fehlversuche je Terminal (bzw. Absender), über alle Konten zusammen.
var cardSiteLimit = newFailLimiter(20, 15*time.Minute)

// Texte der Seite „Meine Karten“ (in der Adresse stehen nur die Kürzel, nie Freitext).
var cardMessages = map[string]string{
	"angelernt": "Die Karte ist angelernt.",
	"geloescht": "Die Karte ist gelöscht. Aus Sicherheitsgründen endet damit jede Anmeldung – bitte neu anmelden.",
}

var cardErrMessages = map[string]string{
	"not_found":   "Die Karte gibt es nicht mehr.",
	"delete_fail": "Die Karte konnte nicht gelöscht werden.",
}

const (
	msgCardTaken      = "Diese Karte ist bereits vergeben."
	msgCardEmpty      = "Bitte die Karte an den Leser halten – das Feld bleibt sonst leer."
	msgCardInvalid    = "Die Karten-ID ist ungültig."
	msgCardMax        = "Es sind schon so viele Karten angelernt, wie erlaubt sind. Nicht mehr benötigte Karten lassen sich löschen."
	msgCardNoPw       = "Für das Anlernen ist ein eigenes Kennwort nötig. Bitte zuerst im Benutzermenü ein Kennwort festlegen."
	msgCardEnrollMany = "Zu viele Versuche. Bitte in einigen Minuten erneut versuchen."
	msgCardSaveFail   = "Die Karte konnte nicht gespeichert werden. Bitte später erneut versuchen."
)

// cardEnrollDevice: Terminal (terminal_devices.id), an dem die Anfrage als Person per „PDH öffnen“ sitzt, wenn der
// Administrator dort das Anlernen erlaubt hat. Der Nachweis ist die geprüfte Sitzung am Terminal (Claims tsess/tdev, serverseitig
// widerrufbar, an das Rückkehr-Cookie des Geräts gebunden) – nie eine Kopfzeile oder ein Formularfeld.
func (h *Handler) cardEnrollDevice(r *http.Request) (string, bool) {
	if h.cardEnrollFn != nil {
		return h.cardEnrollFn(r)
	}
	if h.db == nil {
		return "", false
	}
	c, err := r.Cookie("pdh_token")
	if err != nil || c.Value == "" {
		return "", false
	}
	s := h.parseSessionToken(c.Value)
	if s.problem != "" || s.sub == "" || s.tsess == "" || !slideUUIDRe.MatchString(s.tdev) {
		return "", false
	}
	// volle Prüfung: nicht abgemeldet, Sitzung am Terminal gültig, Gerät nicht gesperrt
	if sub, _, _ := h.sessionToken(r); sub != s.sub {
		return "", false
	}
	var on bool
	err = h.db.QueryRow(r.Context(), `SELECT d.cards_enroll FROM terminal_devices d JOIN users u ON u.id = d.user_id
		WHERE d.id = $1::uuid AND `+deviceActiveSQL, s.tdev).Scan(&on)
	if err != nil || !on {
		return "", false
	}
	return strings.ToLower(s.tdev), true
}

// canEnrollCardHere: zeigt das Benutzermenü „Meine Karten“? Nur für eine Person (kein Systembenutzer) mit eigenem
// Kennwort, an einem Terminal mit erlaubtem Anlernen.
func (h *Handler) canEnrollCardHere(r *http.Request, u *users.User) bool {
	if u == nil || u.ID == "" || u.IsSystemUser {
		return false
	}
	_, ok := h.cardEnrollDevice(r)
	return ok
}

// userCardCount: Zahl der angelernten Karten einer Person (user_cards). Nie der Inhalt.
func (h *Handler) userCardCount(ctx context.Context, userID string) int {
	if h.db == nil || userID == "" {
		return 0
	}
	var n int
	if err := h.db.QueryRow(ctx, `SELECT count(*)::int FROM user_cards WHERE user_id = $1::uuid`, userID).Scan(&n); err != nil {
		return 0
	}
	return n
}

// cardValid: eine brauchbare Karten-ID – nicht leer, nicht zu lang, keine Steuerzeichen.
func cardValid(s string) bool {
	if s == "" || authTooLong(s, authCardMax) || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// AccountCardsData: Seite „Meine Karten“.
type AccountCardsData struct {
	BaseData
	Count      int
	Max        int
	Msg, Err   string
	NeedsLogin bool          // das Konto hat noch kein eigenes Kennwort
	Cards      []accountCard // die eigenen Karten (nie der Inhalt)
}

// accountCard: eine eigene Karte auf „Meine Karten“ – nur Zeile, Zeitpunkte und Terminal, nie die Karten-ID.
type accountCard struct {
	ID, Enrolled, LastUsed, Terminal string
}

func (h *Handler) accountCardsData(r *http.Request, u *users.User) AccountCardsData {
	d := AccountCardsData{
		BaseData: h.baseData(r, "account-cards", "Meine Karten", "Konto"),
		Max:      cardsPerPerson,
	}
	if h.db != nil {
		rows, err := h.db.Query(r.Context(), `SELECT c.id::text, c.created_at, c.last_used_at, COALESCE(t.name, '')
			FROM user_cards c LEFT JOIN terminal_devices t ON t.id = c.enrolled_at_terminal
			WHERE c.user_id = $1::uuid ORDER BY c.created_at`, u.ID)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var id, term string
				var created time.Time
				var used *time.Time
				if rows.Scan(&id, &created, &used, &term) != nil {
					break
				}
				c := accountCard{ID: id, Enrolled: created.Local().Format(cardsTimeDisplay), LastUsed: "nie", Terminal: term}
				if used != nil {
					c.LastUsed = used.Local().Format(cardsTimeDisplay)
				}
				d.Cards = append(d.Cards, c)
			}
		}
	}
	d.Count = len(d.Cards)
	d.NeedsLogin = u.PasswordHash == ""
	return d
}

// AccountCardDelete: POST /account/cards/{id}/delete – die Person löscht eine ihrer eigenen Karten (nur am freigegebenen
// Terminal, wo die Seite „Meine Karten“ erreichbar ist). Eine fremde Karte gibt es hier nie: gelöscht wird nur, was der
// angemeldeten Person gehört. Wie bei jedem Löschen enden danach alle Anmeldungen der Person (Auslöser pdh_card_deleted).
func (h *Handler) AccountCardDelete(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	id := chi.URLParam(r, "id")
	if _, ok := h.cardEnrollDevice(r); !ok || u == nil || u.ID == "" || u.IsSystemUser || foreignSite(r) || !slideUUIDRe.MatchString(id) {
		http.Error(w, "Karten lassen sich nur an einem dafür freigegebenen Terminal verwalten.", http.StatusForbidden)
		return
	}
	tag, err := h.db.Exec(r.Context(), `DELETE FROM user_cards WHERE id = $1::uuid AND user_id = $2::uuid`, id, u.ID)
	if err != nil {
		componentLog("auth").Error().Err(err).Str("user", u.ID).Msg("eigene karte löschen")
		http.Redirect(w, r, "/account/cards?err=delete_fail", http.StatusSeeOther)
		return
	}
	if tag.RowsAffected() == 0 {
		http.Redirect(w, r, "/account/cards?err=not_found", http.StatusSeeOther)
		return
	}
	h.apiAcc.forget(u.ID)
	h.addHistory(r.Context(), "user", u.ID, "card_removed", "", "", "", "Karte von der Person selbst gelöscht", u.ID)
	componentLog("auth").Info().Str("user", u.ID).Str("von", u.ID).Msg("karte selbst gelöscht")
	http.Redirect(w, r, "/account/cards?ok=geloescht", http.StatusSeeOther)
}

// CardAddWeb: POST /users/{id}/cards {card} – Verwaltende lernen einer Person eine Karte an (Benutzerseite). Nur mit
// people.cards.add für die Abteilung der Person; Fehlversuche zählen in dieselbe Bremse wie beim Anlernen am Terminal, damit
// sich über „bereits vergeben“ nicht ausprobieren lässt, welche Karten vergeben sind. Die Karten-ID steht nie im Protokoll.
func (h *Handler) CardAddWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	actor := getUser(r)
	if actor == nil || !slideUUIDRe.MatchString(id) || foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	var dept string
	var isBot, isSys bool
	if err := h.db.QueryRow(r.Context(), `SELECT COALESCE(department_id::text, ''), is_bot, is_system_user FROM users WHERE id = $1::uuid`, id).Scan(&dept, &isBot, &isSys); err != nil {
		http.Error(w, "Benutzer nicht gefunden", http.StatusNotFound)
		return
	}
	var depts []string
	if dept != "" {
		depts = []string{dept}
	}
	if !h.hasPermIn(r, permCardsAdd, depts) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	back := func(msg string, e error) { userRedirect(w, r, id, "master", msg, e) }
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	_ = r.ParseForm()
	card := strings.TrimSpace(r.PostFormValue("card"))
	if isBot || isSys { // Karten von Systembenutzern gelten nie zum Anmelden
		back("", errors.New(msgCardInvalid))
		return
	}
	if card == "" {
		back("", errors.New(msgCardEmpty))
		return
	}
	now := h.authNow()
	if !cardTakenLimit.tryAcquire(actor.ID, now) {
		back("", errors.New(msgCardEnrollMany))
		return
	}
	if !cardValid(card) {
		back("", errors.New(msgCardInvalid))
		return
	}
	switch err := h.enrollCard(r.Context(), id, "", card); {
	case errors.Is(err, errCardTaken):
		back("", errors.New(msgCardTaken))
	case errors.Is(err, errCardMax):
		back("", errors.New(msgCardMax))
	case err != nil:
		componentLog("auth").Error().Err(err).Str("user", id).Msg("karte anlernen (verwaltung) fehlgeschlagen")
		back("", errors.New(msgCardSaveFail))
	default:
		cardTakenLimit.release(actor.ID, now)
		h.addHistory(r.Context(), "user", id, "card_added", "", "", "", "Karte durch die Verwaltung angelernt", actor.ID)
		componentLog("auth").Info().Str("user", id).Str("von", actor.ID).Msg("karte angelernt (verwaltung)")
		back("Die Karte ist angelernt.", nil)
	}
}

// AccountCardsPage: GET /account/cards – nur an einem freigegebenen Terminal; sonst zurück zu „Mein Konto“.
func (h *Handler) AccountCardsPage(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	if !h.canEnrollCardHere(r, u) {
		http.Redirect(w, r, "/users/me", http.StatusSeeOther)
		return
	}
	cur, err := h.users.GetByID(r.Context(), u.ID)
	if err != nil || cur == nil {
		http.Redirect(w, r, "/users/me", http.StatusSeeOther)
		return
	}
	d := h.accountCardsData(r, cur)
	d.Msg = tr(d.Lang, cardMessages[r.URL.Query().Get("ok")])
	d.Err = tr(d.Lang, cardErrMessages[r.URL.Query().Get("err")])
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "account_cards", d)
}

// AccountCardsEnroll: POST /account/cards {password, card} – lernt eine Karte für die angemeldete Person an.
// Reihenfolge: Terminal und Person prüfen, Kennwort prüfen (mit Bremse), erst dann die Karte ansehen.
func (h *Handler) AccountCardsEnroll(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	dev, ok := h.cardEnrollDevice(r)
	if !ok || u == nil || u.ID == "" || u.IsSystemUser || foreignSite(r) {
		http.Error(w, "Karten lassen sich nur an einem dafür freigegebenen Terminal anlernen.", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	_ = r.ParseForm()
	cur, err := h.users.GetByID(r.Context(), u.ID)
	if err != nil || cur == nil {
		http.Error(w, "Konto nicht lesbar", http.StatusInternalServerError)
		return
	}
	d := h.accountCardsData(r, cur)
	w.Header().Set("Cache-Control", "no-store")
	fail := func(status int, msg string) {
		d.Err = tr(d.Lang, msg)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		h.render(w, "account_cards", d)
	}
	card := strings.TrimSpace(r.PostFormValue("card"))
	password := r.PostFormValue("password")

	// 1. Kennwort der Person – dieselbe Bremse wie die Anmeldung (Konto und Absender zählen zusammen).
	if cur.PasswordHash == "" {
		fail(http.StatusForbidden, msgCardNoPw)
		return
	}
	if out := h.checkPersonPassword(r, cur, password, "karte-anlernen", nil); !out.OK {
		switch {
		case out.Blocked() || out.Down() || out.Place():
			fail(http.StatusTooManyRequests, out.Text(d.Lang))
		default:
			fail(http.StatusUnauthorized, users.ErrWrongPassword.Error())
		}
		return
	}

	// 2. Karte prüfen. Jeder Fehlversuch zählt in dieselbe Bremse (5 in 15 Minuten je Person) – ob „ungültig“, „zu viele
	// Karten“ oder „vergeben“ –, damit sich über die Antworten nicht ausprobieren lässt, welche Karten vergeben sind.
	// Der Platz in der Bremse wird atomar vor der Prüfung reserviert (parallele Anfragen umgehen sie so nicht) und nur bei
	// Erfolg oder leerem Feld zurückgegeben. Zusätzlich je Terminal (bzw. Absender), damit nicht über viele Konten geraten wird.
	now := h.authNow()
	siteKey := dev
	if siteKey == "" {
		siteKey = r.RemoteAddr
		if host, _, err := net.SplitHostPort(siteKey); err == nil {
			siteKey = host
		}
	}
	if !cardTakenLimit.tryAcquire(u.ID, now) {
		fail(http.StatusTooManyRequests, msgCardEnrollMany)
		return
	}
	if !cardSiteLimit.tryAcquire(siteKey, now) {
		cardTakenLimit.release(u.ID, now)
		fail(http.StatusTooManyRequests, msgCardEnrollMany)
		return
	}
	giveBack := func() { cardTakenLimit.release(u.ID, now); cardSiteLimit.release(siteKey, now) }
	if card == "" {
		giveBack()
		fail(http.StatusUnprocessableEntity, msgCardEmpty)
		return
	}
	if !cardValid(card) {
		fail(http.StatusUnprocessableEntity, msgCardInvalid)
		return
	}
	name := strings.TrimSpace(cur.FirstName + " " + cur.LastName)
	switch err := h.enrollCard(r.Context(), u.ID, dev, card); {
	case errors.Is(err, errCardTaken):
		authLog(r, false, "karte-anlernen", "", u.ID, name, "karte bereits vergeben")
		fail(http.StatusConflict, msgCardTaken)
	case errors.Is(err, errCardMax):
		fail(http.StatusConflict, msgCardMax)
	case err != nil:
		componentLog("auth").Error().Err(err).Str("user", u.ID).Msg("karte anlernen fehlgeschlagen")
		fail(http.StatusInternalServerError, msgCardSaveFail)
	default:
		giveBack()
		authLog(r, true, "karte-anlernen", "", u.ID, name, "")
		h.addHistory(r.Context(), "user", u.ID, "card_added", "", "", "", "Karte am Terminal angelernt", u.ID)
		http.Redirect(w, r, "/account/cards?ok=angelernt", http.StatusSeeOther)
	}
}

var (
	errCardTaken = errors.New("karte bereits vergeben")
	errCardMax   = errors.New("zu viele karten")
)

// enrollCard speichert die Karte (nur Hash). Prüfung und Eintrag laufen unter einer Sperre, damit zwei gleichzeitige
// Anlernvorgänge nie dieselbe Karte bekommen; zusätzlich ist der Hash in der Tabelle eindeutig.
func (h *Handler) enrollCard(ctx context.Context, userID, device, card string) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('user_cards'))`); err != nil {
		return err
	}
	// Zuerst die Obergrenze: Wer schon die höchste Zahl Karten hat, erfährt nie, ob eine Karte vergeben ist.
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM user_cards WHERE user_id = $1::uuid`, userID).Scan(&n); err != nil {
		return err
	}
	if n >= cardsPerPerson {
		return errCardMax
	}
	var taken bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_cards WHERE uid_hash = pdh_card_hash($1))`, card).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return errCardTaken
	}
	tag, err := tx.Exec(ctx, `INSERT INTO user_cards (user_id, uid_hash, enrolled_at_terminal)
		VALUES ($1::uuid, pdh_card_hash($2), NULLIF($3, '')::uuid) ON CONFLICT (uid_hash) DO NOTHING`, userID, card, device)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errCardTaken
	}
	return tx.Commit(ctx)
}

// ── Seite „Karten“ unter Personal ──

type cardRow struct {
	ID, Enrolled, LastUsed, Terminal string
	PersonName                       string
	CanDelete                        bool
}

type cardPerson struct {
	UserID, Name, Dept string
	Count              int
	LastUsed           string // letzte Anmeldung mit einer Karte der Person, „nie“ ohne
	CanDelete          bool
	Cards              []cardRow
}

// CardsPageData: Seite „Karten“.
type CardsPageData struct {
	BaseData
	People    []cardPerson
	Total     int
	CanDelete bool
	Notice    string
	Err       string
}

var cardsPageMessages = map[string]string{
	"deleted":     "Die Karte ist gelöscht.",
	"not_found":   "Die Karte gibt es nicht mehr.",
	"delete_fail": "Die Karte konnte nicht gelöscht werden.",
}

const cardsTimeDisplay = "02.01.2006 15:04"

// CardsPage: GET /cards – Person, Anzahl Karten, letzte Anmeldung mit Karte; nie der Karteninhalt. Gesehen werden nur
// Personen, für deren Abteilung die Person people.cards.view hat.
func (h *Handler) CardsPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permCardsView) {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	q := r.URL.Query()
	d := CardsPageData{
		BaseData: h.baseData(r, "cards", "Karten", "Personal"),
		Notice:   cardsPageMessages[q.Get("ok")],
		Err:      cardsPageMessages[q.Get("err")],
	}
	rows, err := h.db.Query(r.Context(), `SELECT u.id::text, u.first_name, u.last_name, u.username,
			COALESCE(u.department_id::text, ''), COALESCE(dp.name, ''),
			c.id::text, c.created_at, c.last_used_at, COALESCE(t.name, '')
		FROM user_cards c
		JOIN users u ON u.id = c.user_id
		LEFT JOIN departments dp ON dp.id = u.department_id
		LEFT JOIN terminal_devices t ON t.id = c.enrolled_at_terminal
		ORDER BY lower(u.last_name), lower(u.first_name), u.id, c.created_at LIMIT 10000`)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("karten: liste laden")
		d.Err = "Die Karten konnten nicht geladen werden."
		h.render(w, "cards", d)
		return
	}
	defer rows.Close()
	sees := map[string]bool{} // je Abteilung: Recht (einmal prüfen)
	allow := func(perm, dept string) bool {
		key := perm + "|" + dept
		if v, ok := sees[key]; ok {
			return v
		}
		var depts []string
		if dept != "" {
			depts = []string{dept}
		}
		v := h.hasPermIn(r, perm, depts)
		sees[key] = v
		return v
	}
	var cur *cardPerson
	var lastUsed *time.Time
	flush := func() {
		if cur == nil {
			return
		}
		cur.LastUsed = "nie"
		if lastUsed != nil {
			cur.LastUsed = lastUsed.Local().Format(cardsTimeDisplay)
		}
		d.People = append(d.People, *cur)
		cur = nil
	}
	for rows.Next() {
		var uid, first, last, uname, dept, deptName, cid, term string
		var created time.Time
		var used *time.Time
		if err := rows.Scan(&uid, &first, &last, &uname, &dept, &deptName, &cid, &created, &used, &term); err != nil {
			componentLog("auth").Error().Err(err).Msg("karten: zeile lesen")
			d.Err = "Die Karten konnten nicht geladen werden."
			break
		}
		if !allow(permCardsView, dept) {
			continue
		}
		if cur == nil || cur.UserID != uid {
			flush()
			lastUsed = nil
			cur = &cardPerson{UserID: uid, Name: displayUserName(first, last, uname), Dept: deptName, CanDelete: allow(permCardsDelete, dept)}
		}
		row := cardRow{ID: cid, Enrolled: created.Local().Format(cardsTimeDisplay), LastUsed: "nie", Terminal: term,
			PersonName: strings.NewReplacer("'", "", `"`, "", `\`, "").Replace(cur.Name), CanDelete: cur.CanDelete}
		if used != nil {
			row.LastUsed = used.Local().Format(cardsTimeDisplay)
			if lastUsed == nil || used.After(*lastUsed) {
				lastUsed = used
			}
		}
		cur.Cards = append(cur.Cards, row)
		cur.Count++
		d.Total++
		if cur.CanDelete {
			d.CanDelete = true
		}
	}
	flush()
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "cards", d)
}

// CardDeleteWeb: POST /cards/{id}/delete – löscht eine Karte (Zeile in user_cards, nie über die Karten-ID). Nur mit
// people.cards.delete für die Abteilung der Person. Protokoll im Verlauf der Person und im Server-Protokoll, ohne Karteninhalt.
func (h *Handler) CardDeleteWeb(w http.ResponseWriter, r *http.Request) {
	back := func(code string, isErr bool) {
		k := "ok"
		if isErr {
			k = "err"
		}
		http.Redirect(w, r, "/cards?"+k+"="+url.QueryEscape(code), http.StatusSeeOther)
	}
	id := chi.URLParam(r, "id")
	if !slideUUIDRe.MatchString(id) || foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	var uid, dept string
	err := h.db.QueryRow(ctx, `SELECT c.user_id::text, COALESCE(u.department_id::text, '')
		FROM user_cards c JOIN users u ON u.id = c.user_id WHERE c.id = $1::uuid`, id).Scan(&uid, &dept)
	if errors.Is(err, pgx.ErrNoRows) {
		if !h.hasPermIn(r, permCardsDelete, nil) {
			http.Error(w, "keine berechtigung", http.StatusForbidden)
			return
		}
		back("not_found", true)
		return
	}
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("karte löschen: lesen")
		back("delete_fail", true)
		return
	}
	var depts []string
	if dept != "" {
		depts = []string{dept}
	}
	if !h.hasPermIn(r, permCardsDelete, depts) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if _, err = h.db.Exec(ctx, `DELETE FROM user_cards WHERE id = $1::uuid`, id); err != nil {
		componentLog("auth").Error().Err(err).Msg("karte löschen")
		back("delete_fail", true)
		return
	}
	by := getUser(r).ID
	h.apiAcc.forget(uid) // die Schnittstelle merkt sich Konten kurz: gelöschte Karte endet sofort
	h.addHistory(ctx, "user", uid, "card_removed", "", "", "", "Karte gelöscht", by)
	componentLog("auth").Info().Str("user", uid).Str("von", by).Msg("karte gelöscht")
	back("deleted", false)
}

// TerminalCardsEnrollWeb: POST /core/settings/pdh-terminals/{did}/cards {enabled=1} – erlaubt oder sperrt das Anlernen von
// Karten an einem Terminal (Karte in Verwaltung → Kiosk-Terminals). Wie die übrigen Terminals: hmi.manage ohne
// Abteilungsbegrenzung.
func (h *Handler) TerminalCardsEnrollWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageKiosk(r) || !kioskSameOrigin(r) {
		http.Error(w, "keine Berechtigung (HMI einrichten, ohne Abteilungsbegrenzung)", http.StatusForbidden)
		return
	}
	did := chi.URLParam(r, "did")
	if !slideUUIDRe.MatchString(did) {
		kioskBack(w, r, "", "not_found", "")
		return
	}
	_ = r.ParseForm()
	on := r.PostFormValue("enabled") == "1"
	var userID string
	err := h.db.QueryRow(r.Context(), `UPDATE terminal_devices SET cards_enroll = $2 WHERE id = $1::uuid AND client_kind = 'terminal'
		RETURNING user_id::text`, did, on).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		kioskBack(w, r, "", "not_found", "")
		return
	}
	if err != nil {
		componentLog("terminal").Error().Err(err).Str("device", did).Msg("karten anlernen: einstellung speichern")
		kioskBack(w, r, "", "save_failed", "p-"+did)
		return
	}
	text := "Karten anlernen am Terminal gesperrt"
	if on {
		text = "Karten anlernen am Terminal erlaubt"
	}
	h.addHistory(r.Context(), "user", userID, "terminal_cards", "", "", "", text, getUser(r).ID)
	componentLog("terminal").Info().Str("device", did).Bool("erlaubt", on).Str("von", getUser(r).ID).Msg("karten anlernen: einstellung geändert")
	kioskBack(w, r, "cards_saved", "", "p-"+did)
}
