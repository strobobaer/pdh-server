//go:build integration

// Export nach Word und Excel (?datei=…): dieselben Rechte wie das PDF, gespeicherter Stand bei Festgeschriebenem, Dateien
// wieder eingelesen.
package web

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/xuri/excelize/v2"

	"pdh/internal/core/users"
	"pdh/internal/modules/document"
	"pdh/internal/modules/inventory"
	"pdh/internal/modules/protocol"
)

// docxText: alle XML-Teile einer Word-Datei nach Namen.
func docxText(t *testing.T, rec *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Disposition"), ".docx") {
		t.Fatalf("Word: HTTP %d %s %.200s", rec.Code, rec.Header().Get("Content-Disposition"), rec.Body.String())
	}
	b := rec.Body.Bytes()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range z.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(data)
	}
	return out
}

// xlsxText: alle Zellen aller Blätter, Zeile für Zeile.
func xlsxText(t *testing.T, rec *httptest.ResponseRecorder) (string, *excelize.File) {
	t.Helper()
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Disposition"), ".xlsx") {
		t.Fatalf("Excel: HTTP %d %s %.200s", rec.Code, rec.Header().Get("Content-Disposition"), rec.Body.String())
	}
	f, err := excelize.OpenReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	var sb strings.Builder
	for _, sheet := range f.GetSheetList() {
		rows, err := f.GetRows(sheet)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			sb.WriteString(strings.Join(r, "|") + "\n")
		}
	}
	return sb.String(), f
}

func TestOfficeExportProtocolIntegration(t *testing.T) {
	e := newProtoEnv(t)
	e.must(document.EnsureLetterheadDocuments(e.ctx, e.h.docStore(), time.Now().AddDate(0, 0, -2)))
	admin := e.person("xexp", "", protoAllPerms...)
	stranger := e.person("xfremd", "")
	e.warm()
	e.setting(settingProtoAutoMaint, "1")
	p, _ := e.released(admin)
	taskID, _ := e.task(admin)
	e.h.saveMaintenanceProtocol(e.ctx, taskID, admin)
	draft := e.protocols(taskID)[0]

	router := chi.NewRouter()
	router.Get("/protocols/{id}/pdf", e.h.ProtocolPDF)
	get := func(uid, id, q string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, e.req(uid, "GET", "/protocols/"+id+"/pdf"+q, nil))
		return rec
	}
	for _, q := range []string{"", "?datei=word", "?datei=excel"} {
		if c := get(stranger, p.ID, q).Code; c != http.StatusNotFound {
			t.Errorf("fremd %q: HTTP %d", q, c)
		}
	}
	if c := get(admin, p.ID, "?datei=csv").Code; c != http.StatusBadRequest {
		t.Errorf("unbekanntes Format: HTTP %d", c)
	}
	parts := docxText(t, get(admin, p.ID, "?datei=word"))
	all := parts["word/header1.xml"] + parts["word/document.xml"] + parts["word/footer1.xml"]
	if !strings.Contains(parts["word/document.xml"], "<w:tbl>") || !strings.Contains(all, "Freigegeben von") {
		t.Errorf("Word ohne Inhalt oder Freigabe: %.300s", parts["word/footer1.xml"])
	}
	if !strings.Contains(all, p.Number) || strings.Contains(all, "ENTWURF") {
		t.Errorf("Nummer fehlt oder Entwurfsvermerk am freigegebenen Protokoll")
	}
	text, _ := xlsxText(t, get(admin, p.ID, "?datei=excel"))
	if !strings.Contains(text, p.Number) {
		t.Errorf("Excel ohne Nummer: %.400s", text)
	}
	if d := docxText(t, get(admin, draft.ID, "?datei=word")); !strings.Contains(d["word/header1.xml"], "ENTWURF") {
		t.Error("Entwurf ohne Vermerk")
	}

	// Neuer Firmenkopf: der Entwurf folgt, das freigegebene Protokoll behält den Stand der Freigabe.
	before := docxText(t, get(admin, p.ID, "?datei=word"))["word/header1.xml"]
	marker := "Kopfmarke" + e.sfx
	doc := releaseExportLetterhead(e.atEnv, e.h, admin, marker)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE documents d SET current_revision_id = v.id FROM document_revisions v
			WHERE d.id = $1::uuid AND v.document_id = d.id AND v.rev = 1`, doc)
	})
	if d := docxText(t, get(admin, draft.ID, "?datei=word")); !strings.Contains(d["word/header1.xml"], marker) {
		t.Error("Entwurf ohne den neuen Firmenkopf")
	}
	if after := docxText(t, get(admin, p.ID, "?datei=word"))["word/header1.xml"]; strings.Contains(after, marker) || after != before {
		t.Error("freigegebenes Protokoll trägt den später freigegebenen Firmenkopf")
	}
}

// releaseExportLetterhead gibt einen Firmenkopf (hoch) mit dem Text marker frei und liefert die Kennung des Dokuments.
func releaseExportLetterhead(e *atEnv, h *Handler, uid, marker string) string {
	e.t.Helper()
	fd := &fdEnv{ffEnv: &ffEnv{atEnv: e, h: h, adm: uid}}
	return releaseLetterhead(fd, marker).ID
}

func TestOfficeExportFormIntegration(t *testing.T) {
	e := newFDEnv(t)
	e.must(document.EnsureLetterheadDocuments(e.ctx, e.h.docStore(), time.Now().AddDate(0, 0, -2)))
	e.rt.Get("/forms/instances/{id}/pdf", e.h.FormInstPDFFile)
	iid := e.submit(e.user)
	for _, uid := range []string{e.user, e.other, e.outsider, e.viewonly, e.adm} {
		want := e.do(uid, http.MethodGet, "/forms/instances/"+iid+"/pdf", nil, "").Code
		for _, q := range []string{"word", "excel"} {
			if got := e.do(uid, http.MethodGet, "/forms/instances/"+iid+"/pdf?datei="+q, nil, "").Code; got != want {
				t.Errorf("%s: PDF %d, %s %d", uid, want, q, got)
			}
		}
	}
	parts := docxText(t, e.do(e.user, http.MethodGet, "/forms/instances/"+iid+"/pdf?datei=word", nil, ""))
	for _, w := range []string{"Anna", "☒ Ja", "☐ Nein", "Unterschrift *", "<w:drawing>"} {
		if !strings.Contains(parts["word/document.xml"], w) {
			t.Errorf("Word-Formular: %q fehlt", w)
		}
	}
	text, f := xlsxText(t, e.do(e.user, http.MethodGet, "/forms/instances/"+iid+"/pdf?datei=excel", nil, ""))
	if strings.Contains(text, "STORNIERT") || strings.Contains(parts["word/header1.xml"]+parts["word/document.xml"], "STORNIERT") {
		t.Error("Storno-Vermerk ohne Storno")
	}
	// Storniert: deutlicher Vermerk mit Datum in Kopf und Inhalt.
	e.exec(`UPDATE form_instances SET state = 'void', void_reason = 'Irrtum', void_by = created_by, void_name = 'n', void_at = now() WHERE id = $1::uuid`, iid)
	note := "STORNIERT am " + time.Now().Format("02.01.2006")
	void := docxText(t, e.do(e.user, http.MethodGet, "/forms/instances/"+iid+"/pdf?datei=word", nil, ""))
	for _, part := range []string{"word/header1.xml", "word/document.xml"} {
		if !strings.Contains(void[part], note) {
			t.Errorf("%s ohne %q", part, note)
		}
	}
	voidText, vf := xlsxText(t, e.do(e.user, http.MethodGet, "/forms/instances/"+iid+"/pdf?datei=excel", nil, ""))
	if hf, err := vf.GetHeaderFooter(vf.GetSheetList()[0]); err != nil || !strings.Contains(hf.OddHeader, note) || !strings.Contains(voidText, note) {
		t.Errorf("Excel ohne Storno-Vermerk: %v %q", err, voidText)
	}
	if !strings.Contains(text, "Name *|Anna") {
		t.Errorf("Excel-Formular: %q", text)
	}
	if pics, err := f.GetPictureCells(f.GetSheetList()[0]); err != nil || len(pics) == 0 {
		t.Errorf("Unterschrift fehlt in Excel: %v %v", pics, err)
	}
}

func TestOfficeExportScheinIntegration(t *testing.T) {
	b := newBMEnv(t)
	issue := b.h.BMBookWeb(inventory.BMIssue)
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", issue, b.issueForm(b.pointA, b.partRet, "3"))); er != "" {
		t.Fatalf("Ausgabe: %s", er)
	}
	var rid string
	b.e.must(b.e.pool.QueryRow(b.e.ctx, `SELECT id::text FROM bm_issues WHERE person_id = $1::uuid AND part_id = $2::uuid`, b.person, b.partRet).Scan(&rid))
	b.e.exec(`UPDATE spare_parts SET name = '=1+1' WHERE id = $1::uuid`, b.partRet)
	get := func(uid, q string) *httptest.ResponseRecorder {
		return b.formGet(uid, "/forms/ausgabeschein/bm/"+rid+q, b.h.FormBMIssueWeb, map[string]string{"id": rid})
	}
	nobm := b.e.user("bmxno", b.role, false)
	b.e.grant(nobm, "forms.print", b.deptA, true)
	b.e.warm()
	for _, q := range []string{"?datei=word", "?datei=excel"} {
		if c := get(b.issuer, q).Code; c != http.StatusForbidden {
			t.Errorf("ohne forms.print %s: HTTP %d", q, c)
		}
		if c := get(nobm, q).Code; c != http.StatusNotFound {
			t.Errorf("ohne Ausgaberecht %s: HTTP %d", q, c)
		}
	}
	b.e.grant(b.issuer, "forms.print", b.deptA, true)
	b.e.warm()
	parts := docxText(t, get(b.issuer, "?datei=word"))
	if !strings.Contains(parts["word/document.xml"], "=1+1") {
		t.Error("Position fehlt in Word")
	}
	_, f := xlsxText(t, get(b.issuer, "?datei=excel"))
	sheet := f.GetSheetList()[0]
	rows, err := f.GetRows(sheet)
	b.e.must(err)
	var name, qty bool
	for r, row := range rows {
		for c, v := range row {
			at, _ := excelize.CoordinatesToCellName(c+1, r+1)
			kind, _ := f.GetCellType(sheet, at)
			switch v {
			case "=1+1":
				formula, _ := f.GetCellFormula(sheet, at)
				name = kind == excelize.CellTypeSharedString && formula == ""
			case "3 Stk":
				qty = kind != excelize.CellTypeSharedString
			}
		}
	}
	if !name || !qty {
		t.Errorf("Teil als Text %v, Menge als Zahl %v: %v", name, qty, rows)
	}
}

func TestOfficeExportShiftPlanIntegration(t *testing.T) {
	e := newATEnv(t)
	dA, dB := e.dept("XsA"), e.dept("XsB")
	role := "xsp" + e.sfx
	e.exec(`INSERT INTO roles (key, label, level) VALUES ($1, $1, 10)`, role)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	viewer := e.user("xspv", role, false)
	e.exec(`UPDATE users SET first_name = 'Vor', last_name = $2, department_id = $3::uuid WHERE id = $1::uuid`, viewer, "Seher"+e.sfx, dA)
	e.grant(viewer, "shifts.view", dA, true)
	nobody := e.user("xspn", role, false)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb}
	get := func(uid, q string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.PlannerShiftPDF(rec, withUser(httptest.NewRequest("GET", "/planner/pdf?from=2026-12-14&"+q, nil), &users.User{ID: uid, Role: users.Role(role)}))
		return rec
	}
	for _, q := range []string{"datei=word", "datei=excel"} {
		if c := get(nobody, q).Code; c != http.StatusForbidden {
			t.Errorf("ohne Recht %s: HTTP %d", q, c)
		}
		if c := get(viewer, q+"&dept="+dB).Code; c != http.StatusForbidden {
			t.Errorf("fremde Abteilung %s: HTTP %d", q, c)
		}
	}
	e.exec(`INSERT INTO absences (user_id, type, status, start_date, end_date, days) VALUES ($1::uuid, 'sick', 'approved', '2026-12-17', '2026-12-17', 1)`, viewer)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM absences WHERE user_id = $1::uuid`, viewer)
	})
	parts := docxText(t, get(viewer, "datei=word&span=2&format=a3"))
	for _, w := range []string{"Seher" + e.sfx, `w:orient="landscape"`, "pageBreakBefore", `w:w="23811"`} {
		if !strings.Contains(parts["word/document.xml"], w) {
			t.Errorf("Word-Schichtplan: %q fehlt", w)
		}
	}
	text, f := xlsxText(t, get(viewer, "datei=excel&span=2"))
	if !strings.Contains(text, "Seher"+e.sfx) || !strings.Contains(text, "17.12.") {
		t.Errorf("Excel-Schichtplan: %q", text)
	}
	if got := f.GetSheetList(); len(got) != 2 {
		t.Errorf("je Woche ein Blatt: %v", got)
	}
}

// Festgeschrieben: {today} und das Datum-Element nennen den Tag des Festschreibens, nicht den des Exports.
func TestOfficeExportFrozenDayIntegration(t *testing.T) {
	e := newProtoEnv(t)
	tpl := protocol.Template{Name: "T", HeadMode: protocol.FrameOwn, FootMode: protocol.FrameOwn, Body: []protocol.Element{
		{Type: protocol.ElText, Text: "Stand {today}", W: 100, H: 5}, {Type: protocol.ElDate, Y: 10, W: 40, H: 5}}}
	at := time.Date(2020, 3, 4, 12, 0, 0, 0, time.Local)
	doc, err := e.h.officeDocFrozen(e.ctx, tpl, protocol.Data{}, protocol.Stamp{}, "", at)
	e.must(err)
	var got []string
	for _, b := range doc.Body {
		if b.Para != nil {
			got = append(got, b.Para.Text)
		}
	}
	if strings.Join(got, "|") != "Stand 04.03.2020|04.03.2020" {
		t.Errorf("Tag des Festschreibens fehlt: %q", got)
	}
}
