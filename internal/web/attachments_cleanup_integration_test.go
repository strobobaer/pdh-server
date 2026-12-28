//go:build integration

// Anhänge gelöschter Vorgänge aufräumen (0.82.488): wer darf, was gilt als verwaist, was beim Löschen bleibt.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run AttachCleanup ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/attachments"
)

type acEnv struct {
	*atEnv
	h     *Handler
	admin *users.User
	dir   string // eigener Ordner unter uploads
}

func newACEnv(t *testing.T) *acEnv {
	e := &acEnv{atEnv: newATEnv(t)}
	h, u, _, _, _, _ := e.adminHome(t)
	e.adminMode("off")
	e.h, e.admin, e.dir = h, u, "zz-ac-"+e.sfx
	e.must(os.Chdir("../.."))
	full := filepath.Join(attachments.UploadDir, e.dir)
	e.must(os.MkdirAll(full, 0o755))
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_type = 'attachment' AND created_by = $1::uuid`, u.ID)
		_, _ = e.pool.Exec(bg, `DELETE FROM attachment_cleanup_files WHERE replace(filepath, E'\\', '/') LIKE '%' || $1 || '/%'`, e.dir)
		_, _ = e.pool.Exec(bg, `DELETE FROM attachments WHERE replace(filepath, E'\\', '/') LIKE '%' || $1 || '/%'`, e.dir)
		_ = os.RemoveAll(full)
		_ = os.Remove(attachments.UploadDir) // nur wenn leer
		_ = os.Chdir("internal/web")
	})
	return e
}

// file: Datei unter uploads; gibt den gespeicherten Pfad zurück.
func (e *acEnv) file(name string) string {
	e.t.Helper()
	e.must(os.WriteFile(filepath.Join(attachments.UploadDir, e.dir, name), []byte("x"), 0o644))
	return e.dir + "/" + name
}

func (e *acEnv) there(name string) bool {
	_, err := os.Stat(filepath.Join(attachments.UploadDir, e.dir, name))
	return err == nil
}

// attach: Anhang von vor einer Woche an einem Vorgang, den es nicht gibt (ref "" = zufällige Kennung).
func (e *acEnv) attach(refType, ref, name, path string) string {
	e.t.Helper()
	return e.id(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, size_bytes, created_by, created_at)
		VALUES ($1, COALESCE(NULLIF($2, '')::uuid, gen_random_uuid()), $3, $4, 2048, $5::uuid, now() - interval '7 days') RETURNING id::text`,
		refType, ref, name, path, e.admin.ID)
}

func (e *acEnv) exists(id string) bool {
	return e.id(`SELECT EXISTS (SELECT 1 FROM attachments WHERE id = $1::uuid)::text`, id) == "true"
}

// orphan: gilt der Anhang als verwaist (kein Vorgang, kein Verweis)?
func (e *acEnv) orphan(id string) bool {
	e.t.Helper()
	if e.id(attachCleanupSQL(true)+`SELECT EXISTS (SELECT 1 FROM orphan)::text`, []string{id}) != "true" {
		return false
	}
	used, err := attachments.Linked(e.ctx, e.pool, []attachments.LinkTarget{{ID: id, Path: e.id(`SELECT filepath FROM attachments WHERE id = $1::uuid`, id)}})
	e.must(err)
	return !used[id]
}

func (e *acEnv) call(u *users.User, ids ...string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	if ids == nil {
		e.h.AttachCleanupPage(w, sessionReq("GET", attachCleanupURL, u, nil))
	} else {
		e.h.AttachCleanupWeb(w, sessionReq("POST", attachCleanupURL, u, url.Values{"id": ids}))
	}
	return w
}

func (e *acEnv) ticket() string {
	return e.id(`INSERT INTO tickets (title, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "AC "+e.sfx, e.admin.ID)
}

func TestAttachCleanupWhatIsOrphaned(t *testing.T) {
	e := newACEnv(t)
	n := 0
	att := func(refType, ref string) string {
		n++
		return e.attach(refType, ref, "a.txt", e.dir+"/a"+string(rune('a'+n))+".txt")
	}
	for _, k := range attachCleanupKinds {
		if !e.orphan(att(k.Ref, "")) {
			t.Errorf("%s: gelöschter Vorgang nicht erkannt", k.Ref)
		}
	}
	tk := e.ticket()
	keep := map[string]string{
		"Vorgang gibt es":                       att("ticket", tk),
		"andere Art, gleiche Kennung":           att("fault", tk),
		"Anlage":                                att("infrastructure", ""),
		"Ersatzteil":                            att("inventory", ""),
		"Foto am Prüfpunkt":                     att("maint_check_result", ""),
		"unbekannte Art":                        att("zz-neu", ""),
		"Hilfe":                                 att("help", ""),
		"neu":                                   att("task", ""),
		"umgewandelt":                           att("ticket", ""),
		"Protokoll der Inventur":                att("task", ""),
		"Datei steht im Ersatzteil":             att("task", ""),
		"Protokoll eines Auftrags, den es gibt": att("task", ""),
	}
	e.exec(`UPDATE attachments SET created_at = now() WHERE id = $1::uuid`, keep["neu"])
	e.exec(`INSERT INTO record_moved (old_type, old_id, new_type, new_id) SELECT 'ticket', ref_id, 'fault', gen_random_uuid() FROM attachments WHERE id = $1::uuid`, keep["umgewandelt"])
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_moved WHERE old_id = (SELECT ref_id FROM attachments WHERE id = $1::uuid)`, keep["umgewandelt"])
	})
	if _, err := e.pool.Exec(e.ctx, `UPDATE attachments SET doc_kind = 'stocktake_x' WHERE id = $1::uuid`, keep["Protokoll der Inventur"]); err != nil {
		delete(keep, "Protokoll der Inventur") // festgeschrieben: lässt sich nicht nachstellen
	}
	part := e.id(`INSERT INTO spare_parts (name, part_number, description, created_by)
		SELECT 'AC ' || $1, 'AC-' || $1, 'Bild: /uploads/' || filepath, created_by FROM attachments WHERE id = $2::uuid RETURNING id::text`, e.sfx, keep["Datei steht im Ersatzteil"])
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM spare_parts WHERE id = $1::uuid`, part) })
	infra := e.id(`INSERT INTO infrastructure (name, type) VALUES ($1, 'building'::infra_type) RETURNING id::text`, "AC "+e.sfx)
	mt := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, due_date, created_by) VALUES ($1, $2::uuid, now(), $3::uuid) RETURNING id::text`, "AC "+e.sfx, infra, e.admin.ID)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, mt)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, infra)
	})
	e.exec(`UPDATE attachments SET protocol_task_id = $2::uuid WHERE id = $1::uuid`, keep["Protokoll eines Auftrags, den es gibt"], mt)
	for name, id := range keep {
		if e.orphan(id) {
			t.Errorf("%s: gilt als verwaist", name)
		}
	}
}

func TestAttachCleanupDeletes(t *testing.T) {
	e := newACEnv(t)
	gone := e.attach("ticket", "", "weg.txt", e.file("weg.txt"))
	// zwei Zeilen, eine Datei – einmal mit altem Schrägstrich
	shared := e.attach("task", "", "geteilt.txt", e.file("geteilt.txt"))
	tk := e.ticket()
	other := e.attach("ticket", tk, "geteilt.txt", strings.ReplaceAll(e.dir+"/geteilt.txt", "/", `\`))
	// beim Anzeigen verwaist, beim Löschen nicht mehr
	back := e.attach("ticket", "", "zurueck.txt", e.file("zurueck.txt"))
	rest := e.attach("project", "", "bleibt.txt", e.file("bleibt.txt"))

	body := e.call(e.admin).Body.String()
	for _, want := range []string{"weg.txt", "geteilt.txt", "zurueck.txt", "bleibt.txt", "Projekt", "2 KB", `data-pdh-confirm=`} {
		if !strings.Contains(body, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
	if strings.Contains(body, other) {
		t.Error("Anhang eines vorhandenen Vorgangs in der Liste")
	}
	e.exec(`INSERT INTO tickets (id, title, created_by) SELECT ref_id, 'AC zurück', $2::uuid FROM attachments WHERE id = $1::uuid`, back, e.admin.ID)

	w := e.call(e.admin, gone, shared, back, other, gone)
	loc, _ := url.QueryUnescape(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || !strings.Contains(loc, "msg=Gelöscht: 2 (4") || !strings.Contains(loc, "Nicht gelöscht: 2 ") {
		t.Fatalf("Löschen: %d %s", w.Code, loc)
	}
	for name, c := range map[string]struct {
		id        string
		row, file bool
	}{"weg.txt": {gone, false, false}, "geteilt.txt": {shared, false, true}, "zurueck.txt": {back, true, true}, "bleibt.txt": {rest, true, true}} {
		if e.exists(c.id) != c.row || e.there(name) != c.file {
			t.Errorf("%s: Zeile %v, Datei %v", name, e.exists(c.id), e.there(name))
		}
	}
	if !e.exists(other) {
		t.Error("Anhang eines vorhandenen Vorgangs gelöscht")
	}
	if n := e.id(`SELECT count(*)::text FROM record_history WHERE ref_type = 'attachment' AND action = 'attachment_cleanup' AND created_by = $1::uuid`, e.admin.ID); n != "2" {
		t.Errorf("Protokoll: %s Einträge", n)
	}
	if body = e.call(e.admin).Body.String(); !strings.Contains(body, "Zuletzt gelöscht") || !strings.Contains(body, "weg.txt (Ticket") {
		t.Error("Protokoll fehlt auf der Seite")
	}
	for _, bad := range [][]string{{}, {"x"}} {
		if w := e.call(e.admin, append([]string{}, bad...)...); w.Code == http.StatusSeeOther && !strings.Contains(w.Header().Get("Location"), "err=") {
			t.Errorf("%v angenommen", bad)
		}
	}
	e.h.SetMirror(MirrorInfo{On: true})
	if w := e.call(e.admin, rest); w.Code != http.StatusConflict || !e.exists(rest) {
		t.Errorf("am Spiegel: %d", w.Code)
	}
}

func TestAttachCleanupRights(t *testing.T) {
	e := newACEnv(t)
	id := e.attach("ticket", "", "recht.txt", e.file("recht.txt"))
	uid := e.user("acuser", "user", false)
	e.grant(uid, permAttachCleanup, "", true) // das Recht allein genügt nicht
	e.warm()
	widget := func(u *users.User) statData {
		t.Helper()
		v, err := loadStatAttachCleanup(e.h, adminActorCtx(sessionReq("GET", "/", u, nil), u), u.ID, WidgetInstance{}, nil)
		e.must(err)
		return v.(statData)
	}
	person := &users.User{ID: uid, Role: "user", Active: true}
	denied := func(name string, u *users.User) {
		t.Helper()
		if w := e.call(u); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "recht.txt") {
			t.Errorf("%s: Seite %d", name, w.Code)
		}
		if w := e.call(u, id); w.Code != http.StatusForbidden || !e.exists(id) {
			t.Errorf("%s: Löschen %d", name, w.Code)
		}
		if d := widget(u); d.Value != "–" || d.URL != "" {
			t.Errorf("%s: Widget %+v", name, d)
		}
	}
	denied("Person mit dem Recht", person)
	if w := e.call(e.admin); w.Code != http.StatusOK {
		t.Errorf("Administrator: %d", w.Code)
	}
	if d := widget(e.admin); d.Value == "–" || d.Value == "0" || d.URL != attachCleanupURL {
		t.Errorf("Administrator: Widget %+v", d)
	}
	e.adminMode("on")
	denied("Administrator mit Stammabteilung", e.admin)
}

// Ein Verweis in irgendeiner Text-, JSON- oder Listenspalte hält den Anhang – auch in Tabellen, die es heute nicht gibt,
// und in jeder Schreibweise.
func TestAttachCleanupLinksKeep(t *testing.T) {
	e := newACEnv(t)
	att := func(name string) string { // eindeutiger Name, der sonst nirgends steht
		own := e.id(`SELECT replace(gen_random_uuid()::text, '-', '')`)[:16]
		return e.attach("ticket", "", "anzeige.txt", e.dir+"/"+strings.Replace(name, ".", own+".", 1))
	}
	tab := "zz_links_" + e.sfx
	e.exec(`CREATE TABLE ` + tab + ` (a text, j jsonb, l text[], attachment_id uuid)`)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DROP TABLE `+tab) })
	file := func(id string) string {
		return filepath.Base(e.id(`SELECT filepath FROM attachments WHERE id = $1::uuid`, id))
	}
	keep := map[string]string{}
	add := func(name, col, cast string, value func(id string) string, fname string) {
		id := att(fname)
		if !e.orphan(id) {
			t.Fatalf("%s: schon vor dem Verweis nicht verwaist", name)
		}
		e.exec(`INSERT INTO `+tab+` (`+col+`) VALUES ($1::text`+cast+`)`, value(id))
		keep[name] = id
	}
	add("Text roh", "a", "", func(id string) string { return "siehe /uploads/ticket/" + file(id) + " danke" }, "foto alt.jpg")
	add("Text URL-kodiert", "a", "", func(id string) string { return "[Bild](/uploads/ticket/" + url.PathEscape(file(id)) + ")" }, "Prüfplan Größe.pdf")
	add("Text mit Plus", "a", "", func(id string) string { return "?datei=" + url.QueryEscape(file(id)) }, "Maß und Zahl.pdf")
	add("JSON", "j", "::jsonb", func(id string) string { return `{"o":[{"src":"/uploads/ticket/` + file(id) + `"}]}` }, "bild.png")
	add("Liste", "l", "::text[]", func(id string) string { return `{x,"` + file(id) + `"}` }, "liste.png")
	add("Kennung im Text", "a", "", func(id string) string { return "/attachments/" + strings.ToUpper(id) }, "kennung.png")
	add("Kennung als Spalte", "attachment_id", "::uuid", func(id string) string { return id }, "spalte.png")

	real := func(name, q string, args ...any) {
		id := att("echt.png")
		e.exec(q, append([]any{file(id)}, args...)...)
		keep[name] = id
	}
	tk := e.ticket()
	real("Beschreibung", `UPDATE tickets SET description = 'x /uploads/ticket/' || $1 WHERE id = $2::uuid`, tk)
	real("Kommentar", `INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($2::uuid, $3::uuid, 'Bild: /uploads/t/' || $1)`, tk, e.admin.ID)
	real("Profilbild", `UPDATE users SET avatar_path = $1 WHERE id = $2::uuid`, e.admin.ID)
	real("Verlauf mit Adresse", `INSERT INTO record_history (ref_type, ref_id, action, message, created_by) VALUES ('attachment', gen_random_uuid(), 'x', '/uploads/t/' || $1, $2::uuid)`, e.admin.ID)
	free := att("frei.png")
	e.exec(`INSERT INTO record_history (ref_type, ref_id, action, message, created_by) VALUES ('attachment', gen_random_uuid(), 'x', $1 || ' ' || $2, $3::uuid)`, file(free), free, e.admin.ID)

	var targets []attachments.LinkTarget
	for _, id := range append(slices.Collect(mapsValues(keep)), free) {
		targets = append(targets, attachments.LinkTarget{ID: id, Path: e.id(`SELECT filepath FROM attachments WHERE id = $1::uuid`, id)})
	}
	used, err := attachments.Linked(e.ctx, e.pool, targets)
	e.must(err)
	for name, id := range keep {
		if !used[id] {
			t.Errorf("%s: Verweis nicht gefunden", name)
		}
	}
	if used[free] {
		t.Error("bloßer Name im Verlauf zählt als Verweis")
	}
	// Seite und Löschen
	id := keep["Text URL-kodiert"]
	if body := e.call(e.admin).Body.String(); strings.Contains(body, id) || !strings.Contains(body, free) || !strings.Contains(body, "Nicht in der Liste") {
		t.Error("Liste zeigt verlinkten Anhang oder nennt die übersprungenen nicht")
	}
	e.call(e.admin, id, keep["JSON"])
	if !e.exists(id) || !e.exists(keep["JSON"]) {
		t.Error("verlinkter Anhang gelöscht")
	}
}

func mapsValues(m map[string]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for _, v := range m {
			if !yield(v) {
				return
			}
		}
	}
}

// Wächter: Die Suche nimmt ihre Spalten aus dem Schema. Neu zu entscheiden ist nur, wenn ein Spaltentyp oder eine
// Binärspalte dazukommt, in der ein Verweis stehen könnte.
func TestAttachCleanupColumnTypesKnown(t *testing.T) {
	e := newACEnv(t)
	rows, err := e.pool.Query(e.ctx, `SELECT DISTINCT CASE WHEN t.typname = 'bytea' THEN c.relname || '.' || a.attname ELSE t.typname END
		FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_type t ON t.oid = a.atttypid
		WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('r', 'p') AND a.attnum > 0 AND NOT a.attisdropped
			AND t.typcategory <> 'S' AND t.typtype <> 'e' AND c.relname NOT LIKE 'zz%'`)
	e.must(err)
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	e.must(err)
	known := strings.Fields(`uuid _uuid timestamptz date time bool int2 int4 int8 _int4 _int8 numeric float8 jsonb _text
		design_fonts.bold design_fonts.regular device_identities.pub_cur device_identities.pub_prev doc_assets.data energy_export_files.content
		form_attachments.data form_instances.pdf_data infra_plans.image ledger_seals.hash ledger_seals.prev_hash passkey_used.challenge_hash
		protocols.pdf screensaver_pc_programs.data sync_profiles.logo terminal_slides.image user_passkeys.credential_id user_passkeys.public_key`)
	for _, x := range got {
		if !slices.Contains(known, x) {
			t.Errorf("%s: Kann hier ein Verweis auf einen Anhang stehen? Dann attachments.Linked erweitern, sonst hier eintragen.", x)
		}
	}
}

// Lässt sich die Datei nicht löschen, sagt die Seite das, nennt sie und kann es noch einmal versuchen. Ein Verweis, der
// nach dem Löschen des Eintrags dazukommt, hält die Datei.
func TestAttachCleanupFileStays(t *testing.T) {
	e := newACEnv(t)
	stuck := e.dir + "/klemmt.txt" // ein Ordner mit Inhalt lässt sich nicht wie eine Datei löschen
	e.must(os.MkdirAll(filepath.Join(attachments.UploadDir, stuck, "x"), 0o755))
	id := e.attach("ticket", "", "Klemmt.txt", `\uploads\`+strings.ReplaceAll(stuck, "/", `\`))
	ok := e.attach("ticket", "", "geht.txt", "/uploads/"+e.file("geht.txt"))
	loc := func(w interface{ Header() http.Header }) string {
		s, _ := url.QueryUnescape(w.Header().Get("Location"))
		return s
	}
	if l := loc(e.call(e.admin, id, ok)); !strings.Contains(l, "err=Gelöscht: 2") || !strings.Contains(l, "Eintrag gelöscht, Datei nicht: Klemmt.txt.") {
		t.Fatalf("Meldung: %s", l)
	}
	if e.exists(id) || e.exists(ok) || e.there("geht.txt") || !e.there("klemmt.txt") {
		t.Error("Einträge oder Dateien falsch")
	}
	if body := e.call(e.admin).Body.String(); !strings.Contains(body, "Dateien noch nicht entfernt") || !strings.Contains(body, "Klemmt.txt</li>") || strings.Contains(body, "geht.txt</li>") {
		t.Error("übrige Datei steht nicht auf der Seite")
	}
	retry := func() string {
		w := httptest.NewRecorder()
		e.h.AttachCleanupWeb(w, sessionReq("POST", attachCleanupURL, e.admin, url.Values{"retry": {"1"}}))
		return loc(w)
	}
	if l := retry(); !strings.Contains(l, "Eintrag gelöscht, Datei nicht: Klemmt.txt") {
		t.Errorf("zweiter Versuch: %s", l)
	}
	e.must(os.Remove(filepath.Join(attachments.UploadDir, stuck, "x")))
	e.exec(`UPDATE users SET avatar_path = $1 WHERE id = $2::uuid`, stuck, e.admin.ID)
	if l := retry(); !strings.Contains(l, "Klemmt.txt") || !e.there("klemmt.txt") {
		t.Errorf("neuer Verweis: %s", l)
	}
	e.exec(`UPDATE users SET avatar_path = NULL WHERE id = $1::uuid`, e.admin.ID)
	if l := retry(); !strings.Contains(l, "msg=") || e.there("klemmt.txt") {
		t.Errorf("letzter Versuch: %s", l)
	}
	if n := e.id(`SELECT count(*)::text FROM attachment_cleanup_files WHERE attachment_id IN ($1::uuid, $2::uuid)`, id, ok); n != "0" {
		t.Errorf("%s Vermerke übrig", n)
	}
}

// Die Kopie in Nextcloud heißt nach dem bereinigten Namen; ein anderer Anhang kann dieselbe meinen.
func TestAttachCleanupSharedCopy(t *testing.T) {
	e := newACEnv(t)
	a := e.attach("ticket", "", "Plan: A.pdf", e.dir+"/1.pdf")
	ref := e.id(`SELECT ref_id::text FROM attachments WHERE id = $1::uuid`, a)
	row := attachments.Attachment{ID: a, RefType: "ticket", RefID: ref, Filename: "Plan: A.pdf"}
	check := func(want bool) {
		t.Helper()
		if got, err := attachments.SharesCopy(e.ctx, e.pool, row); err != nil || got != want {
			t.Errorf("gemeinsame Kopie: %v (%v), erwartet %v", got, err, want)
		}
	}
	e.attach("ticket", ref, "Plan B.pdf", e.dir+"/2.pdf")
	check(false)
	e.attach("ticket", ref, "Plan- A.pdf", e.dir+"/3.pdf")
	check(true)
}

// Antwortet Nextcloud nicht, bleibt der Vermerk, und die Seite sagt es. Ein Aufruf arbeitet alle Vermerke ab, auch mehr als
// einen Stapel. Eine übrige Zeile hält die Datei auch in ungewohnter Schreibweise des Pfads.
func TestAttachCleanupRetryCompletes(t *testing.T) {
	e := newACEnv(t)
	var down atomic.Bool
	down.Store(true)
	nc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer nc.Close()
	t.Setenv("PDH_NEXTCLOUD_ENABLED", "true")
	t.Setenv("PDH_NEXTCLOUD_BASEURL", nc.URL)
	t.Setenv("PDH_NEXTCLOUD_USERNAME", "zz")
	t.Setenv("PDH_NEXTCLOUD_PASSWORD", "zz")
	post := func(v url.Values) string {
		w := httptest.NewRecorder()
		e.h.AttachCleanupWeb(w, sessionReq("POST", attachCleanupURL, e.admin, v))
		s, _ := url.QueryUnescape(w.Header().Get("Location"))
		return s
	}
	id := e.attach("ticket", "", "Kopie.txt", e.file("kopie.txt"))
	if l := post(url.Values{"id": {id}}); !strings.Contains(l, "Datei nicht: Kopie.txt") {
		t.Errorf("Nextcloud antwortet nicht: %s", l)
	}
	e.exec(`INSERT INTO attachment_cleanup_files (attachment_id, ref_type, ref_id, filename, filepath)
		SELECT gen_random_uuid(), 'ticket', gen_random_uuid(), 'viele.txt', $1 || '/viele-' || n || '.txt' FROM generate_series(1, $2::int) n`, e.dir, attachCleanupMax+20)
	shared := e.file("geteilt.txt")
	e.attach("ticket", e.ticket(), "geteilt.txt", e.dir+"/./x/../geteilt.txt")
	e.must(attachments.RemoveUnusedFile(e.ctx, e.pool, shared))
	if !e.there("geteilt.txt") {
		t.Error("geteilte Datei gelöscht")
	}
	down.Store(false)
	if l := post(url.Values{"retry": {"1"}}); !strings.Contains(l, "msg=") {
		t.Errorf("erneuter Versuch: %s", l)
	}
	if n := e.id(`SELECT count(*)::text FROM attachment_cleanup_files WHERE filepath LIKE $1 || '/%'`, e.dir); n != "0" {
		t.Errorf("%s Vermerke übrig", n)
	}
}
