package web

import (
	"regexp"
	"strings"
	"testing"
)

// kindSymbolRow: das <tr> der Zeile mit dem Titel aus dem Fragment.
func kindSymbolRow(t *testing.T, body, title string) string {
	t.Helper()
	for _, tr := range strings.Split(body, "<tr") {
		if strings.Contains(tr, ">"+title+"</a>") || strings.Contains(tr, ">"+title+"</td>") {
			return tr
		}
	}
	t.Fatalf("Zeile %q fehlt: %s", title, body)
	return ""
}

// TestInfraRecordsKindSymbol: im neuen Rahmen steht in der Spalte „Art“ vor dem Text das
// Art-Symbol – offene Vorgänge mit dem Ton der Priorität, erledigte, archivierte und Arten
// ohne Priorität gedämpft; im klassischen Rahmen gibt es kein Symbol.
func TestInfraRecordsKindSymbol(t *testing.T) {
	e, root, all := recordsEnv(t)
	maker := e.user("Nina", "Neu")
	ins := func(title, prio, status, archived string) {
		e.row("tickets", `INSERT INTO tickets (title, description, priority, status, infrastructure_id, created_by, archived_at, resolved_at)
			VALUES ($1, '', $2::text::ticket_priority, $3::text::ticket_status, $4::uuid, $5::uuid, NULLIF($6,'')::timestamptz, CASE WHEN $3::text IN ('resolved','closed') THEN now() END) RETURNING id::text`,
			title, prio, status, root, maker.ID, archived)
	}
	ins("P-kritisch", "critical", "open", "")
	ins("P-mittel", "medium", "open", "")
	ins("P-niedrig", "low", "open", "")
	ins("P-erledigt", "critical", "resolved", "")
	ins("P-archiv", "critical", "closed", "2026-01-01")
	e.row("faults", `INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by)
		VALUES ('P-stoerung', '', 'high', 'detected', $1::uuid, $2::uuid) RETURNING id::text`, root, maker.ID)

	classic := e.getRecords(all, root, "")
	if strings.Contains(classic, "wt-ic") {
		t.Errorf("klassisch: kein Art-Symbol erwartet: %s", classic)
	}

	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, all.ID)
	body := e.getRecords(all, root, "")
	icon := regexp.MustCompile(`<i class="ti (ti-[a-z0-9-]+) wt-ic tone-([a-z]+)"`)
	for _, c := range []struct{ title, icon, tone, kind string }{
		{"P-kritisch", recordIcon("ticket"), "err", "Ticket"},
		{"P-mittel", recordIcon("ticket"), "warn", "Ticket"},
		{"P-niedrig", recordIcon("ticket"), "muted", "Ticket"},
		{"P-stoerung", recordIcon("fault"), "err", "Störung"},
		{"P-erledigt", recordIcon("ticket"), "muted", "Ticket"},
		{"P-archiv", recordIcon("ticket"), "muted", "Ticket"},
		{"D-Grund", recordIcon("downtime"), "muted", "Stillstand"},
	} {
		tr := kindSymbolRow(t, body, c.title)
		m := icon.FindStringSubmatch(tr)
		if m == nil {
			t.Errorf("%s: Art-Symbol fehlt: %s", c.title, tr)
			continue
		}
		if m[1] != c.icon || m[2] != c.tone {
			t.Errorf("%s: Symbol %s/%s, erwartet %s/%s", c.title, m[1], m[2], c.icon, c.tone)
		}
		if i, k := strings.Index(tr, "wt-ic"), strings.Index(tr, "</i> "+c.kind); k < 0 || i > k {
			t.Errorf("%s: das Symbol steht nicht vor dem Text %q: %s", c.title, c.kind, tr)
		}
	}
}

// TestOpenedKindsFromBoot: „Geöffnet“ kennt keine eigenen Symbolnamen mehr – Symbol und
// Bezeichnung je Art kommen aus PDH_BOOT.kinds (Register, recordKindDefs).
func TestOpenedKindsFromBoot(t *testing.T) {
	js := baseWithUI(t)
	i := strings.Index(js, "OPENED_KINDS = [")
	if i < 0 {
		t.Fatal("OPENED_KINDS fehlt")
	}
	block := js[i : i+strings.Index(js[i:], "];")]
	if strings.Contains(block, "ti-") || strings.Contains(block, "icon:") || strings.Contains(block, "label:") {
		t.Errorf("OPENED_KINDS enthält noch Symbolnamen oder Bezeichnungen: %s", block)
	}
	if !strings.Contains(js, "PDH_BOOT.kinds") && !strings.Contains(js, "PDH_BOOT || {}).kinds") {
		t.Error("das Skript liest PDH_BOOT.kinds nicht")
	}
	frame := readTemplate(t, "widgets/frame_shared.gohtml")
	if !strings.Contains(frame, `"kinds"`) {
		t.Error("pdh-boot enthält kinds nicht")
	}
	got := kindsBoot()
	if len(got) != len(recordKindDefs) {
		t.Fatalf("kinds: %d Einträge, erwartet %d", len(got), len(recordKindDefs))
	}
	for _, d := range recordKindDefs {
		k, ok := got[d.Module]
		if !ok || k["icon"] != recordIcon(d.Module) || k["label"] == "" {
			t.Errorf("kinds[%s] = %v", d.Module, k)
		}
	}
}

// TestTimeListKindSymbol: im neuen Rahmen steht vor dem Vorgangstitel das Art-Symbol
// gedämpft; Buchungen ohne Vorgang haben keines; klassisch ist die Zeile unverändert.
func TestTimeListKindSymbol(t *testing.T) {
	tmpl := loadTestTemplates(t)
	c, err := tmpl.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ParseFiles("../../web/templates/timetracking.gohtml"); err != nil {
		t.Fatal(err)
	}
	render := func(v TimeEntryView) string {
		var b strings.Builder
		if err := c.ExecuteTemplate(&b, "te-row", map[string]any{"E": v, "Admin": false}); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	base := TimeEntryView{ID: "e1", Title: "Presse steht", RefTypeLabel: "Störung", RefTypeDot: "d-red", StartedStr: "08:00 01.12.", EndedStr: "09:00 01.12.", DurationStr: "1h 00min", Origin: "PDH"}
	if out := render(base); strings.Contains(out, "wt-ic") {
		t.Errorf("ohne Symbol (klassisch) darf keines erscheinen: %s", out)
	}
	with := base
	with.KindIcon = recordIcon("fault")
	out := render(with)
	want := `<i class="ti ` + recordIcon("fault") + ` wt-ic tone-muted" aria-hidden="true"></i>`
	i := strings.Index(out, want)
	if i < 0 || i > strings.Index(out, "Presse steht</div>") {
		t.Errorf("Art-Symbol gedämpft vor dem Titel fehlt: %s", out)
	}
	// aus der Abfrage: nur Buchungen mit Vorgang tragen eine Art
	for ref, want := range map[string]string{"fault": "fault", "ticket": "ticket", "task": "task", "maintenance": "maintenance_task", "project": "project", "production": ""} {
		if got := timeKindModule(ref, ""); got != want {
			t.Errorf("timeKindModule(%q) = %q, erwartet %q", ref, got, want)
		}
	}
	if got := timeKindModule("production", "plant"); got != "" {
		t.Errorf("Ziel ohne Vorgang hat keine Art: %q", got)
	}
}
