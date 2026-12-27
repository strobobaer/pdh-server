package web

// Folien als Dokumente (Dokumenten-Designer D6): Jede Folie des Infobildschirms hat ein Dokument der Art Folie.
// Eine Folie mit Live-Objekt trägt die Einstellungen ihrer Art (liveOf/applyLive); eine frei gestaltete Folie
// (Art „dokument“) wird vom Bildschirm-Renderer gezeichnet. Die Anzeige liest die Einstellungen der Live-Folien
// aus der freigegebenen Revision; der Rückfallschalter forms.fallback.slides schaltet auf die alten Spalten.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

const settingFormsFallbackSlides = "forms.fallback.slides"

// liveOf: die Einstellungen der Folie als Live-Objekt (ohne Dauer, Reihenfolge, Freigabe, Bild – sie gehören zum Eintrag der Liste).
func liveOf(s terminalSlide) protocol.Live {
	return protocol.Live{
		Kind: s.Kind, Title: s.Title, Body: s.Body, InfraIDs: s.InfraIDs, ShowFaults: s.ShowFaults, ShowTickets: s.ShowTickets,
		StatsDays: s.StatsDays, URL: s.URL, ReloadMinutes: s.ReloadMinutes, PlanRange: s.PlanRange, PlanDays: s.PlanDays,
		DepartmentIDs: s.DepartmentIDs, ShiftPlanID: s.ShiftPlanID, TaskRange: s.TaskRange, TaskUntil: s.TaskUntil,
		YearMode: s.YearMode, OnlyActive: s.OnlyActive, ProjectID: s.ProjectID,
	}
}

// applyLive überträgt ein Live-Objekt auf die Folie (Eintrag der Liste bleibt unberührt).
func applyLive(s *terminalSlide, l protocol.Live) {
	s.Kind, s.Title, s.Body, s.InfraIDs = l.Kind, l.Title, l.Body, l.InfraIDs
	s.ShowFaults, s.ShowTickets, s.StatsDays, s.URL, s.ReloadMinutes = l.ShowFaults, l.ShowTickets, l.StatsDays, l.URL, l.ReloadMinutes
	s.PlanRange, s.PlanDays, s.DepartmentIDs, s.ShiftPlanID = l.PlanRange, l.PlanDays, l.DepartmentIDs, l.ShiftPlanID
	s.TaskRange, s.TaskUntil, s.YearMode, s.OnlyActive = l.TaskRange, l.TaskUntil, l.YearMode, l.OnlyActive
	s.ProjectID = l.ProjectID
}

// slideDocName: Name des Dokuments – Titel der Folie (sonst die Art) und das Ende ihrer Kennung, damit er je Dokumentart
// eindeutig bleibt (Index documents_name) und zwei Folien mit gleichem Titel nebeneinander bestehen.
func slideDocName(s *terminalSlide) string {
	base := strings.TrimSpace(s.Title)
	if base == "" {
		base = slideKindLabels[s.Kind]
	}
	if base == "" {
		base = "Folie"
	}
	if r := []rune(base); len(r) > 100 {
		base = string(r[:100])
	}
	if len(s.ID) >= 8 {
		base += " [" + s.ID[len(s.ID)-8:] + "]"
	}
	return base
}

// syncSlideDocument führt das Dokument der Folie in der Transaktion des Speicherns mit: legt es an oder gibt eine neue
// Revision frei, wenn sich die Einstellungen geändert haben. Eine frei gestaltete Folie behält ihr Dokument unverändert.
func (h *Handler) syncSlideDocument(ctx context.Context, tx pgx.Tx, s *terminalSlide) error {
	st := h.docStore()
	var docID string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(document_id::text, '') FROM terminal_slides WHERE id = $1::uuid`, s.ID).Scan(&docID); err != nil {
		return err
	}
	s.DocumentID = docID
	name := slideDocName(s)
	if docID == "" {
		def := document.SlideLiveDefinition(liveOf(*s))
		if s.Kind == slideKindDokument {
			def = document.SlideFreeDefinition(strings.TrimSpace(s.Title))
		}
		id, err := st.CreateReleasedSlide(ctx, tx, name, def, document.SlideImportNote)
		if err != nil {
			return err
		}
		s.DocumentID = id
		_, err = tx.Exec(ctx, `UPDATE terminal_slides SET document_id = $2::uuid WHERE id = $1::uuid`, s.ID, id)
		return err
	}
	if s.Kind == slideKindDokument {
		_, err := tx.Exec(ctx, `UPDATE documents SET name = $2 WHERE id = $1::uuid AND name <> $2`, docID, name)
		return err
	}
	_, err := st.PublishSlide(ctx, tx, docID, name, document.SlideLiveDefinition(liveOf(*s)), document.SlideChangedNote)
	return err
}

// EnsureSlideDocuments legt für jede Folie ohne Dokument eines an (Live-Objekt über die ganze Fläche der alten Art –
// keine sichtbare Änderung). Wiederholbar und gleichzeitig ausführbar; je Folie eine Transaktion.
func (h *Handler) EnsureSlideDocuments(ctx context.Context) error {
	if h.db == nil {
		return nil
	}
	rows, err := h.db.Query(ctx, `SELECT id::text FROM terminal_slides WHERE document_id IS NULL ORDER BY position, id`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	var failed []error
	for _, id := range ids {
		if err := func() error {
			tx, err := h.db.Begin(ctx)
			if err != nil {
				return err
			}
			defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
			var has bool
			if err := tx.QueryRow(ctx, `SELECT document_id IS NOT NULL FROM terminal_slides WHERE id = $1::uuid FOR UPDATE`, id).Scan(&has); err != nil {
				if err == pgx.ErrNoRows {
					return nil
				}
				return err
			}
			if has {
				return nil
			}
			s, err := scanSlide(tx.QueryRow(ctx, `SELECT `+slideColumns+` FROM terminal_slides WHERE id = $1::uuid`, id))
			if err != nil {
				return err
			}
			if s.Kind == slideKindDokument {
				return nil // frei gestaltete Folien bekommen ihr Dokument beim Anlegen
			}
			if err := validateTerminalSlide(&s); err != nil {
				// Eine unzulässig gewordene alte Folie bleibt ohne Dokument und läuft weiter über ihre Spalten.
				componentLog("terminal").Warn().Str("slide", id).Err(err).Msg("folie ohne dokument: einstellungen ungültig")
				return nil
			}
			if err := h.syncSlideDocument(ctx, tx, &s); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}(); err != nil {
			failed = append(failed, err) // die übrigen Folien bekommen ihr Dokument trotzdem
			componentLog("terminal").Error().Str("slide", id).Err(err).Msg("folie: dokument nicht angelegt")
		}
	}
	return errors.Join(failed...)
}

// slideShowRule: Anzeigezeiten einer Folie (Tabelle doc_show_rules).
func (h *Handler) loadShowRules(ctx context.Context, docIDs []string) (map[string][]document.ShowRule, error) {
	out := map[string][]document.ShowRule{}
	if len(docIDs) == 0 {
		return out, nil
	}
	rows, err := h.db.Query(ctx, `SELECT document_id::text, valid_from, valid_to, weekdays::int[], from_time, to_time
		FROM doc_show_rules WHERE active AND document_id = ANY($1::uuid[])`, docIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var r document.ShowRule
		if err := rows.Scan(&id, &r.ValidFrom, &r.ValidTo, &r.Weekdays, &r.From, &r.To); err != nil {
			return nil, err
		}
		out[id] = append(out[id], r)
	}
	return out, rows.Err()
}

// slideDocs: die Fassung der Folien-Dokumente, die der Bildschirm zeigt.
type slideDocs struct {
	def      map[string]document.Definition
	released map[string]time.Time
	rev      map[string]int // Nummer der freigegebenen Revision (1 = vom System angelegt)
}

func (h *Handler) loadSlideDocs(ctx context.Context, docIDs []string) (slideDocs, error) {
	out := slideDocs{def: map[string]document.Definition{}, released: map[string]time.Time{}, rev: map[string]int{}}
	if len(docIDs) == 0 {
		return out, nil
	}
	rows, err := h.db.Query(ctx, `SELECT d.id::text, r.definition, COALESCE(r.released_at, r.created_at), r.rev
		FROM documents d JOIN document_revisions r ON r.id = d.current_revision_id
		WHERE d.kind = 'slide' AND d.id = ANY($1::uuid[])`, docIDs)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var raw []byte
		var at time.Time
		var rev int
		if err := rows.Scan(&id, &raw, &at, &rev); err != nil {
			return out, err
		}
		def, err := document.Decode(raw)
		if err != nil {
			continue // unlesbare Fassung: die Folie läuft über ihre Spalten
		}
		out.def[id], out.released[id], out.rev[id] = def, at, rev
	}
	return out, rows.Err()
}

// slideDocView: die Folien so, wie der Bildschirm sie zeigt. Aus der freigegebenen Revision kommen die Einstellungen der
// Live-Folien und der Inhalt der frei gestalteten; Anzeigezeiten blenden Folien aus. Mit dem Rückfallschalter
// (forms.fallback.slides) gelten die alten Spalten und keine Anzeigezeiten. Freie Folien ohne lesbares Dokument entfallen.
func (h *Handler) slideDocView(ctx context.Context, slides []terminalSlide, now time.Time) ([]terminalSlide, map[string]document.ScreenDoc, map[string][]document.DataObject, error) {
	screens := map[string]document.ScreenDoc{}
	objs := map[string][]document.DataObject{} // Datenobjekte (Live, Messwert) der frei gestalteten Folien je Folie
	if h.appSetting(ctx, settingFormsFallbackSlides, "0") == "1" {
		out := slides[:0:0]
		for _, s := range slides {
			if s.Kind != slideKindDokument {
				out = append(out, s)
			}
		}
		return out, screens, objs, nil
	}
	var ids []string
	for _, s := range slides {
		if s.DocumentID != "" {
			ids = append(ids, s.DocumentID)
		}
	}
	docs, err := h.loadSlideDocs(ctx, ids)
	if err != nil {
		return nil, nil, nil, err
	}
	rules, err := h.loadShowRules(ctx, ids)
	if err != nil {
		return nil, nil, nil, err
	}
	vars := h.slideScreenVars(ctx, now)
	var out []terminalSlide
	for _, s := range slides {
		if rs := rules[s.DocumentID]; len(rs) > 0 {
			shown := false
			for _, r := range rs {
				if r.Matches(now) {
					shown = true
					break
				}
			}
			if !shown {
				continue
			}
		}
		def, haveDef := docs.def[s.DocumentID]
		if s.Kind == slideKindDokument {
			// Eine neue eigene Folie erscheint erst, wenn jemand sie gestaltet und freigegeben hat (Revision 1 legt das System leer an).
			if !haveDef || docs.rev[s.DocumentID] < 2 {
				continue
			}
			if _, live := def.IsLiveSlide(); live {
				continue
			}
			v := map[string]string{}
			for k, x := range vars {
				v[k] = x
			}
			v["title"], v["doc_name"] = s.Title, s.Title
			screens[s.ID] = document.RenderScreen(def, v)
				if d := def.DataObjects(); len(d) > 0 {
					objs[s.ID] = d
				}
				if d := def.DataObjects(); len(d) > 0 {
					objs[s.ID] = d
				}
			if at := docs.released[s.DocumentID]; at.After(s.UpdatedAt) {
				s.UpdatedAt = at
			}
			out = append(out, s)
			continue
		}
		if haveDef {
			if l, ok := def.IsLiveSlide(); ok && l.Kind == s.Kind {
				c := s
				applyLive(&c, *l)
				// Nur Einstellungen, die die Prüfung der Folien besteht; sonst gelten die Spalten.
				if validateTerminalSlide(&c) == nil {
					c.Image, c.ImageType = nil, s.ImageType
					s = c
				}
			}
		}
		out = append(out, s)
	}
	return out, screens, objs, nil
}

// slideScreenVars: die Platzhalter einer frei gestalteten Folie – keine Daten des Betriebs, nur Firmenzeile und Datum.
func (h *Handler) slideScreenVars(ctx context.Context, now time.Time) map[string]string {
	company := h.branding().AppName
	if cp := h.company(ctx); cp.Name != "" {
		company = cp.Name
	}
	day := now.Format("02.01.2006")
	return map[string]string{"company_line": joinDot(company, day), "today": day, "date": day}
}

// screenJSON für die Anzeige (Zeiger auf ein Dokument im JSON der Folie).
func screenJSON(d document.ScreenDoc) json.RawMessage {
	b, err := json.Marshal(d)
	if err != nil {
		return nil
	}
	return b
}

