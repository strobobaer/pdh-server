//go:build integration

// Zeit auf Vorgänge (0.82.142): buchen nur, wer den Vorgang sehen darf; Vorgangssuche des Fensters.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestTimeManualRef|TestTimeStartWebRef|TestTimeRefs|TestTimeManualReturnsID' ./internal/web/
package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// refsFx: zwei Abteilungen mit je einer Anlage, eine Person mit tickets.view nur in Abteilung A.
type refsFx struct {
	*twEnv
	u, other       string
	infraA, infraB string
	tickA, tickB   string // Tickets einer anderen Person in A bzw. B
	own            string // von u angelegtes Ticket (beteiligt)
}

func newRefsFx(t *testing.T, name string) *refsFx {
	w := newTWEnv(t)
	f := &refsFx{twEnv: w}
	f.u = w.person(name)
	f.other = w.user(name+"o", w.role, false)
	da, db := w.dept("ZA"+name), w.dept("ZB"+name)
	f.infraA, f.infraB = w.infra("ZIA"+name, da, ""), w.infra("ZIB"+name, db, "")
	f.tickA = f.ticket("Zeitref A "+w.sfx, f.infraA, f.other)
	f.tickB = f.ticket("Zeitref B "+w.sfx, f.infraB, f.other)
	f.own = f.ticket("Zeitref eigen "+w.sfx, f.infraB, f.u)
	w.grant(f.u, "tickets.view", da, true)
	w.warm()
	return f
}

func (f *refsFx) ticket(title, infra, by string) string {
	f.t.Helper()
	id := f.id(`INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ($1, '', NULLIF($2,'')::uuid, $3::uuid) RETURNING id::text`, title, infra, by)
	f.t.Cleanup(func() { f.exec(`DELETE FROM tickets WHERE id = $1::uuid`, id) })
	return id
}

// manualForm: eine Minute auf ein Ticket – mit monthSlot immer im laufenden Monat, ohne weiteres Recht.
func manualForm(ref string, s time.Time, extra url.Values) url.Values {
	v := url.Values{"ref_type": {"ticket"}, "ref_id": {ref}, "started_at": {local(s)}, "ended_at": {local(s.Add(time.Minute))}}
	for k, x := range extra {
		v[k] = x
	}
	return v
}

func TestTimeManualRefMustBeVisible(t *testing.T) {
	f := newRefsFx(t, "zrv")
	for what, id := range map[string]string{"fremde Abteilung": f.tickB, "erfunden": newRefUUID(), "ungültig": "kaputt"} {
		rec := f.req(f.u, "POST", "/time/manual-web", manualForm(id, monthSlot(0), nil))
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "Vorgang nicht gefunden.") {
			t.Errorf("%s: %d %s", what, rec.Code, rec.Body.String())
		}
	}
	if n := f.n(`time_entries WHERE user_id = $1::uuid`, f.u); n != 0 {
		t.Fatalf("Zeilen nach Ablehnung: %d", n)
	}
	for i, id := range []string{f.tickA, f.own} {
		rec := f.req(f.u, "POST", "/time/manual-web", manualForm(id, monthSlot(i), nil))
		if rec.Code != http.StatusNoContent {
			t.Errorf("sichtbares Ticket %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
}

func TestTimeStartWebRefMustBeVisible(t *testing.T) {
	f := newRefsFx(t, "zrs")
	for what, id := range map[string]string{"fremde Abteilung": f.tickB, "erfunden": newRefUUID()} {
		rec := f.req(f.u, "POST", "/time/start-web", url.Values{"ref_type": {"ticket"}, "ref_id": {id}})
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "Vorgang nicht gefunden.") {
			t.Errorf("%s: %d %s", what, rec.Code, rec.Body.String())
		}
	}
	if rec := f.req(f.u, "POST", "/time/start-web", url.Values{"ref_type": {"ticket"}, "ref_id": {f.own}}); rec.Code != http.StatusNoContent {
		t.Errorf("eigenes Ticket: %d %s", rec.Code, rec.Body.String())
	}
}

func TestTimeManualRefTitleFromServer(t *testing.T) {
	f := newRefsFx(t, "zrt")
	rec := f.req(f.u, "POST", "/time/manual-web", manualForm(f.own, monthSlot(0), url.Values{"ref_title": {"1"}, "description": {"  Ölwechsel  "}, "title": {"GEFÄLSCHT"}}))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("mit Notiz: %d %s", rec.Code, rec.Body.String())
	}
	rec = f.req(f.u, "POST", "/time/manual-web", manualForm(f.own, monthSlot(1), url.Values{"ref_title": {"1"}}))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("ohne Notiz: %d %s", rec.Code, rec.Body.String())
	}
	want := map[string]bool{"Ticket: Zeitref eigen " + f.sfx + " – Ölwechsel": false, "Ticket: Zeitref eigen " + f.sfx: false}
	rows, err := f.pool.Query(f.ctx, `SELECT description FROM time_entries WHERE user_id = $1::uuid`, f.u)
	f.must(err)
	defer rows.Close()
	for rows.Next() {
		var d string
		f.must(rows.Scan(&d))
		if strings.Contains(d, "GEFÄLSCHT") {
			t.Errorf("fremder Titel gespeichert: %q", d)
		}
		if _, ok := want[d]; ok {
			want[d] = true
		}
	}
	for d, seen := range want {
		if !seen {
			t.Errorf("Beschreibung %q fehlt", d)
		}
	}
	long := strings.Repeat("x", 199)
	if rec := f.req(f.u, "POST", "/time/manual-web", manualForm(f.own, monthSlot(2), url.Values{"ref_title": {"1"}, "description": {long}})); rec.Code != http.StatusBadRequest {
		t.Errorf("zu lang: %d %s", rec.Code, rec.Body.String())
	}
}

func TestTimeManualRefArchived423(t *testing.T) {
	f := newRefsFx(t, "zra")
	f.h.time.SetRecordGuard(f.h.recordWritable)
	f.exec(`UPDATE tickets SET status = 'closed', archived_at = now() WHERE id = $1::uuid`, f.own)
	rec := f.req(f.u, "POST", "/time/manual-web", manualForm(f.own, monthSlot(0), nil))
	if rec.Code != http.StatusLocked {
		t.Errorf("archiviert: %d %s", rec.Code, rec.Body.String())
	}
}

func TestTimeManualReturnsID(t *testing.T) {
	f := newRefsFx(t, "zri")
	rec := f.req(f.u, "POST", "/time/manual-web", manualForm(f.own, monthSlot(0), nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("buchen: %d %s", rec.Code, rec.Body.String())
	}
	id := rec.Header().Get("X-PDH-Time-Id")
	if !isUUIDString(id) {
		t.Fatalf("Kennung: %q", id)
	}
	if n := f.n(`time_entries WHERE id = $1::uuid AND user_id = $2::uuid`, id, f.u); n != 1 {
		t.Fatalf("Zeile der Kennung: %d", n)
	}
	if rec := f.req(f.u, "DELETE", "/time/"+id+"/delete-web", nil); rec.Code >= 300 {
		t.Fatalf("zurücknehmen: %d %s", rec.Code, rec.Body.String())
	}
	if n := f.n(`time_entries WHERE id = $1::uuid`, id); n != 0 {
		t.Errorf("Zeile nach Rückgängig: %d", n)
	}
}

func (f *refsFx) refs(q string) ([]timeRefOption, int) {
	f.t.Helper()
	rec := f.req(f.u, "GET", "/time/refs?q="+url.QueryEscape(q), nil)
	var out struct {
		Data []timeRefOption `json:"data"`
	}
	if rec.Code == http.StatusOK {
		f.must(json.Unmarshal(rec.Body.Bytes(), &out))
	}
	return out.Data, rec.Code
}

func refIDs(o []timeRefOption) map[string]bool {
	m := map[string]bool{}
	for _, x := range o {
		m[x.ID] = true
	}
	return m
}

func TestTimeRefsSight(t *testing.T) {
	f := newRefsFx(t, "zrsi")
	got, code := f.refs("Zeitref")
	if code != http.StatusOK {
		t.Fatalf("Suche: %d", code)
	}
	ids := refIDs(got)
	if ids[f.tickB] {
		t.Error("Ticket der fremden Abteilung gefunden")
	}
	if !ids[f.tickA] || !ids[f.own] {
		t.Errorf("sichtbare Tickets fehlen: %+v", got)
	}
	for _, o := range got {
		if o.ID == f.tickA && (o.Kind != "ticket" || o.Status == "" || !strings.Contains(o.Infra, "ZIAzrsi")) {
			t.Errorf("Treffer: %+v", o)
		}
	}
}

func TestTimeRefsNoArchived(t *testing.T) {
	f := newRefsFx(t, "zrna")
	f.exec(`UPDATE tickets SET status = 'closed', archived_at = now() WHERE id = $1::uuid`, f.tickA)
	got, _ := f.refs("Zeitref")
	if refIDs(got)[f.tickA] {
		t.Error("archiviertes Ticket gefunden")
	}
}

func TestTimeRefsMine(t *testing.T) {
	f := newRefsFx(t, "zrmi")
	f.exec(`UPDATE tickets SET assigned_to = $2::uuid WHERE id = $1::uuid`, f.tickB, f.u)
	got, code := f.refs("")
	if code != http.StatusOK {
		t.Fatalf("ohne Suchtext: %d", code)
	}
	ids := refIDs(got)
	if !ids[f.tickB] {
		t.Errorf("zugewiesenes Ticket fehlt: %+v", got)
	}
	if ids[f.tickA] {
		t.Error("fremdes Ticket ohne Zuweisung in „Meine“")
	}
}

func TestTimeRefsMatchesBooking(t *testing.T) {
	f := newRefsFx(t, "zrmb")
	got, _ := f.refs("Zeitref")
	if len(got) == 0 {
		t.Fatal("keine Treffer")
	}
	for i, o := range got {
		v := manualForm(o.ID, monthSlot(i), nil)
		v.Set("ref_type", o.Kind)
		if rec := f.req(f.u, "POST", "/time/manual-web", v); rec.Code != http.StatusNoContent {
			t.Errorf("Treffer %s nicht buchbar: %d %s", o.ID, rec.Code, rec.Body.String())
		}
	}
}
