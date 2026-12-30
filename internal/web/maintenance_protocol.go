package web

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/go-pdf/fpdf"

	"pdh/internal/modules/maintenance"
)

// Wartungsprotokoll (PDF) – entsteht bei jedem Abschluss eines
// Wartungsauftrags (maintenance.OnTaskCompleted) und wird als Dokument an
// der Anlage abgelegt (Reiter „Dokumente“). Inhalt: Logo, Datum, wer
// ausgefuehrt hat, Checkliste mit Werten/Bewertung/Fotos, Massnahmen,
// verwendete Ersatzteile und Bemerkung.

// maintProtocol: alle Daten fuer ein Protokoll.
type maintProtocol struct {
	TaskID, Title, TypeLabel, PlanName string
	InfraID, InfraPath                 string
	DueDate                            time.Time
	CompletedAt                        time.Time
	DurationMin                        int
	Notes                              string
	Executor                           string
	Participants                       []string
	Checklist                          []*maintenance.TaskStep
	Actions                            []maintProtocolLine
	Parts                              []maintProtocolLine
	Company                            string
	CompanyAddress, Legal, Contact     string // Firmenstammdaten und Ansprechpartner (0.82.21)
	Logo                               string // Dateipfad oder leer
}

type maintProtocolLine struct{ Text, Meta string }

var maintTypeLabels = map[string]string{"preventive": "Vorbeugende Wartung", "inspection": "Inspektion", "calibration": "Kalibrierung", "cleaning": "Reinigung"}

// linkTask: die Anlagen-Kopie des Protokolls nennt ihren Auftrag (attachments.protocol_task_id),
// die Auftrags-Kopie nicht.
func linkTask(refType, taskID string) string {
	if refType == "infrastructure" {
		return taskID
	}
	return ""
}

// notifyMaintenanceDone: automatische Rueckmeldung nach dem Abschluss an
// Verantwortliche, Zugewiesene und den Ersteller (nicht an die ausfuehrende
// Person) – mit Ergebnis, Abweichungen, Protokoll und naechstem Termin.
func (h *Handler) notifyMaintenanceDone(ctx context.Context, p *maintProtocol, taskID, userID, pdfURL string) {
	rows, err := h.db.Query(ctx, `SELECT DISTINCT u.id::text FROM maintenance_tasks mt
		LEFT JOIN maintenance_plans mp ON mp.id = mt.plan_id
		JOIN users u ON u.id IN (mt.responsible_to, mt.assigned_to, mt.created_by, mp.responsible_to)
			OR u.id IN (SELECT ra.user_id FROM record_assignees ra WHERE ra.ref_type = 'maintenance_task' AND ra.ref_id = mt.id)
		WHERE mt.id = $1::uuid AND u.active AND NOT u.is_bot AND NOT u.is_system_user
		  AND u.id <> COALESCE(NULLIF($2, '')::uuid, '00000000-0000-0000-0000-000000000000'::uuid)`, taskID, userID)
	if err != nil {
		componentLog("wartung").Warn().Err(err).Str("task", taskID).Msg("rueckmeldung: empfaenger nicht ladbar")
		return
	}
	var to []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			to = append(to, id)
		}
	}
	rows.Close()
	// Anlage im Bau: nur wer den Auftrag sehen darf (Projektmodus B1, W4)
	if to = h.constructionRecipients(ctx, "maintenance_task", taskID, to); len(to) == 0 {
		return
	}
	next := h.maintNextTerm(ctx, taskID)
	h.maintDoneSend(ctx, p, to, func(to []string, p *maintProtocol) {
		h.systemNotify(ctx, to, maintDoneMessage(p, taskID, pdfURL, next))
	})
}

// maintDoneMessage: Text der Rueckmeldung.
func maintDoneMessage(p *maintProtocol, taskID, pdfURL string, next *maintenance.NextTerm) string {
	var b strings.Builder
	b.WriteString("✅ Wartung erledigt: „" + p.Title + "“")
	if p.InfraPath != "" {
		b.WriteString(" · " + p.InfraPath)
	}
	b.WriteString("\nErledigt")
	if p.Executor != "" {
		b.WriteString(" von " + p.Executor)
	}
	b.WriteString(" am " + p.CompletedAt.Format("02.01.2006, 15:04 Uhr"))
	if len(p.Participants) > 0 {
		b.WriteString(" (mit " + strings.Join(p.Participants, ", ") + ")")
	}
	if n := len(p.Checklist); n > 0 {
		var out, open []string
		for _, it := range p.Checklist {
			switch {
			case it.InRange != nil && !*it.InRange:
				out = append(out, strings.TrimSpace(it.Label+" "+it.Value+" "+it.Unit))
			case it.ItemType == "checkbox" && !it.Done:
				open = append(open, it.Label)
			}
		}
		b.WriteString(fmt.Sprintf("\nCheckliste: %d Punkte", n))
		if len(out) == 0 && len(open) == 0 {
			b.WriteString(" – alles in Ordnung")
		}
		if len(out) > 0 {
			b.WriteString("\n⚠ Außerhalb von Min/Max: " + strings.Join(out, "; "))
		}
		if len(open) > 0 {
			b.WriteString("\n⚠ Nicht erledigt: " + strings.Join(open, "; "))
		}
	}
	if strings.TrimSpace(p.Notes) != "" {
		b.WriteString("\nBemerkung: " + strings.TrimSpace(p.Notes))
	}
	if next != nil {
		b.WriteString("\n📅 Nächster Termin: " + next.Day.Format("02.01.2006"))
		if next.TaskID == "" {
			b.WriteString(" (Auftrag entsteht am " + next.OrderOn.Format("02.01.2006") + ")")
		}
	}
	if pdfURL != "" {
		// Kein Dateilink mehr (Sicherheitspaket 7): Dateien unter /uploads öffnet nur, wer angemeldet ist und den
		// Auftrag sehen darf – das Protokoll steht am Auftrag.
		b.WriteString("\nProtokoll: am Auftrag (Knopf „Protokoll“, Karte „Fotos & Dokumente“)")
	}
	b.WriteString("\nAuftrag: /maintenance/tasks/" + taskID)
	return b.String()
}

var protocolNameChars = regexp.MustCompile(`[^\p{L}\p{N} ._-]+`)

func safeFileName(s string) string {
	s = strings.Join(strings.Fields(protocolNameChars.ReplaceAllString(s, " ")), " ") // „AU-0078 · Titel“ ergäbe sonst mehrere Leerzeichen
	if r := []rune(s); len(r) > 60 {
		s = strings.TrimSpace(string(r[:60]))
	}
	if s == "" {
		s = "Auftrag"
	}
	return s
}

func (h *Handler) loadMaintProtocol(ctx context.Context, taskID, userID string) (*maintProtocol, error) {
	p := &maintProtocol{TaskID: taskID}
	var typ string
	var completed *time.Time
	if err := h.db.QueryRow(ctx, `SELECT mt.title, mt.type::text, COALESCE(mp.name,''), COALESCE(mt.infrastructure_id::text,''),
			mt.due_date, mt.completed_at, COALESCE(mt.duration_min,0), COALESCE(mt.notes,'')
		FROM maintenance_tasks mt LEFT JOIN maintenance_plans mp ON mp.id = mt.plan_id WHERE mt.id = $1::uuid`, taskID).
		Scan(&p.Title, &typ, &p.PlanName, &p.InfraID, &p.DueDate, &completed, &p.DurationMin, &p.Notes); err != nil {
		return nil, err
	}
	p.TypeLabel = maintTypeLabels[typ]
	if p.TypeLabel == "" {
		p.TypeLabel = typ
	}
	p.CompletedAt = time.Now()
	if completed != nil {
		p.CompletedAt = completed.Local()
	}
	if p.InfraID != "" {
		// Pfad der Anlage im Baum (Gebaeude › Linie › Anlage)
		_ = h.db.QueryRow(ctx, `WITH RECURSIVE up AS (
				SELECT id, parent_id, name, 0 AS depth FROM infrastructure WHERE id = $1::uuid
				UNION ALL SELECT i.id, i.parent_id, i.name, up.depth + 1 FROM infrastructure i JOIN up ON i.id = up.parent_id WHERE up.depth < 20)
			SELECT string_agg(name, ' › ' ORDER BY depth DESC) FROM up`, p.InfraID).Scan(&p.InfraPath)
	}
	_ = h.db.QueryRow(ctx, `SELECT COALESCE(TRIM(first_name || ' ' || last_name), '') FROM users WHERE id = NULLIF($1,'')::uuid`, userID).Scan(&p.Executor)
	if rows, err := h.db.Query(ctx, `SELECT DISTINCT TRIM(u.first_name || ' ' || u.last_name) FROM time_entries te JOIN users u ON u.id = te.user_id
		WHERE te.ref_type = 'maintenance' AND te.ref_id = $1::uuid AND te.user_id <> COALESCE(NULLIF($2,'')::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
		ORDER BY 1`, taskID, userID); err == nil {
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil && n != "" {
				p.Participants = append(p.Participants, n)
			}
		}
		rows.Close()
	}
	if rows, err := h.db.Query(ctx, `SELECT a.description, a.created_at, CASE WHEN a.origin = 'guest_link' THEN 'Gast (über Link, ohne Anmeldung)' ELSE COALESCE(TRIM(u.first_name || ' ' || u.last_name), '') END
		FROM maintenance_task_actions a LEFT JOIN users u ON u.id = a.created_by WHERE a.task_id = $1::uuid ORDER BY a.created_at`, taskID); err == nil {
		for rows.Next() {
			var l maintProtocolLine
			var at time.Time
			if rows.Scan(&l.Text, &at, &l.Meta) == nil {
				l.Meta = strings.TrimSpace(at.Local().Format("02.01.2006 15:04") + " · " + l.Meta)
				p.Actions = append(p.Actions, l)
			}
		}
		rows.Close()
	}
	if rows, err := h.db.Query(ctx, `SELECT COALESCE(sp.part_number || ' · ', '') || sp.name, SUM(`+consumedSQL+`)::text
		FROM stock_movements sm JOIN spare_parts sp ON sp.id = sm.part_id
		WHERE sm.maintenance_task_id = $1::uuid AND sm.type IN `+consumedTypesSQL+` GROUP BY sp.part_number, sp.name
		HAVING SUM(`+consumedSQL+`) > 0 ORDER BY sp.name`, taskID); err == nil {
		for rows.Next() {
			var l maintProtocolLine
			if rows.Scan(&l.Text, &l.Meta) == nil {
				p.Parts = append(p.Parts, l)
			}
		}
		rows.Close()
	}
	items, err := maintenance.NewRepository(h.db).Steps(ctx, taskID)
	if err != nil {
		return nil, err
	}
	p.Checklist = items
	b := h.branding()
	p.Company = b.AppName
	if cp := h.company(ctx); cp.Name != "" { // Firmenstammdaten (0.82.21)
		p.Company, p.CompanyAddress, p.Legal = cp.Name, companyAddressLine(cp), companyLegalLine(cp)
	}
	p.Contact = contactLine(h.contactPersonFor(ctx, userID))
	p.Logo = h.exportLogoFile()
	return p, nil
}

// maintFooterLines: Fuß des Wartungsprotokolls – Zeile 1 Erstellt … · Firma (sonst PDH),
// Zeile 2 Pflichtangaben und Ansprechpartner (leer, wenn nichts da).
func maintFooterLines(p *maintProtocol, created time.Time) (string, string) {
	who := p.Company
	if who == "" {
		who = "PDH"
	}
	contact := ""
	if p.Contact != "" {
		contact = "Ansprechpartner: " + p.Contact
	}
	return "Erstellt " + created.Format("02.01.2006 15:04") + " · " + who, joinDot(p.Legal, contact)
}

// uploadPath: /uploads/... → Dateipfad (nur innerhalb von uploads)
func uploadPath(url string) string {
	rel := strings.TrimPrefix(url, "/uploads/")
	if rel == url || strings.Contains(rel, "..") {
		return ""
	}
	return filepath.Join("uploads", filepath.FromSlash(rel))
}

func fmtMeasure(v float64) string {
	return strings.Replace(strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.4f", v), "0"), "."), ".", ",", 1)
}

// RegisterMaintenanceProtocol haengt das Protokoll an jeden Wartungsabschluss (main.go).
func (h *Handler) RegisterMaintenanceProtocol() {
	maintenance.OnTaskCompleted(h.saveMaintenanceProtocol)
	maintenance.OnReading(h.afterReading)                  // Anlagenwerte: Ticket bei Grenzverletzung, Zählerpläne
	maintenance.OnPlanTaskCreated(h.notifyPlanTaskCreated) // Auftrag mit dem Vorlauf entstanden
}

// pdfImage bettet ein Bild ein. Beschaedigte Dateien (z. B. abgebrochener
// Handy-Upload) lassen fpdf teils abstuerzen – dann wird das Bild uebersprungen
// statt das ganze Protokoll zu verlieren.
func pdfImage(pdf *fpdf.Fpdf, path string, x, y, w, h float64) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
		if pdf.Error() != nil {
			pdf.ClearError()
			ok = false
		}
	}()
	pdf.ImageOptions(path, x, y, w, h, false, fpdf.ImageOptions{ReadDpi: false}, 0, "")
	return true
}
