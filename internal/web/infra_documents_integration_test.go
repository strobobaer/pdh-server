//go:build integration

package web

import (
	"context"
	"html"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// Dokumente der Anlage als Baum (0.82.134).

func (e *histEnv) getDocs(u *users.User, infra, query string) string {
	e.t.Helper()
	r := chi.NewRouter()
	r.Get("/infrastructure/{id}/documents", e.h.InfraDocsWeb)
	req := httptest.NewRequest("GET", "/infrastructure/"+infra+"/documents?"+query, nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", u))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 {
		e.t.Fatalf("%s: %d %s", query, w.Code, w.Body.String())
	}
	return w.Body.String()
}

// attach legt einen Anhang an; doc_kind leer = NULL, at als Zeitstempel.
func (e *histEnv) attach(refType, refID, name, mime, caption, docKind, at, by string) string {
	e.t.Helper()
	return e.row("attachments", `INSERT INTO attachments (id, ref_type, ref_id, filename, filepath, mimetype, size_bytes, caption, doc_kind, created_by, created_at)
		VALUES (pdh_uuid_v7(), $1, $2::uuid, $3::text, 'x/'||$3::text, $4, 2048, NULLIF($5,''), NULLIF($6,''), $7::uuid, $8::timestamptz) RETURNING id::text`,
		refType, refID, name, mime, caption, docKind, by, at)
}

func docsBefore(t *testing.T, body, a, b string) {
	t.Helper()
	ia, ib := strings.Index(body, a), strings.Index(body, b)
	if ia < 0 || ib < 0 || ia > ib {
		t.Errorf("%q muss vor %q stehen (%d, %d): %s", a, b, ia, ib, body)
	}
}

func TestInfraDocsTreeGroupingAndFilters(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Linie", "", "")
	child := e.infra("Presse", root, "")
	tk := e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('T-Doku', '', $1::uuid, $2::uuid) RETURNING id::text`, child, maker.ID)
	e.attach("infrastructure", root, "alt-protokoll.pdf", "application/pdf", "Wartungsprotokoll: alt", "protocol", "2026-01-05 10:00+01", maker.ID)
	e.attach("infrastructure", child, "neu-protokoll.pdf", "application/pdf", "Wartungsprotokoll: neu", "protocol", "2026-12-05 10:00+01", maker.ID)
	e.attach("infrastructure", child, "foto-presse.jpg", "image/jpeg", "", "", "2026-06-01 10:00+01", maker.ID)
	e.attach("infrastructure", root, "datenblatt.pdf", "application/pdf", "", "datasheet", "2026-02-01 10:00+01", maker.ID)
	e.attach("ticket", tk, "ticket-skizze.png", "image/png", "", "", "2026-07-01 10:00+01", maker.ID)
	e.attach("ticket", tk, "ticket-notiz.docx", "application/msword", "", "", "2026-08-01 10:00+01", maker.ID)
	u := e.recordsViewer("Alex", "tickets.view")

	body := e.getDocs(u, root, "")
	for _, want := range []string{"alt-protokoll.pdf", "neu-protokoll.pdf", "foto-presse.jpg", "datenblatt.pdf", "ticket-skizze.png", "ticket-notiz.docx", " › Presse", "T-Doku", `href="/tickets/`, `href="/uploads/x/neu-protokoll.pdf"`} {
		if !strings.Contains(body, html.EscapeString(want)) && !strings.Contains(body, want) {
			t.Errorf("%q fehlt: %s", want, body)
		}
	}
	// Reihenfolge der Arten: Protokolle, Fotos, Datenblätter, Sonstige
	docsBefore(t, body, "neu-protokoll.pdf", "foto-presse.jpg")
	docsBefore(t, body, "foto-presse.jpg", "datenblatt.pdf")
	docsBefore(t, body, "datenblatt.pdf", "ticket-notiz.docx")
	// in der Art neueste zuerst, Anlage mit der neuesten Datei zuerst
	docsBefore(t, body, "neu-protokoll.pdf", "alt-protokoll.pdf")
	docsBefore(t, body, "ticket-skizze.png", "foto-presse.jpg") // Ticket-Bild (Juli) vor Foto der Anlage (Juni)
}

func TestInfraDocsOrderAndFilters(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Linie", "", "")
	child := e.infra("Presse", root, "")
	e.attach("infrastructure", root, "p-alt.pdf", "application/pdf", "", "protocol", "2026-01-05 10:00+01", maker.ID)
	e.attach("infrastructure", child, "p-neu.pdf", "application/pdf", "", "protocol", "2026-12-05 10:00+01", maker.ID)
	e.attach("infrastructure", child, "bild.jpg", "image/jpeg", "", "", "2026-06-01 10:00+01", maker.ID)
	u := e.recordsViewer("Alex", "tickets.view")

	docsBefore(t, e.getDocs(u, root, "kind=protocol"), "p-neu.pdf", "p-alt.pdf")
	docsBefore(t, e.getDocs(u, root, "kind=protocol&order=old"), "p-alt.pdf", "p-neu.pdf")
	if b := e.getDocs(u, root, "kind=photo"); !strings.Contains(b, "bild.jpg") || strings.Contains(b, "p-neu.pdf") {
		t.Errorf("Art Foto: %s", b)
	}
	if b := e.getDocs(u, root, "from=2026-06-01&to=2026-06-30"); !strings.Contains(b, "bild.jpg") || strings.Contains(b, "p-neu.pdf") || strings.Contains(b, "p-alt.pdf") {
		t.Errorf("Zeitraum Juni: %s", b)
	}
	if b := e.getDocs(u, root, "q=p-neu"); !strings.Contains(b, "p-neu.pdf") || strings.Contains(b, "p-alt.pdf") || strings.Contains(b, "bild.jpg") {
		t.Errorf("Suche: %s", b)
	}
	if b := e.getDocs(u, root, "q=gibtsnicht"); !strings.Contains(b, "Keine Dokumente") {
		t.Errorf("leer: %s", b)
	}
	// ab der Unteranlage nur deren Teilbaum
	if b := e.getDocs(u, child, ""); !strings.Contains(b, "p-neu.pdf") || strings.Contains(b, "p-alt.pdf") {
		t.Errorf("Teilbaum: %s", b)
	}
}

func TestInfraDocsDeptScopeAndRecordRights(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	a, b := e.dept("A"), e.dept("B")
	root := e.infra("Wurzel", "", "")
	inA := e.infra("Halle A", root, a)
	inB := e.infra("Halle B", root, b)
	tA := e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('T-in-A', '', $1::uuid, $2::uuid) RETURNING id::text`, inA, maker.ID)
	tB := e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('T-in-B', '', $1::uuid, $2::uuid) RETURNING id::text`, inB, maker.ID)
	e.attach("infrastructure", inA, "a-datei.pdf", "application/pdf", "", "", "2026-03-01 10:00+01", maker.ID)
	e.attach("infrastructure", inB, "b-datei.pdf", "application/pdf", "", "", "2026-03-01 10:00+01", maker.ID)
	e.attach("ticket", tA, "a-ticket.pdf", "application/pdf", "", "", "2026-03-02 10:00+01", maker.ID)
	e.attach("ticket", tB, "b-ticket.pdf", "application/pdf", "", "", "2026-03-02 10:00+01", maker.ID)
	role := "scopedd" + e.sfx
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'Nur A', $2::uuid)`, role, a)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	scoped := e.user("Sven", "Scoped")
	scoped.Role = users.Role(role)
	e.grant(scoped, "infrastructure.view", "")
	e.grant(scoped, "tickets.view", "")
	body := e.getDocs(scoped, root, "")
	if !strings.Contains(body, "a-datei.pdf") || !strings.Contains(body, "a-ticket.pdf") || strings.Contains(body, "b-datei.pdf") || strings.Contains(body, "b-ticket.pdf") {
		t.Errorf("nur Abteilung A erwartet: %s", body)
	}
	all := e.recordsViewer("Alex", "tickets.view")
	if body := e.getDocs(all, root, ""); !strings.Contains(body, "b-datei.pdf") || !strings.Contains(body, "b-ticket.pdf") {
		t.Errorf("Sicht überall: %s", body)
	}
	// ohne Ansichtsrecht der Art bleibt der Vorgangs-Anhang weg, die Datei der Anlage nicht
	noTickets := e.recordsViewer("Nora")
	if body := e.getDocs(noTickets, root, ""); strings.Contains(body, "a-ticket.pdf") || !strings.Contains(body, "a-datei.pdf") {
		t.Errorf("Vorgang ohne Ansichtsrecht: %s", body)
	}
}

func TestInfraDocsMoreByMark(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Wurzel", "", "")
	e.exec(`INSERT INTO attachments (id, ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by, created_at)
		SELECT pdh_uuid_v7(), 'infrastructure', $1::uuid, 'f' || lpad(i::text, 3, '0') || '.jpg', 'x/f' || i, 'image/jpeg', 10, $2::uuid, '2026-01-01'::timestamptz + i * interval '1 minute'
		  FROM generate_series(1, 205) i`, root, maker.ID)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM attachments WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid`, root)
	})
	u := e.recordsViewer("Alex")
	first := e.getDocs(u, root, "")
	if n := strings.Count(first, ".jpg"); n != infraDocsLimit {
		t.Errorf("erste Seite: %d Dateien statt %d", n, infraDocsLimit)
	}
	if !strings.Contains(first, "f205.jpg") || strings.Contains(first, "f005.jpg") || !strings.Contains(first, "Weitere laden") {
		t.Errorf("neueste zuerst und Knopf erwartet")
	}
	m := regexp.MustCompile(`hx-get="([^"]*after=[^"]*)"`).FindStringSubmatch(first)
	if m == nil {
		t.Fatalf("Verweis „Weitere laden“ fehlt: %s", first)
	}
	next := html.UnescapeString(m[1])
	q := next[strings.Index(next, "?")+1:]
	more := e.getDocs(u, root, q)
	if n := strings.Count(more, ".jpg"); n != 5 {
		t.Errorf("zweite Seite: %d Dateien statt 5: %s", n, more)
	}
	if !strings.Contains(more, "f005.jpg") || strings.Contains(more, "f006.jpg") || strings.Contains(more, "Weitere laden") {
		t.Errorf("Rest ohne Doppelte und ohne weiteren Knopf erwartet: %s", more)
	}
	if strings.Contains(more, "f205.jpg") {
		t.Error("Datei der ersten Seite noch einmal")
	}
}

// Keine Dublettenerkennung: zwei verschiedene Protokolle mit gleichem Namen und gleicher Größe
// bleiben beide sichtbar; die Suche findet auch die Beschriftung.
func TestInfraDocsNoDedupeAndCaptionSearch(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Wurzel", "", "")
	mt := e.row("maintenance_tasks", `INSERT INTO maintenance_tasks (title, type, infrastructure_id, priority, status, due_date, created_by)
		VALUES ('Ölwechsel', 'inspection', $1::uuid, 'medium', 'done', CURRENT_DATE, $2::uuid) RETURNING id::text`, root, maker.ID)
	e.attach("maintenance_task", mt, "protokoll-gleich.pdf", "application/pdf", "Wartungsprotokoll: Ölwechsel", "protocol", "2026-05-01 10:00+01", maker.ID)
	e.attach("infrastructure", root, "protokoll-gleich.pdf", "application/pdf", "Wartungsprotokoll: Schmierung", "protocol", "2026-05-01 10:00+01", maker.ID)
	e.attach("maintenance_task", mt, "nur-am-auftrag.pdf", "application/pdf", "", "", "2026-05-02 10:00+01", maker.ID)
	u := e.recordsViewer("Alex", "maintenance.view")
	body := e.getDocs(u, root, "")
	if n := strings.Count(body, `href="/uploads/x/protokoll-gleich.pdf"`); n != 2 {
		t.Errorf("beide Protokolle erwartet, %d gesehen: %s", n, body)
	}
	if !strings.Contains(body, "nur-am-auftrag.pdf") || !strings.Contains(body, "Ölwechsel") || !strings.Contains(body, `href="/maintenance/tasks/`) {
		t.Errorf("Anhang am Auftrag mit Herkunft erwartet: %s", body)
	}
	for q, want := range map[string]string{"Schmierung": "Wartungsprotokoll: Schmierung", "Ölwechsel": "protokoll-gleich.pdf"} {
		b := e.getDocs(u, root, "q="+q)
		if n := strings.Count(b, `href="/uploads/x/protokoll-gleich.pdf"`); n != 1 || strings.Contains(b, "nur-am-auftrag.pdf") {
			t.Errorf("Suche %q: %d Treffer: %s", q, n, b)
		}
		_ = want
	}
}

// Die Anlagen-Kopie nennt ihren Auftrag (protocol_task_id): Auftrags-Kopie ausgeblendet, Herkunft
// Wartung mit Link. Ohne Verknüpfung (oder ohne Anlagen-Kopie) erscheint jede Kopie einzeln.
func TestInfraDocsProtocolLinkedPair(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Wurzel", "", "")
	task := func(title string) string {
		return e.row("maintenance_tasks", `INSERT INTO maintenance_tasks (title, type, infrastructure_id, priority, status, due_date, created_by)
			VALUES ($1, 'inspection', $2::uuid, 'medium', 'done', CURRENT_DATE, $3::uuid) RETURNING id::text`, title, root, maker.ID)
	}
	prot := func(ref, id, name, at string) string {
		return e.attach(ref, id, name, "application/pdf", "Wartungsprotokoll: X", "protocol", at, maker.ID)
	}
	link := func(att, taskID string) {
		e.exec(`UPDATE attachments SET protocol_task_id = $2::uuid WHERE id = $1::uuid`, att, taskID)
	}
	u := e.recordsViewer("Alex", "maintenance.view")
	count := func(body, name string) int { return strings.Count(body, `href="/uploads/x/`+name+`"`) }

	t1 := task("Ölwechsel")
	prot("maintenance_task", t1, "paar.pdf", "2026-05-01 10:00:00+00")
	inf := prot("infrastructure", root, "paar.pdf", "2026-05-01 10:00:30+00")
	link(inf, t1)
	body := e.getDocs(u, root, "")
	if n := count(body, "paar.pdf"); n != 1 {
		t.Fatalf("Paar: %d Einträge statt 1: %s", n, body)
	}
	if !strings.Contains(body, "Ölwechsel") || !strings.Contains(body, `href="/maintenance/tasks/`+t1) {
		t.Errorf("Herkunft Wartung mit Verweis erwartet: %s", body)
	}
	// ohne Ansichtsrecht für Wartung: nur die Anlagen-Kopie, ohne Herkunft
	if b := e.getDocs(e.recordsViewer("Nora"), root, ""); count(b, "paar.pdf") != 1 || strings.Contains(b, "Ölwechsel") {
		t.Errorf("ohne Wartungsrecht nur Anlage: %s", b)
	}
	// Anlagen-Kopie gelöscht: die Auftrags-Kopie erscheint
	e.exec(`DELETE FROM attachments WHERE id = $1::uuid`, inf)
	if b := e.getDocs(u, root, ""); count(b, "paar.pdf") != 1 || !strings.Contains(b, "Ölwechsel") {
		t.Errorf("Auftrags-Kopie erwartet: %s", b)
	}
	// Altbestand ohne Verknüpfung: beide Kopien einzeln
	prot("maintenance_task", t1, "alt.pdf", "2026-05-02 10:00:00+00")
	prot("infrastructure", root, "alt.pdf", "2026-05-02 10:00:00+00")
	if b := e.getDocs(u, root, ""); count(b, "alt.pdf") != 2 {
		t.Errorf("ohne Verknüpfung zwei Einträge: %s", b)
	}
	// weitere gleichnamige Auftrags-Kopie mit anderer Größe: bleibt sichtbar (Codex r3)
	t2 := task("Inspektion")
	prot("maintenance_task", t2, "doppelt.pdf", "2026-05-04 10:00:00+00")
	link(prot("infrastructure", root, "doppelt.pdf", "2026-05-04 10:00:05+00"), t2)
	other := prot("maintenance_task", t2, "doppelt.pdf", "2026-05-04 11:00:00+00")
	e.exec(`UPDATE attachments SET size_bytes = 4096 WHERE id = $1::uuid`, other)
	if b := e.getDocs(u, root, ""); count(b, "doppelt.pdf") != 2 {
		t.Errorf("Anlagen-Kopie und abweichende Auftrags-Kopie erwartet: %s", b)
	}
	// zwei Protokolle derselben Person und Anlage, gleicher Name und Größe, gleiche Minute, beide verknüpft
	a, b := task("Auftrag A"), task("Auftrag B")
	prot("maintenance_task", a, "gleich.pdf", "2026-05-03 10:00:00+00")
	prot("maintenance_task", b, "gleich.pdf", "2026-05-03 10:00:10+00")
	link(prot("infrastructure", root, "gleich.pdf", "2026-05-03 10:00:01+00"), a)
	link(prot("infrastructure", root, "gleich.pdf", "2026-05-03 10:00:11+00"), b)
	body = e.getDocs(u, root, "")
	if n := count(body, "gleich.pdf"); n != 2 {
		t.Fatalf("zwei Einträge erwartet, %d: %s", n, body)
	}
	if !strings.Contains(body, `href="/maintenance/tasks/`+a) || !strings.Contains(body, `href="/maintenance/tasks/`+b) {
		t.Errorf("je Eintrag der richtige Auftrag: %s", body)
	}
	// Auftrag gelöscht: Verknüpfung fällt weg (SET NULL), die Anlagen-Kopie bleibt
	e.exec(`DELETE FROM attachments WHERE ref_type = 'maintenance_task' AND ref_id = $1::uuid`, b)
	e.exec(`DELETE FROM maintenance_tasks WHERE id = $1::uuid`, b)
	if n := e.id(`SELECT count(*)::text FROM attachments WHERE protocol_task_id IS NULL AND filename = 'gleich.pdf' AND ref_type = 'infrastructure' AND ref_id = $1::uuid`, root); n != "1" {
		t.Errorf("Verknüpfung nach Löschen des Auftrags: %s", n)
	}
}

// Nachtrag der Verknüpfung in Migration 268: nur bei eindeutigem Paar.
func TestMigration268LinksOnlyUnambiguousPairs(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Wurzel", "", "")
	other := e.infra("Andere", "", "")
	task := func(infra string) string {
		return e.row("maintenance_tasks", `INSERT INTO maintenance_tasks (title, type, infrastructure_id, priority, status, due_date, created_by)
			VALUES ('M', 'inspection', $1::uuid, 'medium', 'done', CURRENT_DATE, $2::uuid) RETURNING id::text`, infra, maker.ID)
	}
	mk := func(ref, id, name string) string {
		return e.attach(ref, id, name, "application/pdf", "Wartungsprotokoll: X", "protocol", "2026-05-01 10:00:00+00", maker.ID)
	}
	linked := func(id string) string {
		return e.id(`SELECT COALESCE(protocol_task_id::text, '-') FROM attachments WHERE id = $1::uuid`, id)
	}
	// eindeutig
	tu := task(root)
	mk("maintenance_task", tu, "Wartungsprotokoll eindeutig.pdf")
	iu := mk("infrastructure", root, "Wartungsprotokoll eindeutig.pdf")
	// mehrdeutig: zwei Aufträge, zwei Anlagen-Kopien gleicher Merkmale
	t1, t2 := task(root), task(root)
	mk("maintenance_task", t1, "Wartungsprotokoll mehrdeutig.pdf")
	mk("maintenance_task", t2, "Wartungsprotokoll mehrdeutig.pdf")
	i1 := mk("infrastructure", root, "Wartungsprotokoll mehrdeutig.pdf")
	i2 := mk("infrastructure", root, "Wartungsprotokoll mehrdeutig.pdf")
	// Anlage des Auftrags ist eine andere: kein Paar
	to := task(other)
	mk("maintenance_task", to, "Wartungsprotokoll fremde-anlage.pdf")
	ia := mk("infrastructure", root, "Wartungsprotokoll fremde-anlage.pdf")
	b, err := os.ReadFile(filepath.Join("..", "..", "migrations", "268_attachment_protocol_kind.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	e.exec(string(b))
	if linked(iu) != tu {
		t.Errorf("eindeutiges Paar nicht verknüpft: %s", linked(iu))
	}
	if linked(i1) != "-" || linked(i2) != "-" || linked(ia) != "-" {
		t.Errorf("mehrdeutig bzw. fremde Anlage muss leer bleiben: %s %s %s", linked(i1), linked(i2), linked(ia))
	}
}
// Zeitraum nach Ortstag: eine Datei um 00:30 Ortszeit gehört zu ihrem Tag, nicht zum Vortag.
func TestInfraDocsDateFilterLocalDay(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Wurzel", "", "")
	at := time.Date(2026, 6, 15, 0, 30, 0, 0, time.Local).Format(time.RFC3339)
	late := time.Date(2026, 6, 15, 23, 45, 0, 0, time.Local).Format(time.RFC3339)
	e.attach("infrastructure", root, "nachts.pdf", "application/pdf", "", "", at, maker.ID)
	e.attach("infrastructure", root, "spaet.pdf", "application/pdf", "", "", late, maker.ID)
	u := e.recordsViewer("Alex")
	b := e.getDocs(u, root, "from=2026-06-15&to=2026-06-15")
	if !strings.Contains(b, "nachts.pdf") || !strings.Contains(b, "spaet.pdf") {
		t.Errorf("beide am 15.06. erwartet: %s", b)
	}
	for _, q := range []string{"from=2026-06-16", "to=2026-06-14", "from=2026-06-14&to=2026-06-14"} {
		if b := e.getDocs(u, root, q); strings.Contains(b, "nachts.pdf") || strings.Contains(b, "spaet.pdf") {
			t.Errorf("%s: nichts erwartet: %s", q, b)
		}
	}
	if b := e.getDocs(u, root, "from=2026-06-14&to=2026-06-15"); !strings.Contains(b, "nachts.pdf") {
		t.Errorf("14.–15.06.: %s", b)
	}
}

// „Weitere laden“: Gruppen tragen ihre Anlage, das Skript führt gleiche Gruppen zusammen; die
// Liste lädt nach dem Hochladen neu.
func TestInfraDocsMergeAndReloadWiring(t *testing.T) {
	read := func(p ...string) string {
		b, err := os.ReadFile(filepath.Join(p...))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	tpl := read("..", "..", "web", "templates", "widgets", "infra_documents.gohtml")
	js := read("..", "..", "web", "static", "ui", "pdh-attachments.js")
	detail := read("..", "..", "web", "templates", "infra_detail.gohtml")
	if !strings.Contains(tpl, `data-infra="{{$g.InfraID}}"`) || !strings.Contains(tpl, "idoc-n") ||
		!strings.Contains(js, "pdhMergeDocGroups") || !strings.Contains(js, "data-infra") {
		t.Error("Zusammenführen der Gruppen fehlt")
	}
	if strings.Count(js, "pdh:attachments-changed") != 2 || !strings.Contains(detail, "pdh:attachments-changed from:body") {
		t.Error("Neuladen der Dokumentenliste nach dem Hochladen/Löschen fehlt")
	}
	// zwei Schritte liefern dieselbe Anlage: je Schritt eine Gruppe mit gleicher Anlagenkennung
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Wurzel", "", "")
	e.exec(`INSERT INTO attachments (id, ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by, created_at)
		SELECT pdh_uuid_v7(), 'infrastructure', $1::uuid, 'g' || i || '.jpg', 'x/g' || i, 'image/jpeg', 10, $2::uuid, '2026-01-01'::timestamptz + i * interval '1 minute'
		  FROM generate_series(1, 201) i`, root, maker.ID)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM attachments WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid`, root)
	})
	u := e.recordsViewer("Alex")
	first := e.getDocs(u, root, "")
	m := regexp.MustCompile(`hx-get="([^"]*after=[^"]*)"`).FindStringSubmatch(first)
	if m == nil {
		t.Fatal("Verweis fehlt")
	}
	next := html.UnescapeString(m[1])
	more := e.getDocs(u, root, next[strings.Index(next, "?")+1:])
	want := `data-infra="` + root + `"`
	if !strings.Contains(first, want) || !strings.Contains(more, want) {
		t.Error("beide Schritte nennen die Anlage in der Gruppe")
	}
}

func TestMigration268MarksProtocols(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Wurzel", "", "")
	mt := e.row("maintenance_tasks", `INSERT INTO maintenance_tasks (title, type, infrastructure_id, priority, status, due_date, created_by)
		VALUES ('M', 'inspection', $1::uuid, 'medium', 'done', CURRENT_DATE, $2::uuid) RETURNING id::text`, root, maker.ID)
	old := e.attach("infrastructure", root, "Wartungsprotokoll 2026-05-01 X.pdf", "application/pdf", "Wartungsprotokoll: X", "", "2026-05-01 10:00+01", maker.ID)
	oldTask := e.attach("maintenance_task", mt, "Wartungsprotokoll 2026-05-01 X.pdf", "application/pdf", "Wartungsprotokoll: X", "", "2026-05-01 10:00+01", maker.ID)
	other := e.attach("infrastructure", root, "q.pdf", "application/pdf", "Etwas anderes", "", "2026-05-01 10:00+01", maker.ID)
	foreign := e.attach("infrastructure", root, "fremd.pdf", "application/pdf", "Wartungsprotokoll: fremd", "", "2026-05-01 10:00+01", maker.ID)
	wrongRef := e.attach("ticket", e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('T', '', $1::uuid, $2::uuid) RETURNING id::text`, root, maker.ID),
		"Wartungsprotokoll 2026-05-01 Y.pdf", "application/pdf", "Wartungsprotokoll: Y", "", "2026-05-01 10:00+01", maker.ID)
	manual := e.attach("infrastructure", root, "Wartungsprotokoll m.pdf", "application/pdf", "Wartungsprotokoll: Handbuch", "manual", "2026-05-01 10:00+01", maker.ID)
	b, err := os.ReadFile(filepath.Join("..", "..", "migrations", "268_attachment_protocol_kind.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	e.exec(string(b))
	kind := func(id string) string {
		return e.id(`SELECT COALESCE(doc_kind,'-') FROM attachments WHERE id = $1::uuid`, id)
	}
	if kind(old) != "protocol" || kind(oldTask) != "protocol" || kind(manual) != "manual" {
		t.Errorf("Nachtrag: %s %s %s", kind(old), kind(oldTask), kind(manual))
	}
	if kind(other) != "-" || kind(foreign) != "-" || kind(wrongRef) != "-" {
		t.Errorf("nicht anfassen: %s %s %s", kind(other), kind(foreign), kind(wrongRef))
	}
}
// Neue Wartungsprotokolle bekommen die Art „protocol“ (maintenance_protocol.go).
func TestMaintenanceProtocolInsertSetsKind(t *testing.T) {
	b, err := os.ReadFile("maintenance_protocol.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "created_by, doc_kind, protocol_task_id)") || !strings.Contains(string(b), "'protocol', NULLIF($8,'')::uuid)") ||
		linkTask("infrastructure", "T") != "T" || linkTask("maintenance_task", "T") != "" {
		t.Error("das Wartungsprotokoll muss doc_kind = 'protocol' setzen")
	}
}
