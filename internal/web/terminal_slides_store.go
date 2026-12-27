package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Folienspeicher des Infobildschirms (globales Terminal): Tabelle terminal_slides.

// Grenzen der Folien (Spec 6.1).
const (
	slideMinSeconds     = 5
	slideMaxSeconds     = 600
	slideDefaultSeconds = 15
	slideMaxBody        = 2000
	slideMaxTitle       = 200
	slideMaxImageBytes  = 5 * 1024 * 1024
)

// Folienarten.
const (
	slideKindImage     = "image"
	slideKindText      = "text"
	slideKindVorgaenge = "vorgaenge"
	// Statistik- und Dashboard-Folien (Migration 190). Ältere Terminals kennen sie nicht;
	// die PDH-Seite reicht sie deshalb nicht an den Zwischenspeicher weiter.
	slideKindStatsFaults  = "stats_faults"
	slideKindStatsTickets = "stats_tickets"
	slideKindStatsSetup   = "stats_setup"
	slideKindStatsDown    = "stats_downtime" // Stillstände je Grund (Migration 200)
	slideKindGrafana      = "grafana"
	slideKindWebsite      = "website"  // Webseite im abgeschotteten Rahmen (Migration 203)
	slideKindDokument     = "dokument" // frei gestaltete Folie aus dem Dokumenten-Designer (Migration 415)
	slideMaxURL           = 1000
	slideMaxWebsiteURL    = 2048
	slideMaxReloadMinutes = 1440
)

func slideIsStats(kind string) bool {
	return kind == slideKindStatsFaults || kind == slideKindStatsTickets || kind == slideKindStatsSetup || kind == slideKindStatsDown
}

// terminalSlide: eine Folie. Image wird nur von saveTerminalSlide gelesen
// (neues Bild) und nie von Liste oder getTerminalSlide gefüllt.
type terminalSlide struct {
	ID, Kind, Title, Body, ImageType string
	Image                            []byte
	InfraIDs                         []string
	ShowFaults, ShowTickets, Active  bool
	Position, DurationSeconds        int
	StatsDays                        int      // 7 oder 30 (Statistikfolien)
	URL                              string   // Grafana-Adresse (Art grafana) bzw. Webadresse (Art website)
	ReloadMinutes                    int      // Art website: alle n Minuten neu laden, 0 = nie
	PlanRange                        string   // Planungsfolien: today, week, next_week, days
	PlanDays                         int      // Planungsfolien, Zeitraum days: nächste N Tage (1 bis 31)
	DepartmentIDs                    []string // Planungs-, Aufgaben- und Projektfolien: gewählte Abteilungen (leer = alle)
	ShiftPlanID                      string   // Folie „Schichtplan“: ein veröffentlichter Plan, "" = alle (Migration 223)
	TaskRange                        string   // Aufgabenfolie: week, 2w, 4w, 8w, 12w, date
	TaskUntil                        string   // Aufgabenfolie, Zeitraum date: letzter Fälligkeitstag (JJJJ-MM-TT)
	YearMode                         string   // Projektfolie: current, next, rolling
	OnlyActive                       bool     // Projektfolie: nur Projekte mit Status „aktiv“
	ProjectID                        string   // Folie „Meilensteine eines Projekts“ (Migration 508)
	SaverRelease                     bool     // für den Bildschirmschoner freigegeben (Migration 261; Vorgabe aus)
	// SaverKeep: nur das Speichern darf es setzen – der Speichernde hat screensaver.release. Ohne dieses Kennzeichen
	// nimmt jede inhaltliche Änderung die Freigabe zurück (im Zweifel verschließen). Wird nie aus der Datenbank gelesen.
	SaverKeep bool
	// SaverRevoked: Ausgabe von saveTerminalSlide – die Änderung hat eine Freigabe zurückgenommen (aus derselben Anweisung).
	SaverRevoked bool
	UpdatedAt    time.Time
	// DocumentID: das Dokument (Art Folie) dieser Folie (Migration 415).
	DocumentID string
	// Aussehen der Textfolie (Migration 437): "" = Standard (Schwarz, Hellgrau, Systemschrift).
	TextBG, TextFG, TextFont string
}

// errSlideNeedsImage: Bildfolie ohne (vorhandenes) Bild – ein Eingabefehler, kein Datenbankfehler.
var errSlideNeedsImage = errors.New("Die Bildfolie braucht ein Bild")

// errSlideNeedsProject: Meilensteinfolie ohne Projekt.
var errSlideNeedsProject = errors.New("Bitte ein Projekt wählen. Zur Wahl stehen freigegebene Projekte.")

var slideUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// grafanaHostRe: erlaubte Rechnernamen (mit Port) einer vollen Grafana-Adresse; keine Platzhalter,
// Strichpunkte, Zugangsdaten oder IPv6-Klammern.
var grafanaHostRe = regexp.MustCompile(`^[A-Za-z0-9.-]+(:\d+)?$`)

// parseGrafanaSlideURL prüft die Adresse einer Grafana-Folie und liefert den Ursprung für die
// Content-Security-Policy ("" bei einem Pfad auf dem PDH). Erlaubt: ein Pfad unter /grafana/ (nach path.Clean)
// oder eine volle https-Adresse; http nur für localhost und 127.0.0.1.
func parseGrafanaSlideURL(raw string) (origin string, err error) {
	if raw == "" {
		return "", errors.New("Die Grafana-Folie braucht eine Adresse")
	}
	if len(raw) > slideMaxURL {
		return "", fmt.Errorf("Die Adresse darf höchstens %d Zeichen haben", slideMaxURL)
	}
	if strings.ContainsFunc(raw, func(c rune) bool {
		return c <= ' ' || c == 0x7f || c == 0x5c || c == 0x22 || c == 0x27 || c == '<' || c == '>' || c == ';' || c == '*'
	}) {
		return "", errors.New("Ungültige Adresse")
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" {
		return "", errors.New("Ungültige Adresse")
	}
	if u.Scheme == "" && u.Host == "" {
		if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
			return "", errors.New("Ungültige Adresse")
		}
		if !strings.HasPrefix(path.Clean(u.Path), "/grafana/") {
			return "", errors.New("Ein Pfad muss unter /grafana/ liegen")
		}
		return "", nil
	}
	host := u.Hostname()
	if !grafanaHostRe.MatchString(u.Host) || host == "" {
		return "", errors.New("Ungültiger Rechnername in der Adresse")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && (host == "localhost" || host == "127.0.0.1"):
	default:
		return "", errors.New("Die Adresse muss mit https:// beginnen (http nur für localhost)")
	}
	origin = u.Scheme + "://" + host
	if p := u.Port(); p != "" {
		origin += ":" + p
	}
	return origin, nil
}

// validateWebsiteSlideURL prüft die Adresse einer Website-Folie: nur http:// oder https://, höchstens 2048 Zeichen,
// keine Zugangsdaten, keine Steuer- oder Leerzeichen. Gibt den Ursprung für die Content-Security-Policy zurück.
func validateWebsiteSlideURL(raw string) (origin string, err error) {
	if raw == "" {
		return "", errors.New("Die Website-Folie braucht eine Adresse")
	}
	if len(raw) > slideMaxWebsiteURL {
		return "", fmt.Errorf("Die Adresse darf höchstens %d Zeichen haben", slideMaxWebsiteURL)
	}
	if strings.ContainsFunc(raw, func(c rune) bool {
		return c <= ' ' || c == 0x7f || c == 0x5c || c == 0x22 || c == '<' || c == '>'
	}) {
		return "", errors.New("Ungültige Adresse")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" {
		return "", errors.New("Ungültige Adresse")
	}
	if u.User != nil {
		return "", errors.New("Die Adresse darf keine Zugangsdaten enthalten")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("Die Adresse muss mit http:// oder https:// beginnen")
	}
	if !grafanaHostRe.MatchString(u.Host) || u.Hostname() == "" {
		return "", errors.New("Ungültiger Rechnername in der Adresse")
	}
	origin = u.Scheme + "://" + u.Hostname()
	if p := u.Port(); p != "" {
		origin += ":" + p
	}
	return origin, nil
}

func validateGrafanaSlideURL(raw string) error {
	_, err := parseGrafanaSlideURL(raw)
	return err
}

// validateTerminalSlide prüft die Grenzen. Die Bildart wird aus dem Inhalt
// bestimmt (http.DetectContentType), nicht aus Dateiname oder Angabe, und in
// s.ImageType eingetragen. Dauer 0 bedeutet die Vorgabe (15 s).
func validateTerminalSlide(s *terminalSlide) error {
	switch s.Kind {
	case slideKindImage, slideKindText, slideKindVorgaenge, slideKindStatsFaults, slideKindStatsTickets, slideKindStatsSetup, slideKindStatsDown, slideKindGrafana, slideKindWebsite, slideKindDokument,
		slideKindPlanShifts, slideKindPlanAbsences, slideKindPlanDuties, slideKindPlanMaint, slideKindTasks, slideKindProjectsYear, slideKindMilestones:
	default:
		return fmt.Errorf("unbekannte Folienart %q", s.Kind)
	}
	if s.DurationSeconds == 0 {
		s.DurationSeconds = slideDefaultSeconds
	}
	if s.DurationSeconds < slideMinSeconds || s.DurationSeconds > slideMaxSeconds {
		return fmt.Errorf("Die Dauer muss zwischen %d und %d Sekunden liegen", slideMinSeconds, slideMaxSeconds)
	}
	if utf8.RuneCountInString(s.Title) > slideMaxTitle {
		return fmt.Errorf("Der Titel darf höchstens %d Zeichen haben", slideMaxTitle)
	}
	if utf8.RuneCountInString(s.Body) > slideMaxBody {
		return fmt.Errorf("Der Text darf höchstens %d Zeichen haben", slideMaxBody)
	}
	if s.Kind == slideKindText && s.Title == "" && s.Body == "" {
		return errors.New("Die Textfolie braucht einen Titel oder einen Text")
	}
	if err := validateSlideTextStyle(s); err != nil {
		return err
	}
	if len(s.Image) > 0 {
		if len(s.Image) > slideMaxImageBytes {
			return errors.New("Das Bild darf höchstens 5 MB groß sein")
		}
		switch t := http.DetectContentType(s.Image); t {
		case "image/jpeg", "image/png", "image/webp":
			s.ImageType = t
		default:
			return errors.New("Nur Bilder als JPEG, PNG oder WebP sind erlaubt")
		}
	}
	if s.StatsDays == 0 {
		s.StatsDays = 7
	}
	if s.StatsDays != 7 && s.StatsDays != 30 {
		return errors.New("Der Zeitraum der Statistik ist 7 oder 30 Tage")
	}
	s.URL = strings.TrimSpace(s.URL)
	if s.Kind == slideKindGrafana {
		if err := validateGrafanaSlideURL(s.URL); err != nil {
			return err
		}
	} else if s.Kind == slideKindWebsite {
		if _, err := validateWebsiteSlideURL(s.URL); err != nil {
			return err
		}
	} else {
		s.URL = ""
	}
	if s.Kind != slideKindWebsite {
		s.ReloadMinutes = 0
	} else if s.ReloadMinutes < 0 || s.ReloadMinutes > slideMaxReloadMinutes {
		return fmt.Errorf("Das Neuladen alle n Minuten liegt zwischen 0 (nie) und %d", slideMaxReloadMinutes)
	}
	for _, id := range s.InfraIDs {
		if !slideUUIDRe.MatchString(id) {
			return errors.New("Ungültige Anlage")
		}
	}
	if slideIsPlan(s.Kind) {
		if s.PlanRange == "" {
			s.PlanRange = planRangeToday
		}
		if !validPlanRange(s.PlanRange) {
			return errors.New("Ungültiger Zeitraum")
		}
		if s.PlanRange == planRangeDays {
			if s.PlanDays == 0 {
				s.PlanDays = planDefaultDays
			}
			if s.PlanDays < planMinDays || s.PlanDays > planMaxDays {
				return fmt.Errorf("Die Anzahl der Tage liegt zwischen %d und %d", planMinDays, planMaxDays)
			}
		} else {
			s.PlanDays = planDefaultDays
		}
	} else {
		s.PlanRange, s.PlanDays = planRangeToday, planDefaultDays
	}
	if s.Kind != slideKindPlanShifts {
		s.ShiftPlanID = ""
	} else if s.ShiftPlanID != "" {
		if s.ShiftPlanID = normShiftPlanID(s.ShiftPlanID); s.ShiftPlanID == "" {
			return errors.New("Ungültiger Schichtplan")
		}
	}
	if err := validateWorkSlide(s); err != nil {
		return err
	}
	if s.Kind != slideKindMilestones {
		s.ProjectID = ""
	} else if !slideUUIDRe.MatchString(s.ProjectID) {
		return errSlideNeedsProject
	}
	if slideIsPlan(s.Kind) || slideIsWork(s.Kind) {
		if len(s.DepartmentIDs) > planMaxDepts {
			return fmt.Errorf("Bitte höchstens %d Abteilungen wählen", planMaxDepts)
		}
		for _, id := range s.DepartmentIDs {
			if !slideUUIDRe.MatchString(id) {
				return errors.New("Ungültige Abteilung")
			}
		}
	} else {
		s.DepartmentIDs = nil
	}
	return nil
}

const slideColumns = `id::text, position, kind, title, body, image_type, COALESCE(infra_ids, '{}')::text[],
	show_faults, show_tickets, duration_seconds, active, stats_days, url, reload_minutes,
	plan_range, plan_days, COALESCE(department_ids, '{}')::text[], COALESCE(shift_plan_id::text, ''),
	task_range, COALESCE(task_until::text, ''), year_mode, only_active, screensaver_release, updated_at, COALESCE(document_id::text, ''),
		text_bg, text_fg, text_font, COALESCE(project_id::text, '')`

func scanSlide(row pgx.Row) (terminalSlide, error) {
	var s terminalSlide
	err := row.Scan(&s.ID, &s.Position, &s.Kind, &s.Title, &s.Body, &s.ImageType, &s.InfraIDs,
		&s.ShowFaults, &s.ShowTickets, &s.DurationSeconds, &s.Active, &s.StatsDays, &s.URL, &s.ReloadMinutes, &s.PlanRange, &s.PlanDays, &s.DepartmentIDs, &s.ShiftPlanID,
		&s.TaskRange, &s.TaskUntil, &s.YearMode, &s.OnlyActive, &s.SaverRelease, &s.UpdatedAt, &s.DocumentID,
		&s.TextBG, &s.TextFG, &s.TextFont, &s.ProjectID)
	return s, err
}

// listTerminalSlides liefert die Folien in Reihenfolge, ohne Bilddaten.
func (h *Handler) listTerminalSlides(ctx context.Context, activeOnly bool) ([]terminalSlide, error) {
	if h.db == nil {
		return nil, errors.New("keine Datenbank")
	}
	rows, err := h.db.Query(ctx, `SELECT `+slideColumns+` FROM terminal_slides
		WHERE ($1 = false OR active) ORDER BY position, id`, activeOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []terminalSlide
	for rows.Next() {
		s, err := scanSlide(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// getTerminalSlide liefert eine Folie ohne Bilddaten (pgx.ErrNoRows, wenn es sie nicht gibt).
func (h *Handler) getTerminalSlide(ctx context.Context, id string) (terminalSlide, error) {
	if h.db == nil {
		return terminalSlide{}, errors.New("keine Datenbank")
	}
	if !slideUUIDRe.MatchString(id) {
		return terminalSlide{}, pgx.ErrNoRows
	}
	return getTerminalSlideQ(ctx, h.db, id)
}

func getTerminalSlideQ(ctx context.Context, q setupDB, id string) (terminalSlide, error) {
	return scanSlide(q.QueryRow(ctx, `SELECT `+slideColumns+` FROM terminal_slides WHERE id = $1::uuid`, id))
}

// saveTerminalSlide legt eine Folie an (ID leer, ans Ende) oder ändert sie
// (Position bleibt). Ohne neues Bild bleibt das vorhandene erhalten; Folien
// anderer Art als „image“ tragen kein Bild. Eine neue Bildfolie braucht ein Bild.
// Meldet danach allen globalen Terminals „slides“.
func (h *Handler) saveTerminalSlide(ctx context.Context, s *terminalSlide) error {
	if h.db == nil {
		return errors.New("keine Datenbank")
	}
	// Folie und Dokument zusammen: eine Transaktion (Dokumenten-Designer, Migration 415).
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	if err := h.saveTerminalSlideTx(ctx, tx, s); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	h.notifySlideTerminals()
	return nil
}

// saveTerminalSlideTx: prüfen und speichern in der Transaktion des Aufrufers (Seite und
// KI-Zugang); die Terminals benachrichtigt der Aufrufer nach dem Festschreiben.
func (h *Handler) saveTerminalSlideTx(ctx context.Context, tx pgx.Tx, s *terminalSlide) error {
	if err := validateTerminalSlide(s); err != nil {
		return err
	}
	if s.ID == "" && s.Kind == slideKindImage && len(s.Image) == 0 {
		return errSlideNeedsImage
	}
	if s.ShiftPlanID != "" {
		ok, err := h.shiftPlanExists(ctx, s.ShiftPlanID)
		if err != nil {
			return err
		}
		if !ok {
			return errShiftPlanGone
		}
	}
	infra := s.InfraIDs
	if infra == nil {
		infra = []string{}
	}
	depts := s.DepartmentIDs
	if depts == nil {
		depts = []string{}
	}
	var img any
	imgType := s.ImageType
	if s.Kind == slideKindImage && len(s.Image) > 0 {
		img = s.Image
	}
	if s.ID == "" {
		if s.Kind != slideKindImage {
			imgType = ""
		}
		err := tx.QueryRow(ctx, `
			INSERT INTO terminal_slides (position, kind, title, body, image, image_type, infra_ids,
				show_faults, show_tickets, duration_seconds, active, stats_days, url, reload_minutes, plan_range, plan_days, department_ids,
				task_range, task_until, year_mode, only_active, shift_plan_id, text_bg, text_fg, text_font, project_id)
			VALUES ((SELECT COALESCE(MAX(position), 0) + 1 FROM terminal_slides), $1, $2, $3, $4, $5, $6::uuid[], $7, $8, $9, $10, $11, $12, $13, $14, $15, $16::uuid[], $17, NULLIF($18, '')::date, $19, $20, NULLIF($21, '')::uuid, $22, $23, $24, NULLIF($25, '')::uuid)
			RETURNING id::text, position, updated_at`,
			s.Kind, s.Title, s.Body, img, imgType, infra, s.ShowFaults, s.ShowTickets, s.DurationSeconds, s.Active, s.StatsDays, s.URL, s.ReloadMinutes,
			s.PlanRange, s.PlanDays, depts, s.TaskRange, s.TaskUntil, s.YearMode, s.OnlyActive, s.ShiftPlanID, s.TextBG, s.TextFG, s.TextFont, s.ProjectID).
			Scan(&s.ID, &s.Position, &s.UpdatedAt)
		if err != nil {
			return err
		}
	} else {
		if !slideUUIDRe.MatchString(s.ID) {
			return pgx.ErrNoRows
		}
		if s.Kind == slideKindImage && img == nil {
			var has bool
			if err := tx.QueryRow(ctx, `SELECT image IS NOT NULL FROM terminal_slides WHERE id = $1::uuid`, s.ID).Scan(&has); err != nil {
				return err
			}
			if !has {
				return errSlideNeedsImage
			}
		}
		// Bild: andere Art = löschen; image mit neuem Bild = ersetzen; sonst behalten.
		var was, now bool
		err := tx.QueryRow(ctx, `
			UPDATE terminal_slides SET kind = $2, title = $3, body = $4,
				image = CASE WHEN $2 <> 'image' THEN NULL WHEN $5::bytea IS NOT NULL THEN $5::bytea ELSE image END,
				image_type = CASE WHEN $2 <> 'image' THEN '' WHEN $5::bytea IS NOT NULL THEN $6 ELSE image_type END,
				infra_ids = $7::uuid[], show_faults = $8, show_tickets = $9, duration_seconds = $10, active = $11,
				stats_days = $12, url = $13, reload_minutes = $14, plan_range = $15, plan_days = $16, department_ids = $17::uuid[],
				task_range = $18, task_until = NULLIF($19, '')::date, year_mode = $20, only_active = $21, shift_plan_id = NULLIF($22, '')::uuid, text_bg = $24, text_fg = $25, text_font = $26, project_id = NULLIF($27, '')::uuid, updated_at = NOW(),
				-- Freigabe für den Bildschirmschoner: ohne das Recht nimmt jede Änderung am Inhalt sie zurück
				-- (nur „aktiv“ und die Reihenfolge zählen nicht). Die rechten Seiten sehen noch die alten Werte.
				screensaver_release = CASE WHEN $23::boolean THEN screensaver_release
					WHEN kind IS DISTINCT FROM $2 OR title IS DISTINCT FROM $3 OR body IS DISTINCT FROM $4
						OR $5::bytea IS NOT NULL
						OR COALESCE(infra_ids, '{}') IS DISTINCT FROM $7::uuid[]
						OR show_faults IS DISTINCT FROM $8 OR show_tickets IS DISTINCT FROM $9
						OR duration_seconds IS DISTINCT FROM $10
						OR stats_days IS DISTINCT FROM $12 OR url IS DISTINCT FROM $13 OR reload_minutes IS DISTINCT FROM $14
						OR plan_range IS DISTINCT FROM $15 OR plan_days IS DISTINCT FROM $16
						OR COALESCE(department_ids, '{}') IS DISTINCT FROM $17::uuid[]
						OR task_range IS DISTINCT FROM $18 OR task_until IS DISTINCT FROM NULLIF($19, '')::date
						OR year_mode IS DISTINCT FROM $20 OR only_active IS DISTINCT FROM $21
						OR shift_plan_id IS DISTINCT FROM NULLIF($22, '')::uuid
						OR text_bg IS DISTINCT FROM $24 OR text_fg IS DISTINCT FROM $25 OR text_font IS DISTINCT FROM $26
						OR project_id IS DISTINCT FROM NULLIF($27, '')::uuid
					THEN false ELSE screensaver_release END
			FROM (SELECT screensaver_release AS was FROM terminal_slides WHERE id = $1::uuid FOR UPDATE) prev
			WHERE id = $1::uuid
				RETURNING prev.was, screensaver_release`,
			s.ID, s.Kind, s.Title, s.Body, img, imgType, infra, s.ShowFaults, s.ShowTickets, s.DurationSeconds, s.Active, s.StatsDays, s.URL, s.ReloadMinutes,
			s.PlanRange, s.PlanDays, depts, s.TaskRange, s.TaskUntil, s.YearMode, s.OnlyActive, s.ShiftPlanID, s.SaverKeep, s.TextBG, s.TextFG, s.TextFont, s.ProjectID).Scan(&was, &now)
		if errors.Is(err, pgx.ErrNoRows) {
			return pgx.ErrNoRows
		}
		if err != nil {
			return err
		}
		s.SaverRevoked = was && !now
	}
	return h.syncSlideDocument(ctx, tx, s)
}

// deleteTerminalSlide löscht eine Folie (eine fehlende ist kein Fehler).
func (h *Handler) deleteTerminalSlide(ctx context.Context, id string) error {
	if h.db == nil {
		return errors.New("keine Datenbank")
	}
	if !slideUUIDRe.MatchString(id) {
		return nil
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	var docID string
	if err := tx.QueryRow(ctx, `DELETE FROM terminal_slides WHERE id = $1::uuid RETURNING COALESCE(document_id::text, '')`, id).Scan(&docID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	// Das Dokument der Folie geht mit ihr (freigegebene Revisionen nur über diesen Weg, Migration 415).
	if docID != "" {
		if err := h.docStore().PurgeSlideDocument(ctx, tx, docID); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	h.notifySlideTerminals()
	return nil
}

// moveTerminalSlide tauscht die Position mit der Nachbarfolie (delta < 0 nach
// oben, delta > 0 nach unten). An den Rändern passiert nichts.
func (h *Handler) moveTerminalSlide(ctx context.Context, id string, delta int) error {
	if h.db == nil {
		return errors.New("keine Datenbank")
	}
	if delta == 0 || !slideUUIDRe.MatchString(id) {
		return nil
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	// Reihenfolge sperren, damit gleichzeitiges Verschieben nacheinander läuft.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM terminal_slides ORDER BY id FOR UPDATE`); err != nil {
		return err
	}
	var pos int
	if err := tx.QueryRow(ctx, `SELECT position FROM terminal_slides WHERE id = $1::uuid`, id).Scan(&pos); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	q := `SELECT id::text, position FROM terminal_slides WHERE position > $1 ORDER BY position, id LIMIT 1`
	if delta < 0 {
		q = `SELECT id::text, position FROM terminal_slides WHERE position < $1 ORDER BY position DESC, id DESC LIMIT 1`
	}
	var nid string
	var npos int
	if err := tx.QueryRow(ctx, q, pos).Scan(&nid, &npos); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // Rand
		}
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE terminal_slides SET position = CASE WHEN id = $1::uuid THEN $3::int ELSE $4::int END,
		updated_at = NOW() WHERE id IN ($1::uuid, $2::uuid)`, id, nid, npos, pos); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	h.notifySlideTerminals()
	return nil
}

// terminalSlideImage liefert Bilddaten und Bildart (pgx.ErrNoRows, wenn die
// Folie fehlt oder kein Bild hat).
func (h *Handler) terminalSlideImage(ctx context.Context, id string) ([]byte, string, error) {
	if h.db == nil {
		return nil, "", errors.New("keine Datenbank")
	}
	if !slideUUIDRe.MatchString(id) {
		return nil, "", pgx.ErrNoRows
	}
	var data []byte
	var typ string
	if err := h.db.QueryRow(ctx, `SELECT image, image_type FROM terminal_slides WHERE id = $1::uuid AND image IS NOT NULL`, id).
		Scan(&data, &typ); err != nil {
		return nil, "", err
	}
	return data, typ, nil
}

// slidesVersion: Hash über IDs, Änderungszeit und Reihenfolge der aktiven Folien.
func (h *Handler) slidesVersion(ctx context.Context) (string, error) {
	list, err := h.listTerminalSlides(ctx, true)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	for _, s := range list {
		fmt.Fprintf(sum, "%s|%d|%d\n", s.ID, s.UpdatedAt.UnixNano(), s.Position)
	}
	return hex.EncodeToString(sum.Sum(nil))[:16], nil
}

// notifySlideTerminals meldet allen Terminal-Benutzern mit global_screen oder saver_slides, dass sich die Folien geändert haben.
func (h *Handler) notifySlideTerminals() {
	// Jede Änderung an den Folien (Anlegen, Ändern, Löschen, Verschieben, Freigabe) betrifft auch den Schoner.
	h.saverSlidesChanged()
	if h.db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := h.db.Query(ctx, `SELECT ts.user_id::text FROM terminal_settings ts WHERE ts.global_screen OR ts.saver_slides`)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("globale terminals lesen")
		return
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	for _, id := range slices.Compact(ids) {
		h.eventHub().publish(id, "slides")
	}
}
