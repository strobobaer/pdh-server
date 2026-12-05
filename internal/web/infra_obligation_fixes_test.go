package web

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// F6: Die Begrenzung der gleichzeitigen Uploads – belegen, freigeben, Abbruch über den Kontext.
func TestAcquireUploadSlot(t *testing.T) {
	slots := make(chan struct{}, 2)
	r1, err := acquireUploadSlot(context.Background(), slots)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := acquireUploadSlot(context.Background(), slots)
	if err != nil {
		t.Fatal(err)
	}
	// voll: das Warten bricht mit dem Kontext der Anfrage ab
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := acquireUploadSlot(ctx, slots); !errors.Is(err, errObligationUploadBusy) {
		t.Errorf("bei vollen Plätzen: %v, erwartet errObligationUploadBusy", err)
	}
	// ein Platz wird frei – ein Wartender kommt dran
	got := make(chan error, 1)
	go func() {
		rel, err := acquireUploadSlot(context.Background(), slots)
		if err == nil {
			rel()
		}
		got <- err
	}()
	time.Sleep(20 * time.Millisecond)
	r1()
	select {
	case err := <-got:
		if err != nil {
			t.Errorf("Wartender: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("der Wartende kommt nach dem Freigeben nicht dran")
	}
	r1() // doppeltes Freigeben schadet nicht (und gibt keinen fremden Platz frei)
	r2()
	if len(slots) != 0 {
		t.Errorf("belegte Plätze am Ende: %d", len(slots))
	}
	// ein schon abgebrochener Kontext belegt nichts
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	if _, err := acquireUploadSlot(cctx, slots); err == nil || len(slots) != 0 {
		t.Errorf("abgebrochener Kontext: %v, belegt %d", err, len(slots))
	}
	if cap(obligationUploadSlots) < 1 || cap(obligationUploadSlots) > 8 {
		t.Errorf("Größe der gemeinsamen Begrenzung: %d", cap(obligationUploadSlots))
	}
}

// F8 und F9 (Anzeige): Neue Fassung nur, wenn der Server sie annähme; ersetzte Fassungen ohne „fällig“ und Warnsymbol;
// Überschrift des Überblicks.
func TestObligationFixTemplates(t *testing.T) {
	tmpl := loadTestTemplates(t)
	spec := obligationView{ID: "o3", InfraID: "n1", Kind: "specification", KindLabel: "Pflichtenheft", Title: "Pflichtenheft Presse", State: "none", StateLabel: "ohne Termin", StateClass: "b-gray",
		Status: "draft", StatusLabel: "Entwurf", Version: "1.0", Details: map[string]string{"doc_type": "pflichtenheft"}}
	mk := func(rt func(string) obligationRights, items ...obligationView) InfraDetailData {
		kinds := buildObligationKinds(items, rt)
		return InfraDetailData{Node: InfraNodeView{ID: "n1", Name: "Presse 3"}, Types: infraTypes, ObKinds: kinds, ObEditKinds: obligationEditKinds(kinds), Today: "2026-10-08"}
	}
	editOnly := func(string) obligationRights { return obligationRights{View: true, Edit: true} }
	editRelease := func(string) obligationRights { return obligationRights{View: true, Edit: true, Release: true} }
	for _, st := range []string{"released", "accepted"} {
		s := spec
		s.Status, s.StatusLabel = st, obligationStatusLabels[st]
		if out := renderPage(t, tmpl, "infra_detail", mk(editOnly, s)); strings.Contains(out, "/obligations/o3/new-version") {
			t.Errorf("%s: ohne Freigabe-Recht wird „Neue Fassung“ angeboten", st)
		}
		if out := renderPage(t, tmpl, "infra_detail", mk(editRelease, s)); !strings.Contains(out, "/obligations/o3/new-version") {
			t.Errorf("%s: mit Freigabe-Recht fehlt „Neue Fassung“", st)
		}
	}
	if out := renderPage(t, tmpl, "infra_detail", mk(editOnly, spec)); !strings.Contains(out, "/obligations/o3/new-version") {
		t.Error("Entwurf: Bearbeiten genügt für „Neue Fassung“")
	}

	// ersetzte Fassung: weder „fällig …“ noch Warnsymbol noch Zustandsfarbe
	old := spec
	old.ID, old.Status, old.StatusLabel, old.Version = "o5", "superseded", "Ersetzt", "0.9"
	old.State, old.StateLabel, old.StateClass, old.NextDue = "overdue", "seit 3 Tagen überfällig", "b-red", "01.01.2026"
	all := func(string) obligationRights { return obligationRights{View: true, Edit: true, Release: true, Delete: true} }
	out := renderPage(t, tmpl, "infra_detail", mk(all, spec, old))
	i := strings.Index(out, `<details class="ob-older">`)
	if i < 0 {
		t.Fatal("Frühere Fassungen fehlen")
	}
	older := out[i:]
	if j := strings.Index(older, "</details>"); j > 0 {
		older = older[:j]
	}
	if strings.Contains(older, "fällig 01.01.2026") || strings.Contains(older, "ti-alert-octagon") || strings.Contains(older, "ob-overdue") {
		t.Errorf("ersetzte Fassung zeigt Fälligkeit oder Warnsymbol")
	}
	// eine offene Fassung mit Termin zeigt beides weiter
	cur := spec
	cur.State, cur.StateLabel, cur.StateClass, cur.NextDue = "overdue", "seit 3 Tagen überfällig", "b-red", "01.01.2026"
	out = renderPage(t, tmpl, "infra_detail", mk(all, cur))
	if !strings.Contains(out, "fällig 01.01.2026") || !strings.Contains(out, "ti-alert-octagon") {
		t.Errorf("offene Fassung ohne Fälligkeit oder Warnsymbol")
	}

	// Überblick: Nachweise statt GBU
	list := renderPage(t, tmpl, "infrastructure", InfraPageData{DueObligations: []obligationView{{ID: "o1", InfraID: "n1", Kind: "inspection", KindLabel: "Prüfpflicht", Title: "DGUV V3", State: "soon", StateLabel: "in 3 Tagen fällig", StateClass: "b-amber"}}})
	if !strings.Contains(list, "Fällige Prüfungen &amp; Nachweise") || strings.Contains(list, "GBU") {
		t.Error("Überschrift des Überblicks")
	}
}
