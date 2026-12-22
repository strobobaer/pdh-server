//go:build integration

package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// Nachprüfung 0.82.306: Obergrenze vor „vergeben“, jeder Fehlversuch zählt, Löschen beendet Anmeldungen; seit 0.82.319
// lernt die Verwaltung Karten auf der Benutzerseite an und jede Person löscht ihre eigenen (das alte Feld entfiel).
func TestUserCardsFollowUp(t *testing.T) {
	e := newATEnv(t)
	h := authDBHandler(e)
	h.users = users.NewService(users.NewRepository(e.pool), h.jwtSecret, 1)
	h.tmpl = loadTestTemplates(t)
	t.Chdir("../..")
	a := runAddrs(e)
	h.cardEnrollFn = func(*http.Request) (string, bool) { return "", true }
	enroll := func(uid, card string) *httptest.ResponseRecorder {
		body := url.Values{"password": {"richtig"}, "card": {card}}.Encode()
		r := httptest.NewRequest(http.MethodPost, "/account/cards", strings.NewReader(body))
		r.RemoteAddr = a.inR(8) + ":5000"
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.AccountCardsEnroll(rec, withUser(r, &users.User{ID: uid, Role: users.Role("user")}))
		return rec
	}

	t.Run("Obergrenze vor vergeben, Bremse zählt alles", func(t *testing.T) {
		full, _ := authAccount(e, "zz-kfull", "user", "richtig", false)
		foreign := "ZZ-F" + e.sfx
		e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ((SELECT id FROM users WHERE username = $1), pdh_card_hash($2))`, "zz-kfull"+e.sfx, foreign)
		for i := 1; i < cardsPerPerson; i++ {
			e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2))`, full, "ZZ-FULL"+e.sfx+strings.Repeat("b", i))
		}
		other, _ := authAccount(e, "zz-kown", "user", "richtig", false)
		taken := "ZZ-T" + e.sfx
		e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2))`, other, taken)
		// Person mit voller Liste: vergebene und freie Karte bekommen dieselbe Antwort
		r1, r2 := enroll(full, taken), enroll(full, "ZZ-FREI"+e.sfx)
		if r1.Code != http.StatusConflict || r2.Code != r1.Code || !strings.Contains(r1.Body.String(), "so viele Karten") || !strings.Contains(r2.Body.String(), "so viele Karten") {
			t.Fatalf("volle Liste: %d / %d", r1.Code, r2.Code)
		}
		// fünf Fehlversuche (vergeben, zu viele, ungültig) sperren, danach 429 auch für die freie Karte
		enroll(full, taken)
		enroll(full, "ab\x00")
		enroll(full, "ZZ-FREI2"+e.sfx)
		if rec := enroll(full, "ZZ-FREI3"+e.sfx); rec.Code != http.StatusTooManyRequests {
			t.Fatalf("nach fünf Fehlversuchen: %d", rec.Code)
		}
	})

	t.Run("Löschen beendet Anmeldungen", func(t *testing.T) {
		pid, _ := authAccount(e, "zz-kdel", "user", "richtig", false)
		adm := e.user("zz-kdeladm", "user", false)
		e.grant(adm, permCardsDelete, "", true)
		e.warm()
		e.exec(`UPDATE users SET tokens_valid_after = NULL WHERE id = $1::uuid`, pid)
		e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2))`, pid, "ZZ-DEL"+e.sfx)
		e.exec(`INSERT INTO login_devices (user_id, token_hash, label, paused, expires_at) VALUES ($1::uuid, $2, 'Test', false, now() + interval '1 day')`, pid, "hash-"+e.sfx)
		cid := e.id(`SELECT id::text FROM user_cards WHERE user_id = $1::uuid`, pid)
		r := chi.NewRouter()
		r.Post("/cards/{id}/delete", h.CardDeleteWeb)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, withUser(httptest.NewRequest(http.MethodPost, "/cards/"+cid+"/delete", nil), &users.User{ID: adm, Role: users.Role("user")}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("Löschen: %d", rec.Code)
		}
		if got := e.id(`SELECT (tokens_valid_after IS NOT NULL AND tokens_valid_after > now() - interval '1 minute')::text FROM users WHERE id = $1::uuid`, pid); got != "true" {
			t.Error("Sitzungen der Person gelten nach dem Löschen weiter (tokens_valid_after)")
		}
		if n := e.id(`SELECT count(*)::text FROM login_devices WHERE user_id = $1::uuid`, pid); n != "0" {
			t.Error("gemerkte Geräte bleiben")
		}
	})

	t.Run("Benutzer anlegen kennt keine Karte, Karte für andere anlernen", func(t *testing.T) {
		in := &users.CreateUserInput{Username: "zz-kreg" + e.sfx, Email: "zz-kreg" + e.sfx + "@x.test", FirstName: "A", LastName: "B", Role: users.Role("user")}
		u, err := h.users.Register(e.ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		e.t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM users WHERE id = $1::uuid`, u.ID) })
		if e.id(`SELECT count(*)::text FROM user_cards WHERE user_id = $1::uuid`, u.ID) != "0" {
			t.Fatal("neues Konto hat schon eine Karte")
		}
		adm := e.user("zz-kaddadm", "user", false)
		plain := e.user("zz-kaddplain", "user", false)
		e.grant(adm, permCardsAdd, "", true)
		e.warm()
		add := func(by, target, card string) *httptest.ResponseRecorder {
			r := chi.NewRouter()
			r.Post("/users/{id}/cards", h.CardAddWeb)
			req := withUser(httptest.NewRequest(http.MethodPost, "/users/"+target+"/cards", strings.NewReader(url.Values{"card": {card}}.Encode())), &users.User{ID: by, Role: users.Role("user")})
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			return rec
		}
		card := "ZZ-USR" + e.sfx
		if rec := add(plain, u.ID, card); rec.Code != http.StatusForbidden {
			t.Fatalf("ohne Recht: %d", rec.Code)
		}
		if rec := add(adm, u.ID, card); rec.Code != http.StatusSeeOther {
			t.Fatalf("anlernen: %d %s", rec.Code, rec.Body.String())
		}
		if e.id(`SELECT count(*)::text FROM user_cards WHERE user_id = $1::uuid AND uid_hash = pdh_card_hash($2)`, u.ID, card) != "1" {
			t.Fatal("Karte nicht in user_cards")
		}
		// dieselbe Karte bei einer zweiten Person: bereits vergeben, ohne zu sagen, bei wem
		second := e.user("zz-kreg2", "user", false)
		rec := add(adm, second, strings.ToLower(card))
		if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || !strings.Contains(loc, "bereits") {
			t.Fatalf("doppelte Karte: %d %q", rec.Code, loc)
		}
		if e.id(`SELECT count(*)::text FROM user_cards WHERE user_id = $1::uuid`, second) != "0" {
			t.Error("Karte doppelt vergeben")
		}
		// mit Recht nur in einer fremden Abteilung: keine Wirkung
		deptOther, deptOwn := e.dept("KartenAddA"), e.dept("KartenAddB")
		e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, second, deptOwn)
		scoped := e.user("zz-kaddscope", "user", false)
		e.grant(scoped, permCardsAdd, deptOther, true)
		e.warm()
		if rec := add(scoped, second, "ZZ-SCOPE"+e.sfx); rec.Code != http.StatusForbidden {
			t.Fatalf("Recht nur in fremder Abteilung: %d", rec.Code)
		}
		if rec := add(adm, "kein-uuid", "X"); rec.Code != http.StatusForbidden {
			t.Fatalf("ungültige ID: %d", rec.Code)
		}
	})

	t.Run("eigene Karte selbst löschen", func(t *testing.T) {
		pid, _ := authAccount(e, "zz-kself", "user", "richtig", false)
		fremd, _ := authAccount(e, "zz-kselffremd", "user", "richtig", false)
		e.exec(`UPDATE users SET tokens_valid_after = NULL WHERE id = $1::uuid`, pid)
		e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2))`, pid, "ZZ-SELF"+e.sfx)
		e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2))`, fremd, "ZZ-SELFF"+e.sfx)
		own := e.id(`SELECT id::text FROM user_cards WHERE user_id = $1::uuid`, pid)
		foreign := e.id(`SELECT id::text FROM user_cards WHERE user_id = $1::uuid`, fremd)
		del := func(uid, id string) *httptest.ResponseRecorder {
			r := chi.NewRouter()
			r.Post("/account/cards/{id}/delete", h.AccountCardDelete)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, withUser(httptest.NewRequest(http.MethodPost, "/account/cards/"+id+"/delete", nil), &users.User{ID: uid, Role: users.Role("user")}))
			return rec
		}
		if rec := del(pid, foreign); rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "err=not_found") ||
			e.id(`SELECT count(*)::text FROM user_cards WHERE user_id = $1::uuid`, fremd) != "1" {
			t.Fatalf("fremde Karte löschen: %d %q", rec.Code, rec.Header().Get("Location"))
		}
		if rec := del(pid, own); rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "ok=geloescht") {
			t.Fatalf("eigene Karte löschen: %d %q", rec.Code, rec.Header().Get("Location"))
		}
		if e.id(`SELECT count(*)::text FROM user_cards WHERE user_id = $1::uuid`, pid) != "0" {
			t.Error("eigene Karte blieb")
		}
		if got := e.id(`SELECT (tokens_valid_after IS NOT NULL)::text FROM users WHERE id = $1::uuid`, pid); got != "true" {
			t.Error("Anmeldungen der Person enden nach dem Löschen nicht")
		}
		// anschließend wieder anlernen (Auflegen): geht, die Karte ist frei
		if rec := enroll(pid, "ZZ-SELF"+e.sfx); rec.Code != http.StatusSeeOther {
			t.Fatalf("wieder anlernen: %d", rec.Code)
		}
		h.cardEnrollFn = func(*http.Request) (string, bool) { return "", false }
		if rec := del(pid, own); rec.Code != http.StatusForbidden {
			t.Fatalf("ohne freigegebenes Terminal: %d", rec.Code)
		}
	})
}

// Dritte Nachprüfung 0.82.306: Kartenzahl am Benutzer, atomare Bremse, keine Verklemmung, Löschen bei allen Konten.
func TestUserCardsRound3(t *testing.T) {
	e := newATEnv(t)
	h := authDBHandler(e)
	h.users = users.NewService(users.NewRepository(e.pool), h.jwtSecret, 1)
	h.tmpl = loadTestTemplates(t)
	t.Chdir("../..")
	a := runAddrs(e)
	h.cardEnrollFn = func(*http.Request) (string, bool) { return "", true }
	enroll := func(uid, card string) *httptest.ResponseRecorder {
		body := url.Values{"password": {"richtig"}, "card": {card}}.Encode()
		r := httptest.NewRequest(http.MethodPost, "/account/cards", strings.NewReader(body))
		r.RemoteAddr = a.inR(9) + ":5000"
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.AccountCardsEnroll(rec, withUser(r, &users.User{ID: uid, Role: users.Role("user")}))
		return rec
	}

	t.Run("Kartenzahl", func(t *testing.T) {
		pid := e.user("zz-kcnt", "user", false)
		if n := h.userCardCount(e.ctx, pid); n != 0 {
			t.Fatalf("keine Karte: %d", n)
		}
		e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2)), ($1::uuid, pdh_card_hash($3))`, pid, "ZZ-C1"+e.sfx, "ZZ-C2"+e.sfx)
		if n := h.userCardCount(e.ctx, pid); n != 2 {
			t.Fatalf("zwei angelernte: %d", n)
		}
	})

	t.Run("Bremse ist atomar", func(t *testing.T) {
		pid, _ := authAccount(e, "zz-kpar", "user", "richtig", false)
		var wg sync.WaitGroup
		var mu sync.Mutex
		codes := map[int]int{}
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rec := enroll(pid, "ab\x00")
				mu.Lock()
				codes[rec.Code]++
				mu.Unlock()
			}()
		}
		wg.Wait()
		if codes[http.StatusUnprocessableEntity] > 5 {
			t.Fatalf("mehr als 5 Versuche durchgelassen: %v", codes)
		}
	})

	t.Run("keine Verklemmung zwischen Anlernen am Terminal und durch die Verwaltung", func(t *testing.T) {
		pid, _ := authAccount(e, "zz-kdl", "user", "richtig", false)
		adm := e.user("zz-kdladm", "user", false)
		e.grant(adm, permCardsAdd, "", true)
		e.warm()
		var wg sync.WaitGroup
		errs := make(chan error, 40)
		for i := 0; i < 10; i++ {
			i := i
			wg.Add(2)
			go func() {
				defer wg.Done()
				rec := enroll(pid, "ZZ-DL"+e.sfx+strings.Repeat("c", i+1))
				if rec.Code >= 500 {
					errs <- fmt.Errorf("anlernen: %d", rec.Code)
				}
			}()
			go func() {
				defer wg.Done()
				r := chi.NewRouter()
				r.Post("/users/{id}/cards", h.CardAddWeb)
				req := withUser(httptest.NewRequest(http.MethodPost, "/users/"+pid+"/cards", strings.NewReader(url.Values{"card": {"ZZ-FORM" + e.sfx + strings.Repeat("d", i+1)}}.Encode())), &users.User{ID: adm, Role: users.Role("user")})
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, req)
				if rec.Code >= 500 {
					errs <- fmt.Errorf("verwaltung: %d", rec.Code)
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Error(err)
		}
		if n := h.userCardCount(e.ctx, pid); n > cardsPerPerson {
			t.Errorf("mehr als %d Karten: %d", cardsPerPerson, n)
		}
	})
}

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
		own := enroll(pid, "richtig", card1)   // eigene, schon angelernte Karte
		other := enroll(qid, "richtig", card1) // Karte einer anderen Person
		for name, rec := range map[string]*httptest.ResponseRecorder{"eigen": own, "fremd": other} {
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
		for _, bad := range []string{card1, card2} {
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
		// eine gelöschte Karte meldet nicht mehr an
		e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2))`, qid, "ZZ-GEL"+e.sfx)
		lid := e.id(`SELECT id::text FROM user_cards WHERE user_id = $1::uuid`, qid)
		if rec := del(admin, lid); rec.Code != http.StatusSeeOther {
			t.Fatalf("Löschen: %d", rec.Code)
		}
		from := httptest.NewRequest(http.MethodPost, "/login/rfid", nil)
		from.RemoteAddr = a.inR(7) + ":5000"
		if out := h.checkCard(from, "ZZ-GEL"+e.sfx, "rfid"); out.OK {
			t.Error("gelöschte Karte meldet noch an")
		}
		var hist int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND message LIKE '%'||$2||'%'`, pid, card1).Scan(&hist))
		if hist != 0 {
			t.Error("Karten-ID im Verlauf")
		}
	})
}
