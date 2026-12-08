package web

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/core/users"
	"pdh/pkg/appsettings"
)

// Schlusskorrektur 0.82.102 (B3): Nur-lesen-Sperre archivierter Vorgänge in der Oberfläche.
func TestArchiveLockUI(t *testing.T) {
	app := uiFile(t, "pdh-app.js")
	i := strings.Index(app, "Archivierter Vorgang (0.82.102")
	if i < 0 {
		t.Fatal("Sperrblock in pdh-app.js fehlt")
	}
	block := app[i:]
	if j := strings.Index(block, "})();"); j > 0 {
		block = block[:j]
	}
	// auch per fetch gezeichnete Listen (Ersatzteile) werden gesperrt
	for _, want := range []string{"MutationObserver", "window.pdhArchiveLock = lock", "[data-archive-keep]"} {
		if !strings.Contains(block, want) {
			t.Errorf("Sperrblock ohne %q", want)
		}
	}
	// Zurückbuchen einer Reservierung ist seit 0.82.106 gesperrt (record_material.go)
	if strings.Contains(uiFile(t, "pdh-reservation.js")+uiFile(t, "pdh-material.js"), "data-archive-keep") {
		t.Error("Zurückbuchen bleibt an archivierten Vorgängen bedienbar")
	}
	// Papierkorb (ohne Route) nicht an archivierten Tickets
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "ticket_detail.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `{{if not $.RecArchived}}<button class="btn" type="button" title="Löschen"`) {
		t.Error("Papierkorb erscheint auch an archivierten Tickets")
	}
}

// B4: Die Tage bis zum Archivieren der Stillstände stehen auch auf der Karte
// „Stillstandsgründe“ (/infrastructure, downtime.edit) – nicht nur in den
// Core-Einstellungen, die ein Inhaber von downtime.edit oft gar nicht sieht.
func TestDowntimeCatalogArchiveDays(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	w := archiveForm(h.DowntimeSettingsWeb, "/core/settings/downtime-web", "/core/settings/downtime-web",
		url.Values{"archive_days": {"21"}, "back": {"catalog"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/infrastructure#downtime-catalog" ||
		memSetting(h, appsettings.KeyArchiveDaysDowntime) != "21" {
		t.Errorf("Speichern von der Karte: %d %q %q", w.Code, w.Header().Get("Location"), memSetting(h, appsettings.KeyArchiveDaysDowntime))
	}
	// ein fremdes Rücksprungziel wird nie übernommen
	w = archiveForm(h.DowntimeSettingsWeb, "/core/settings/downtime-web", "/core/settings/downtime-web",
		url.Values{"archive_days": {"22"}, "back": {"https://example.invalid/"}})
	if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, "/core/settings?") {
		t.Errorf("fremdes Ziel: %q", loc)
	}
	tmpl := loadTestTemplates(t)
	render := func(edit, archive bool) string {
		var buf bytes.Buffer
		if err := bindLang(tmpl, "de").ExecuteTemplate(&buf, "downtime-catalog", map[string]any{
			"C": downtimeCatalogView{ArchiveDays: 21, Archive: archive}, "Edit": edit, "Admin": false, "Back": downtimeCatalogBack}); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	if s := render(true, true); !strings.Contains(s, `action="/core/settings/downtime-web"`) || !strings.Contains(s, `name="archive_days"`) ||
		!strings.Contains(s, `value="21"`) || !strings.Contains(s, `name="back" value="catalog"`) {
		t.Errorf("Feld fehlt auf der Karte: %s", s)
	}
	if s := render(false, false); strings.Contains(s, `name="archive_days"`) {
		t.Error("Feld ohne downtime.edit")
	}
	// downtime.edit nur in einer Abteilung: Gründe pflegen ja, firmenweite Archivfrist nein
	if s := render(true, false); strings.Contains(s, `name="archive_days"`) || !strings.Contains(s, "Neuer Grund") {
		t.Error("Archivfrist mit downtime.edit nur in einer Abteilung")
	}
}

// C1: Beim Weg „Erledigt lassen“ (Vorgabe) ist die Statusauswahl ausgeblendet und gesperrt –
// schon im Fenster vom Server, nicht erst nach dem Skript; das Skript zeigt sie nur bei
// „Wieder öffnen“.
func TestReopenDialogStatusHiddenForKeep(t *testing.T) {
	tmpl := loadTestTemplates(t)
	var buf bytes.Buffer
	if err := bindLang(tmpl, "de").ExecuteTemplate(&buf, "record-reopen", map[string]any{
		"ID": "x", "Action": "/records/ticket/x/reopen",
		"Statuses": []map[string]string{{"Value": "open", "Label": "Offen"}}}); err != nil {
		t.Fatal(err)
	}
	s := buf.String()
	if !strings.Contains(s, `data-reopen-status hidden`) || !strings.Contains(s, `<select name="status" disabled>`) {
		t.Errorf("Statusauswahl bei „Erledigt lassen“ sichtbar: %s", s)
	}
	app := uiFile(t, "pdh-app.js")
	if !strings.Contains(app, "statusBox.hidden = !on") {
		t.Error("pdh-app.js blendet die Statusauswahl nicht um")
	}
	if !strings.Contains(uiFile(t, "pdh.css"), ".rr-field[hidden]{display:none}") {
		t.Error("pdh.css: .rr-field[hidden] wird von display:grid überdeckt")
	}
}

// D4: Reiter „Vorgänge“ der Anlage und Karte „Stillstände“ in den Core-Einstellungen ohne
// feste deutsche Texte (über t, Übersetzungen prüft TestI18nCatalogsComplete).
func TestArchiveTextsTranslated(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	infra := read("infra_detail.gohtml")
	for _, want := range []string{`placeholder="{{t "Suche im Titel …"}}"`, `{{t "lädt …"}}</span>
      </div>
    </form>
    <div id="infra-records-results">`, `{{t "Vorgänge werden geladen …"}}`, `{{t "Alle Arten"}}`, `{{t "Unteranlagen einbeziehen"}}`} {
		if !strings.Contains(strings.ReplaceAll(infra, "\r\n", "\n"), want) {
			t.Errorf("infra_detail.gohtml ohne %q", want)
		}
	}
	core := read("core_settings.gohtml")
	for _, want := range []string{`{{t "Stillstände: automatisch archivieren"}}`, `{{t "Beendete Stillstände wandern`} {
		if !strings.Contains(core, want) {
			t.Errorf("core_settings.gohtml ohne %q", want)
		}
	}
}

// B5: Mit Abteilungsbeschränkung zählen die Chips „Erledigt“ und „Archiv“ genau das, was
// die Liste zeigt, und weder Liste noch Archiv-Baum zeigen Vorgänge fremder Abteilungen.
func TestArchiveChipsDeptScope(t *testing.T) {
	f := newChipFx(t)
	pool := f.h.db
	id := func(q string, args ...any) string {
		t.Helper()
		var s string
		if err := pool.QueryRow(f.ctx, q, args...).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	depA := id(`INSERT INTO departments (name) VALUES ('Chip A '||$1::text) RETURNING id::text`, f.sfx)
	depB := id(`INSERT INTO departments (name) VALUES ('Chip B '||$1::text) RETURNING id::text`, f.sfx)
	role := "chipa" + f.sfx
	if _, err := pool.Exec(f.ctx, `INSERT INTO roles (key, label, department_id) VALUES ($1, 'Chip A', $2::uuid)`, role, depA); err != nil {
		t.Fatal(err)
	}
	viewer := id(`INSERT INTO users (username, email, password_hash, first_name, last_name, phone, role)
		VALUES ('chipv'||$1::text, 'chipv'||$1::text||'@example.invalid', 'x', 'Vera', 'Sicht', '', $2) RETURNING id::text`, f.sfx, role)
	foreignInfra := id(`INSERT INTO infrastructure (name, type, department_id) VALUES ('Chip-Fremd '||$1::text, 'device', $2::uuid) RETURNING id::text`, f.sfx, depB)
	foreign := func(title, archived string) string {
		tid := id(`INSERT INTO tickets (title, priority, status, created_by, infrastructure_id, resolved_at, archived_at)
			VALUES ($1 || ' ' || $2::text, 'medium', 'resolved', $3::uuid, $4::uuid, now() - interval '1 day', `+archived+`) RETURNING id::text`,
			title, f.sfx, f.uid, foreignInfra)
		if _, err := pool.Exec(f.ctx, `INSERT INTO record_categories (module, record_id, category_id) VALUES ('ticket', $1::uuid, $2::uuid)`, tid, f.tag); err != nil {
			t.Fatal(err)
		}
		return tid
	}
	fDone, fArch := foreign("Fremd erledigt", "NULL"), foreign("Fremd archiviert", "now()")
	t.Cleanup(func() {
		c := context.Background()
		pool.Exec(c, `DELETE FROM record_categories WHERE record_id IN ($1::uuid, $2::uuid)`, fDone, fArch)
		pool.Exec(c, `DELETE FROM tickets WHERE id IN ($1::uuid, $2::uuid)`, fDone, fArch)
		pool.Exec(c, `DELETE FROM infrastructure WHERE id = $1::uuid`, foreignInfra)
		pool.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, viewer)
		pool.Exec(c, `DELETE FROM roles WHERE key = $1`, role)
		pool.Exec(c, `DELETE FROM departments WHERE id IN ($1::uuid, $2::uuid)`, depA, depB)
	})
	u := &users.User{ID: viewer, FirstName: "Vera", LastName: "Sicht", Role: users.Role(role), Active: true}
	req := func(chip string) *http.Request {
		r := f.req(chip)
		return r.WithContext(context.WithValue(r.Context(), "user", u))
	}
	k := workKinds["ticket"]
	// ohne Beschränkung sähe man die fremden: Gegenprobe, dass sie wirklich mitzählen würden
	if a := f.area("archive", false); a.Archive.Total != 2 {
		t.Fatalf("Gegenprobe ohne Abteilung: Archiv %d, erwartet 2", a.Archive.Total)
	}
	for _, nf := range []bool{false, true} {
		for chip, want := range map[string]string{"done": f.done, "archive": f.archived} {
			a := f.h.buildWorkAreaFrame(req(chip), k, "", nf)
			got := archiveRowIDs(a)
			if !got[want] || got[fDone] || got[fArch] || a.Archive.Total != 1 {
				t.Errorf("neuer Rahmen %v, %s: Liste %v (Summe %d) – erwartet nur %s", nf, chip, got, a.Archive.Total, want)
			}
			counts := map[string]int{}
			for _, c := range a.Chips {
				counts[c.Key] = c.Count
			}
			if counts[chip] != a.Archive.Total {
				t.Errorf("neuer Rahmen %v: Chip %s zählt %d, die Liste zeigt %d", nf, chip, counts[chip], a.Archive.Total)
			}
			if nf {
				b := BaseData{NewFrame: true}
				v := f.h.workTreeFor(req(chip), &b, k, workSel{}, workSel{}, &a)
				if findLeaf(v.Nodes, fDone) != nil || findLeaf(v.Nodes, fArch) != nil {
					t.Errorf("%s: Baum zeigt Vorgänge einer fremden Abteilung", chip)
				}
				if findLeaf(v.Nodes, want) == nil {
					t.Errorf("%s: eigener Vorgang fehlt im Baum", chip)
				}
			}
		}
	}
}

// Zusatzrunde 2: Ein Fehler der Sichtprüfung wird gemeldet, nicht als „nicht sichtbar“
// verschluckt – ArchivedWriteGuard antwortet dann 503 statt durchzulassen.
func TestRecordInScopeErrReportsDBError(t *testing.T) {
	h := &Handler{db: workTestPool(t)}
	s := &deptScope{UserID: "01900000-0000-7000-8000-000000000001", Departments: []string{"01900000-0000-7000-8000-000000000002"}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if ok, err := h.recordInScopeErr(ctx, s, "ticket", "01900000-0000-7000-8000-000000000003"); err == nil || ok {
		t.Errorf("Datenbankfehler nicht gemeldet: sichtbar=%v err=%v", ok, err)
	}
	if h.recordInScope(ctx, s, "ticket", "01900000-0000-7000-8000-000000000003") {
		t.Error("recordInScope: Fehler gilt als sichtbar")
	}
	// ohne Einschränkung keine Abfrage, kein Fehler
	if ok, err := h.recordInScopeErr(ctx, nil, "ticket", "x"); !ok || err != nil {
		t.Errorf("ohne Einschränkung: %v %v", ok, err)
	}
}
