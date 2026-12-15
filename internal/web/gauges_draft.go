package web

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Messmittel-Formular: wird das Speichern abgelehnt, bleiben die Eingaben erhalten. Sie liegen kurz im
// Speicher dieses Servers (nie in der Adresse) und gelten nur für dieselbe Person und dasselbe Messmittel.
// Die Seite selbst prüft die Rechte wie immer; aus den Eingaben wird nie ein Name nachgeschlagen, den die
// Person nicht auch in der Auswahl sieht.

const (
	gaugeDraftTTL   = 15 * time.Minute
	gaugeDraftMax   = 200
	gaugeDraftRunes = 20000 // je Feld
)

var gaugeDraftKeys = []string{"name", "kind_id", "new_kind", "manufacturer_id", "serial_no", "range_text", "resolution_text",
	"accuracy_text", "infrastructure_id", "storage_node_id", "department_id", "responsible_to", "interval_months", "lead_days",
	"last_calibrated", "next_due", "calib_source", "calib_partner_id", "calib_department_id", "notes"}

type gaugeDraft struct {
	user, gauge string // gauge leer = „Neues Messmittel“
	form        url.Values
	at          time.Time
}

var gaugeDrafts = struct {
	sync.Mutex
	m map[string]gaugeDraft
}{m: map[string]gaugeDraft{}}

// gaugeDraftPut merkt die Eingaben und liefert die Kennung für die Adresse.
func gaugeDraftPut(user, gauge string, in url.Values) string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	token := hex.EncodeToString(b)
	form := url.Values{}
	for _, k := range gaugeDraftKeys {
		if !in.Has(k) {
			continue
		}
		v := []rune(in.Get(k))
		if len(v) > gaugeDraftRunes {
			v = v[:gaugeDraftRunes]
		}
		form.Set(k, string(v))
	}
	now := time.Now()
	gaugeDrafts.Lock()
	defer gaugeDrafts.Unlock()
	oldest := ""
	for k, d := range gaugeDrafts.m {
		if now.Sub(d.at) > gaugeDraftTTL {
			delete(gaugeDrafts.m, k)
			continue
		}
		if oldest == "" || d.at.Before(gaugeDrafts.m[oldest].at) {
			oldest = k
		}
	}
	if len(gaugeDrafts.m) >= gaugeDraftMax {
		delete(gaugeDrafts.m, oldest)
	}
	gaugeDrafts.m[token] = gaugeDraft{user: user, gauge: gauge, form: form, at: now}
	return token
}

// gaugeDraftGet: die gemerkten Eingaben – nil, wenn abgelaufen oder für jemand anderen.
func gaugeDraftGet(token, user, gauge string) url.Values {
	gaugeDrafts.Lock()
	defer gaugeDrafts.Unlock()
	d, ok := gaugeDrafts.m[token]
	if !ok || d.user != user || d.gauge != gauge || time.Since(d.at) > gaugeDraftTTL {
		return nil
	}
	return d.form
}

// gaugeApplyDraft setzt die gemerkten Eingaben ins Formular. Erst nach gaugeFormOptions aufrufen: die
// Auswahllisten richten sich nach dem gespeicherten Stand, nicht nach den zurückgegebenen Kennungen.
func (h *Handler) gaugeApplyDraft(r *http.Request, d *GaugeDetailData, gauge string) {
	v := gaugeDraftGet(r.URL.Query().Get("entwurf"), getUser(r).ID, gauge)
	if v == nil {
		return
	}
	d.Form = v
	g := &d.G
	g.Name, g.KindID, g.ManufacturerID = v.Get("name"), v.Get("kind_id"), v.Get("manufacturer_id")
	g.Serial, g.Range, g.Resolution, g.Accuracy = v.Get("serial_no"), v.Get("range_text"), v.Get("resolution_text"), v.Get("accuracy_text")
	g.InfraID, g.StorageID, g.Fixed = v.Get("infrastructure_id"), v.Get("storage_node_id"), false
	if g.StorageID == gaugeAtSite {
		g.StorageID, g.Fixed = "", true
	}
	g.DepartmentID, g.ResponsibleID, g.Notes = v.Get("department_id"), v.Get("responsible_to"), v.Get("notes")
	g.CalibPartnerID, g.CalibDeptID = v.Get("calib_partner_id"), v.Get("calib_department_id")
	g.InfraPath = ""
	if g.InfraID != "" {
		g.InfraPath = infraPathByID(h.infraTreeFor(r))[g.InfraID] // nur aus dem Baum, den die Person sieht
		if d.NewFrame {
			h.gaugeMaskInfra(r, g, h.infraTreeFor(r))
		}
	}
}
