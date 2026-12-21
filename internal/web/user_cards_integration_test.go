//go:build integration

package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// Karten einlernen (0.82.306): Anlernen am Terminal, Doppelte, Obergrenze, Löschen mit Recht und Abteilung,
// Liste ohne Karteninhalt, Anmeldung über die neue Tabelle.
func TestUserCardsIntegration(t *testing.T) {
	e := newATEnv(t)
	h := authDBHandler(e)
	h.users = users.NewService(users.NewRepository(e.pool), h.jwtSecret, 1)
	h.tmpl = loadTestTemplates(t)
	t.Chdir("../..")
	a := runAddrs(e)

	pid, _ := authAccount(e, "zz-kp", "user", "richtig", false)
	qid, _ := authAccount(e, "zz-kq", "user", "richtig", false)
	nopw, _ := authAccount(e, "zz-kn", "user", "richtig", false)
	e.exec(`UPDATE users SET password_hash = '' WHERE id = $1::uuid`, nopw)
	legacy := "ZZ-ALT" + e.sfx
	e.exec(`UPDATE users SET rfid_uid = $2 WHERE id = $1::uuid`, qid, legacy)

	terminalOn := true
	h.cardEnrollFn = func(*http.Request) (string, bool) { return "", terminalOn }

	enroll := func(uid, pw, card string) *httptest.ResponseRecorder {
		body := url.Values{"password": {pw}, "card": {card}}.Encode()
		r := httptest.NewRequest(http.MethodPost, "/account/cards", strings.NewReader(body))
		r.RemoteAddr = a.inR(4) + ":5000"
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.AccountCardsEnroll(rec, withUser(r, &users.User{ID: uid, Role: users.Role("user")}))
		return rec
	}
	count := func(uid string) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM user_cards WHERE user_id = $1::uuid`, uid).Scan(&n))
		return n
	}
	card1, card2 := "ZZ-N1"+e.sfx, "ZZ-N2"+e.sfx

	t.Run("kennwort", func(t *testing.T) {
		if rec := enroll(pid, "falsch", card1); rec.Code != http.StatusUnauthorized || count(pid) != 0 {
			t.Fatalf("falsches Kennwort: %d, Karten %d", rec.Code, count(pid))
		}
		if rec := enroll(pid, "", card1); rec.Code != http.StatusUnauthorized || count(pid) != 0 {
			t.Fatalf("ohne Kennwort: %d, Karten %d", rec.Code, count(pid))
		}
		if rec := enroll(nopw, "", card1); rec.Code != http.StatusForbidden || count(nopw) != 0 {
			t.Fatalf("Konto ohne Kennwort: %d", rec.Code)
		}
	})
	t.Run("terminal nicht freigegeben", func(t *testing.T) {
		terminalOn = false
		defer func() { terminalOn = true }()
		if rec := enroll(pid, "richtig", card1); rec.Code != http.StatusForbidden || count(pid) != 0 {
			t.Fatalf("gesperrtes Terminal: %d", rec.Code)
		}
		r := withUser(httptest.NewRequest(http.MethodGet, "/account/cards", nil), &users.User{ID: pid})
		rec := httptest.NewRecorder()
		h.AccountCardsPage(rec, r)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("Seite ohne Freigabe: %d", rec.Code)
		}
	})
	t.Run("anlernen und mehrere Karten", func(t *testing.T) {
		if rec := enroll(pid, "richtig", card1); rec.Code != http.StatusSeeOther || count(pid) != 1 {
			t.Fatalf("erste Karte: %d %s", rec.Code, rec.Body.String())
		}
		if rec := enroll(pid, "richtig", card2); rec.Code != http.StatusSeeOther || count(pid) != 2 {
			t.Fatalf("zweite Karte: %d", rec.Code)
		}
		var plain int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM user_cards WHERE uid_hash IN ($1, $2)`, card1, card2).Scan(&plain))
		if plain != 0 {
			t.Fatal("Karten-ID steht im Klartext in der Tabelle")
		}
	})
	t.Run("doppelte Karte ohne Auskunft", func(t *testing.T) {
		own := enroll(pid, "richtig", card1)       // eigene, schon angelernte Karte
		other := enroll(qid, "richtig", card1)     // Karte einer anderen Person
		old := enroll(qid, "richtig", legacy)      // Karte im alten Feld (eigene)
		fremdAlt := enroll(pid, "richtig", legacy) // Karte im alten Feld einer anderen Person
		for name, rec := range map[string]*httptest.ResponseRecorder{"eigen": own, "fremd": other, "alt": old, "fremdAlt": fremdAlt} {
			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), msgCardTaken) {
				t.Errorf("%s: %d", name, rec.Code)
			}
		}
		if other.Body.String() == "" || strings.Contains(other.Body.String(), "zz-kp") || strings.Contains(other.Body.String(), "ZZzz-kp") {
			t.Error("Antwort verrät den Besitzer")
		}
		if count(qid) != 0 {
			t.Error("fremde Karte wurde doppelt angelernt")
		}
	})
	t.Run("ungültig und leer", func(t *testing.T) {
		if rec := enroll(pid, "richtig", ""); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("leer: %d", rec.Code)
		}
		if rec := enroll(pid, "richtig", "ab\x00cd"); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("Steuerzeichen: %d", rec.Code)
		}
	})
	t.Run("Obergrenze", func(t *testing.T) {
		wid, _ := authAccount(e, "zz-kw", "user", "richtig", false)
		for i := 0; i < cardsPerPerson; i++ {
			e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2))`, wid, "ZZ-W"+e.sfx+strings.Repeat("a", i+1))
		}
		if rec := enroll(wid, "richtig", "ZZ-W"+e.sfx+"neu"); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "so viele Karten") {
			t.Fatalf("elfte Karte: %d", rec.Code)
		}
	})
	t.Run("Anmeldung über die neue Tabelle", func(t *testing.T) {
		from := httptest.NewRequest(http.MethodPost, "/login/rfid", nil)
		from.RemoteAddr = a.inR(5) + ":5000"
		out := h.checkCard(from, card2, "rfid")
		if !out.OK || out.User == nil || out.User.ID != pid {
			t.Fatalf("Anmeldung mit angelernter Karte: %+v", out)
		}
		var used bool
		e.must(e.pool.QueryRow(e.ctx, `SELECT last_used_at IS NOT NULL FROM user_cards WHERE uid_hash = pdh_card_hash($1)`, card2).Scan(&used))
		if !used {
			t.Error("last_used_at nicht gesetzt")
		}
		var unused bool
		e.must(e.pool.QueryRow(e.ctx, `SELECT last_used_at IS NULL FROM user_cards WHERE uid_hash = pdh_card_hash($1)`, card1).Scan(&unused))
		if !unused {
			t.Error("andere Karte fälschlich als benutzt markiert")
		}
		// altes Feld gilt weiter
		from2 := httptest.NewRequest(http.MethodPost, "/login/rfid", nil)
		from2.RemoteAddr = a.inR(6) + ":5000"
		if out := h.checkCard(from2, legacy, "rfid"); !out.OK || out.User == nil || out.User.ID != qid {
			t.Fatalf("Anmeldung mit Karte aus dem alten Feld: %+v", out)
		}
	})

	// ── Löschen und Liste ──
	admin := e.user("zz-kadm", "user", false)
	plain := e.user("zz-kplain", "user", false)
	other := e.user("zz-kdept", "user", false)
	dept, otherDept := e.dept("KartenA"), e.dept("KartenB")
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, pid, dept)
	e.grant(admin, permCardsView, "", true)
	e.grant(admin, permCardsDelete, "", true)
	e.grant(other, permCardsView, otherDept, true)
	e.grant(other, permCardsDelete, otherDept, true)
	e.grant(plain, permCardsView, "", true) // nur Ansicht
	e.warm()
	cid := e.id(`SELECT id::text FROM user_cards WHERE user_id = $1::uuid ORDER BY created_at LIMIT 1`, pid)
	del := func(uid, id string) *httptest.ResponseRecorder {
		r := chi.NewRouter()
		r.Post("/cards/{id}/delete", h.CardDeleteWeb)
		req := withUser(httptest.NewRequest(http.MethodPost, "/cards/"+id+"/delete", nil), &users.User{ID: uid, Role: users.Role("user")})
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	t.Run("Löschen nur mit Recht", func(t *testing.T) {
		if rec := del(pid, cid); rec.Code != http.StatusForbidden || count(pid) != 2 {
			t.Fatalf("eigene Karte löschen: %d", rec.Code)
		}
		if rec := del(plain, cid); rec.Code != http.StatusForbidden || count(pid) != 2 {
			t.Fatalf("nur Ansicht: %d", rec.Code)
		}
		if rec := del(other, cid); rec.Code != http.StatusForbidden || count(pid) != 2 {
			t.Fatalf("Recht nur in fremder Abteilung: %d", rec.Code)
		}
		if rec := del(admin, "kein-uuid"); rec.Code != http.StatusForbidden {
			t.Fatalf("ungültige ID: %d", rec.Code)
		}
	})
	t.Run("Liste ohne Karteninhalt", func(t *testing.T) {
		req := withUser(httptest.NewRequest(http.MethodGet, "/cards", nil), &users.User{ID: plain, Role: users.Role("user")})
		rec := httptest.NewRecorder()
		h.CardsPage(rec, req)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, "ZZ") {
			t.Fatalf("Liste: %d", rec.Code)
		}
		for _, bad := range []string{card1, card2, legacy} {
			if strings.Contains(body, bad) {
				t.Errorf("Liste enthält Karteninhalt %q", bad)
			}
		}
		if strings.Contains(body, "/delete") {
			t.Error("Löschknopf ohne Löschrecht")
		}
		req = withUser(httptest.NewRequest(http.MethodGet, "/cards", nil), &users.User{ID: other, Role: users.Role("user")})
		rec = httptest.NewRecorder()
		h.CardsPage(rec, req)
		if strings.Contains(rec.Body.String(), "/cards/"+cid) {
			t.Error("Person aus fremder Abteilung sichtbar")
		}
	})
	t.Run("Löschen mit Recht", func(t *testing.T) {
		if rec := del(admin, cid); rec.Code != http.StatusSeeOther || count(pid) != 1 {
			t.Fatalf("Löschen: %d, Karten %d", rec.Code, count(pid))
		}
		// altes Feld: Löschen entfernt auch die Kopie im Benutzer
		e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2))`, qid, legacy)
		lid := e.id(`SELECT id::text FROM user_cards WHERE user_id = $1::uuid`, qid)
		if rec := del(admin, lid); rec.Code != http.StatusSeeOther {
			t.Fatalf("Löschen mit altem Feld: %d", rec.Code)
		}
		var left *string
		e.must(e.pool.QueryRow(e.ctx, `SELECT rfid_uid FROM users WHERE id = $1::uuid`, qid).Scan(&left))
		if left != nil && *left != "" {
			t.Error("alte Karte im Benutzer gilt weiter")
		}
		from := httptest.NewRequest(http.MethodPost, "/login/rfid", nil)
		from.RemoteAddr = a.inR(7) + ":5000"
		if out := h.checkCard(from, legacy, "rfid"); out.OK {
			t.Error("gelöschte Karte meldet noch an")
		}
		var hist int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND message LIKE '%'||$2||'%'`, pid, card1).Scan(&hist))
		if hist != 0 {
			t.Error("Karten-ID im Verlauf")
		}
	})
}
