//go:build integration

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"pdh/internal/core/users"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/ruesten"
	"pdh/internal/modules/tickets"
)

// Korrekturrunde 2 (G3, G4): Reihenfolge der Einmal-Kennung in den echten JSON-Wegen des Assistenten.
type onceOrderEnv struct {
	e                    *atEnv
	h                    *Handler
	r                    chi.Router
	term, plant, foreign string
	button               string
	tu                   *users.User
}

func newOnceOrderEnv(t *testing.T) *onceOrderEnv {
	e := newATEnv(t)
	o := &onceOrderEnv{e: e}
	o.plant = e.infra("TWOAnlage", "", "")
	o.foreign = e.infra("TWOFremd", "", "")
	st := ruesten.NewStore(e.pool)
	reason := e.id(`SELECT id::text FROM setup_reasons WHERE key = 'changeover'`)
	b := &ruesten.Button{Name: "TWOTaste" + e.sfx, ReasonID: reason, Active: true}
	e.must(st.SaveButton(e.ctx, b))
	e.must(st.SetInfraButtons(e.ctx, o.plant, []string{b.ID}))
	o.button = b.ID
	o.term = e.user("twoterm", "terminal", true)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, o.term, o.plant)
	e.warm()
	t.Cleanup(func() {
		bg := context.Background()
		inf := []string{o.plant, o.foreign}
		e.pool.Exec(bg, `DELETE FROM setup_times WHERE infrastructure_id = ANY($1::uuid[])`, inf)
		e.pool.Exec(bg, `DELETE FROM downtimes WHERE infrastructure_id = ANY($1::uuid[])`, inf)
		e.pool.Exec(bg, `DELETE FROM faults WHERE infrastructure_id = ANY($1::uuid[])`, inf)
		e.pool.Exec(bg, `DELETE FROM tickets WHERE infrastructure_id = ANY($1::uuid[])`, inf)
		e.pool.Exec(bg, `DELETE FROM infra_setup_buttons WHERE infrastructure_id = ANY($1::uuid[])`, inf)
		e.pool.Exec(bg, `DELETE FROM setup_buttons WHERE name LIKE '%'||$1`, e.sfx)
		e.pool.Exec(bg, `DELETE FROM request_once WHERE user_id = $1::uuid`, o.term)
	})
	o.h = &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), "test-secret", 1), jwtSecret: "test-geheim",
		tmpl: loadTestTemplates(t), faults: faults.NewService(faults.NewRepository(e.pool), nil), tickets: tickets.NewService(tickets.NewRepository(e.pool))}
	terminalTemplatePath = "../../web/templates/terminal.gohtml"
	o.r = chi.NewRouter()
	o.h.terminalRoutes(o.r)
	o.tu = &users.User{ID: o.term, Role: users.Role("terminal"), IsSystemUser: true}
	return o
}

// post sendet wie das Skript (multipart, Accept: application/json, Gerätesitzung).
func (o *onceOrderEnv) post(t *testing.T, path string, fields map[string]string) (int, terminalWizReply) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	_ = mw.Close()
	req := httptest.NewRequest("POST", path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	req.AddCookie(testDeviceCookie(o.h, o.term))
	req = req.WithContext(context.WithValue(req.Context(), "user", o.tu))
	rec := httptest.NewRecorder()
	o.r.ServeHTTP(rec, req)
	var rep terminalWizReply
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("%s: keine JSON-Antwort (%d): %s", path, rec.Code, rec.Body.String())
	}
	return rec.Code, rep
}

// G4: Ohne oder mit ungültiger Kennung endet jeder JSON-Weg mit 400 und dem Kennungshinweis – auch wenn die übrigen
// Eingaben eine Fachprüfung nicht bestehen würden (fremde Anlage, falscher Meldetext, falscher Beginn).
func TestTerminalWizardOnceBeforeChecks(t *testing.T) {
	o := newOnceOrderEnv(t)
	for _, c := range []struct {
		path   string
		fields map[string]string
	}{
		{"/terminal/stoerung", map[string]string{"infra": o.foreign, "text": "x", "kind": "mechanical", "state": "stopped"}},
		{"/terminal/stoerung", map[string]string{"infra": o.plant, "text_id": "01a2028a-49f9-7fc1-8d31-5c44d7a7ec2b", "kind": "x", "state": "x"}},
		{"/terminal/ticket", map[string]string{"infra": o.foreign, "text": "x", "state": "running"}},
		{"/terminal/rusten/start", map[string]string{"infra": o.foreign, "button_id": o.button}},
		{"/terminal/rusten/finish", map[string]string{"infra": o.foreign}},
		{"/terminal/rusten/add", map[string]string{"infra": o.plant, "button_id": o.button, "ago": "7", "dur": "999"}},
		{"/terminal/stillstand/start", map[string]string{"infra": o.foreign, "reason_id": "kaputt"}},
		{"/terminal/stillstand/finish", map[string]string{"infra": o.foreign}},
	} {
		for _, once := range []string{"", "XYZ"} {
			f := map[string]string{"tw_person": "", "once": once}
			for k, v := range c.fields {
				f[k] = v
			}
			code, rep := o.post(t, c.path, f)
			if code != http.StatusBadRequest || rep.OK || rep.Error != terminalOnceMissing {
				t.Errorf("%s once=%q: %d %+v, erwartet 400 %q", c.path, once, code, rep, terminalOnceMissing)
			}
		}
	}
	var n int
	o.e.must(o.e.pool.QueryRow(o.e.ctx, `SELECT (SELECT count(*) FROM setup_times WHERE infrastructure_id = ANY($1::uuid[]))
		+ (SELECT count(*) FROM faults WHERE infrastructure_id = ANY($1::uuid[])) + (SELECT count(*) FROM tickets WHERE infrastructure_id = ANY($1::uuid[]))
		+ (SELECT count(*) FROM downtimes WHERE infrastructure_id = ANY($1::uuid[]))`,
		[]string{o.plant, o.foreign}).Scan(&n))
	if n != 0 {
		t.Fatalf("%d Datensätze angelegt", n)
	}
}

// G3: Eine Panik im echten Ablauf VOR dem ersten Schreiben (hier in der Bremse setupLimiter, unmittelbar vor dem Anlegen der
// Rüstzeit) gibt die Kennung frei: „Nochmal“ mit derselben Kennung legt danach an (nicht „Wird noch gespeichert“).
func TestTerminalWizardPanicBeforeWriteReleases(t *testing.T) {
	o := newOnceOrderEnv(t)
	cases := []struct {
		name, path, once string
		fields           map[string]string
	}{
		{"Nachtragen", "/terminal/rusten/add", "b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1", map[string]string{"button_id": o.button, "ago": "60", "dur": "30"}},
		{"Start", "/terminal/rusten/start", "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2", map[string]string{"button_id": o.button}},
	}
	for _, c := range cases {
		f := map[string]string{"infra": o.plant, "tw_person": "", "once": c.once}
		for k, v := range c.fields {
			f[k] = v
		}
		orig := setupLimiter
		setupLimiter = &easyLimiter{} // ohne Liste: allow() gerät in Panik – im echten Ablauf direkt vor dem Schreiben
		func() {
			defer func() {
				setupLimiter = orig
				if recover() == nil {
					t.Errorf("%s: keine Panik", c.name)
				}
			}()
			o.post(t, c.path, f)
		}()
		var left int
		o.e.must(o.e.pool.QueryRow(o.e.ctx, `SELECT count(*) FROM request_once WHERE user_id = $1::uuid`, o.term).Scan(&left))
		if left != 0 {
			t.Errorf("%s: Kennung nach der Panik noch eingetragen (%d)", c.name, left)
		}
		setupLimiter.mu.Lock()
		delete(setupLimiter.hits, "asset:"+o.plant)
		setupLimiter.mu.Unlock()
		code, rep := o.post(t, c.path, f)
		if code != http.StatusOK || !rep.OK || rep.Again {
			t.Errorf("%s: Nochmal nach der Panik: %d %+v, erwartet angelegt", c.name, code, rep)
		}
		o.e.exec(`DELETE FROM request_once WHERE user_id = $1::uuid`, o.term)
	}
}

// onceBoomWriter: Protokollziel, das bei einer bestimmten Meldung in Panik gerät (sonst schluckt es alles).
type onceBoomWriter struct{ msg string }

func (b onceBoomWriter) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(b.msg)) {
		panic("Protokoll: " + b.msg)
	}
	return len(p), nil
}

// H2: Eine Panik NACH der Schreibmarke (hier im Protokoll unmittelbar nach dem Anlegen der Rüstzeit, im echten Ablauf) lässt
// die Kennung offen: Ist der Eintrag älter als die Frist, antwortet „Nochmal“ mit derselben Kennung „unklar“ und legt nichts
// doppelt an.
func TestTerminalWizardPanicAfterWriteKeepsOpen(t *testing.T) {
	o := newOnceOrderEnv(t)
	f := map[string]string{"infra": o.plant, "tw_person": "", "once": "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3", "button_id": o.button}
	count := func() (n int) {
		o.e.must(o.e.pool.QueryRow(o.e.ctx, `SELECT count(*) FROM setup_times WHERE infrastructure_id = $1::uuid`, o.plant).Scan(&n))
		return n
	}
	orig := log.Logger
	log.Logger = zerolog.New(onceBoomWriter{"rüsten gestartet"})
	func() {
		defer func() {
			log.Logger = orig
			if recover() == nil {
				t.Fatal("keine Panik nach dem Anlegen")
			}
		}()
		o.post(t, "/terminal/rusten/start", f)
	}()
	if n := count(); n != 1 {
		t.Fatalf("%d Rüstzeiten nach der Panik, erwartet 1 (angelegt, dann Panik)", n)
	}
	var open, done int
	o.e.must(o.e.pool.QueryRow(o.e.ctx, `SELECT count(*) FILTER (WHERE path NOT LIKE '%'||$2), count(*) FILTER (WHERE path LIKE '%'||$2)
		FROM request_once WHERE user_id = $1::uuid`, o.term, terminalOnceOK).Scan(&open, &done))
	if open != 1 || done != 0 {
		t.Fatalf("Kennung nach der Panik: %d offen, %d erledigt – erwartet 1 offen", open, done)
	}
	// älter als die Frist: der Ausgang ist unklar
	o.e.exec(`UPDATE request_once SET created_at = created_at - interval '3 minutes' WHERE user_id = $1::uuid`, o.term)
	code, rep := o.post(t, "/terminal/rusten/start", f)
	if code != http.StatusOK || !rep.OK || !rep.Again || !rep.Unclear {
		t.Errorf("Nochmal nach der Panik: %d %+v, erwartet unklar", code, rep)
	}
	if n := count(); n != 1 {
		t.Errorf("%d Rüstzeiten nach „Nochmal“, erwartet weiter 1", n)
	}
}
