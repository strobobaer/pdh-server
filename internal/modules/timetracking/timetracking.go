package timetracking

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/archive"
	"pdh/internal/core/timecheck"
	"pdh/pkg/middleware"
	"pdh/pkg/response"
)

// ── Modelle ──────────────────────────────────────────────────

type RefType string

const (
	RefTicket      RefType = "ticket"
	RefFault       RefType = "fault"
	RefProject     RefType = "project"
	RefMaintenance RefType = "maintenance"
	RefProduction  RefType = "production"
	RefTask        RefType = "task"
)

// ValidRef: ist das eine bekannte Vorgangsart?
func ValidRef(t RefType) bool {
	switch t {
	case RefTicket, RefFault, RefProject, RefMaintenance, RefProduction, RefTask:
		return true
	}
	return false
}

type TimeEntry struct {
	ID          string     `json:"id"`
	UserID      string     `json:"user_id"`
	RefType     RefType    `json:"ref_type"`
	RefID       string     `json:"ref_id"`
	Description string     `json:"description"`
	StartedAt   time.Time  `json:"started_at"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	DurationMin *int       `json:"duration_min,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`

	// Kostenstelle (Infrastruktur-Knoten), optional
	InfrastructureID *string `json:"infrastructure_id,omitempty"`

	// Unbestaetigt: von einem Kollegen beim Abschluss eines Vorgangs
	// eingetragen ("wer war dabei"); zaehlt erst nach Bestaetigung.
	Pending     bool   `json:"pending"`
	PendingFrom string `json:"pending_from,omitempty"` // Name des Eintragenden

	// Ziel ohne Vorgang (0.82.64): plant (Anlage), it_asset, other (Sonstiges); NULL bei Vorgangsbuchungen und
	// älteren Einträgen. Solche Einträge haben ref_type production.
	TargetKind *string `json:"target_kind,omitempty"`
	ITAssetID  *string `json:"it_asset_id,omitempty"`

	// Name des gelöschten IT-Assets, zu dem der Vorgang gehörte ("" = nichts gelöscht)
	Gone string `json:"gone_it_asset,omitempty"`

	// Joined
	UserName  string `json:"user_name,omitempty"`
	InfraName string `json:"infra_name,omitempty"`
}

// Zielarten ohne Vorgang.
const (
	TargetPlant   = "plant"
	TargetITAsset = "it_asset"
	TargetOther   = "other"
)

// ValidTarget: ist das eine bekannte Zielart ohne Vorgang?
func ValidTarget(k string) bool {
	return k == TargetPlant || k == TargetITAsset || k == TargetOther
}

// TargetLabel: Kurzname der Zielart für Typ-Spalte und Liste.
func TargetLabel(k string) string {
	switch k {
	case TargetPlant:
		return "Anlage"
	case TargetITAsset:
		return "IT-Asset"
	case TargetOther:
		return "Sonstiges"
	}
	return ""
}

// DisplayTitle: Text einer Buchung für Liste, Zeitstrahl und Export – „Anlage: …“, „IT-Asset: …“, „Sonstiges: …“.
// Ältere Einträge ohne Ziel zeigen unverändert ihre Beschreibung.
func (e *TimeEntry) DisplayTitle() string {
	t := e.title()
	switch {
	case e.Gone == "":
		return t
	case strings.TrimSpace(t) == "":
		return GoneText + " „" + e.Gone + "“"
	}
	return t + " – " + GoneText + " „" + e.Gone + "“"
}

// GoneText: Vermerk an Buchungen, deren Vorgang samt IT-Asset gelöscht ist.
const GoneText = "gelöschtes IT-Asset"

func (e *TimeEntry) title() string {
	if e.TargetKind == nil || !ValidTarget(*e.TargetKind) {
		return e.Description
	}
	pre := TargetLabel(*e.TargetKind) + ": "
	if strings.HasPrefix(e.Description, pre) {
		return e.Description
	}
	if strings.TrimSpace(e.Description) == "" {
		return strings.TrimSuffix(pre, ": ")
	}
	return pre + e.Description
}

// TypeLabel: Wert der Typ-Spalte im Export – bei Zielen ohne Vorgang deren Name, sonst die Art des Bezugs.
func (e *TimeEntry) TypeLabel() string {
	if e.TargetKind != nil && ValidTarget(*e.TargetKind) {
		return TargetLabel(*e.TargetKind)
	}
	return string(e.RefType)
}

// TargetResolver prüft ein Ziel ohne Vorgang (Rechte, Existenz) und füllt RefType, RefID, Beschreibung,
// Anlage und IT-Asset des Eintrags. Rückgabe: HTTP-Status ungleich 0 und Meldung bei Ablehnung.
type TargetResolver func(r *http.Request, in *CreateEntryInput) (int, string)

type CreateEntryInput struct {
	RefType          RefType    `json:"ref_type"`
	RefID            string     `json:"ref_id"`
	Description      string     `json:"description"`
	StartedAt        time.Time  `json:"started_at"`
	EndedAt          *time.Time `json:"ended_at,omitempty"`
	InfrastructureID *string    `json:"infrastructure_id,omitempty"`
	// Optional: Zeit ohne Vorgang (plant, it_asset, other); ohne Angabe verhält sich alles wie bisher.
	TargetKind string  `json:"target_kind,omitempty"`
	ITAssetID  *string `json:"it_asset_id,omitempty"`
}

type StopEntryInput struct {
	EndedAt time.Time `json:"ended_at"`
}

type Summary struct {
	RefType    RefType `json:"ref_type"`
	RefID      string  `json:"ref_id"`
	TotalMin   int     `json:"total_min"`
	TotalHours float64 `json:"total_hours"`
	EntryCount int     `json:"entry_count"`
}

// DayTotal: Summe der erfassten Minuten an einem einzelnen Tag (für Balkendiagramm)
type DayTotal struct {
	Date     string `json:"date"`
	TotalMin int    `json:"total_min"`
}

// CategoryTotal: Summe der erfassten Minuten je Zuordnung (Kostenstelle oder Typ, für Tortendiagramm)
type CategoryTotal struct {
	Label    string `json:"label"`
	TotalMin int    `json:"total_min"`
}

// ── Repository ───────────────────────────────────────────────

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

// Geschrieben wird time_entries nur über timecheck.Writer (Service.StartWith, StopWith, Update,
// Delete); das Repository liest nur.

func (r *Repository) GetByID(ctx context.Context, id string) (*TimeEntry, error) {
	return getEntry(ctx, r.db, id)
}

// getEntry liest eine Buchung über Pool oder Transaktion.
func getEntry(ctx context.Context, q timecheck.Querier, id string) (*TimeEntry, error) {
	e := &TimeEntry{}
	err := q.QueryRow(ctx, `
		SELECT te.id, te.user_id, te.ref_type, te.ref_id, COALESCE(te.description, ''),
		       te.started_at, te.ended_at, te.duration_min, te.created_at,
		       te.infrastructure_id, COALESCE(i.name, ''),
		       u.first_name || ' ' || u.last_name,
		       te.pending, COALESCE(pf.first_name || ' ' || pf.last_name, ''), te.target_kind, te.it_asset_id, COALESCE(te.gone_label, '')
		FROM time_entries te
		JOIN users u ON te.user_id = u.id
		LEFT JOIN infrastructure i ON te.infrastructure_id = i.id
		LEFT JOIN users pf ON pf.id = te.pending_from
		WHERE te.id = $1`, id).Scan(
		&e.ID, &e.UserID, &e.RefType, &e.RefID, &e.Description,
		&e.StartedAt, &e.EndedAt, &e.DurationMin, &e.CreatedAt,
		&e.InfrastructureID, &e.InfraName, &e.UserName, &e.Pending, &e.PendingFrom, &e.TargetKind, &e.ITAssetID, &e.Gone,
	)
	return e, err
}

func (r *Repository) ListByUser(ctx context.Context, userID, from, to string) ([]*TimeEntry, error) {
	rows, err := r.db.Query(ctx, `
		SELECT te.id, te.user_id, te.ref_type, te.ref_id, COALESCE(te.description, ''),
		       te.started_at, te.ended_at, te.duration_min, te.created_at,
		       te.infrastructure_id, COALESCE(i.name, ''),
		       te.pending, COALESCE(pf.first_name || ' ' || pf.last_name, ''), te.target_kind, te.it_asset_id, COALESCE(te.gone_label, '')
		FROM time_entries te
		LEFT JOIN infrastructure i ON te.infrastructure_id = i.id
		LEFT JOIN users pf ON pf.id = te.pending_from
		WHERE te.user_id=$1 AND te.started_at::date BETWEEN $2 AND $3
		ORDER BY te.started_at DESC`,
		userID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []*TimeEntry
	for rows.Next() {
		e := &TimeEntry{}
		rows.Scan(&e.ID, &e.UserID, &e.RefType, &e.RefID, &e.Description,
			&e.StartedAt, &e.EndedAt, &e.DurationMin, &e.CreatedAt,
			&e.InfrastructureID, &e.InfraName, &e.Pending, &e.PendingFrom, &e.TargetKind, &e.ITAssetID, &e.Gone)
		entries = append(entries, e)
	}
	return entries, nil
}

// ListPending: unbestaetigte Eintraege eines Nutzers (von Kollegen beim
// Abschluss eines Vorgangs eingetragen), unabhaengig vom Zeitraum.
func (r *Repository) ListPending(ctx context.Context, userID string) ([]*TimeEntry, error) {
	return r.listOpen(ctx, userID, "te.pending")
}

// ListTextOpen: eigene Buchungen vom Team-Gerät, zu denen der Text noch fehlt, unabhängig vom Zeitraum.
func (r *Repository) ListTextOpen(ctx context.Context, userID string) ([]*TimeEntry, error) {
	return r.listOpen(ctx, userID, "te.text_open")
}

func (r *Repository) listOpen(ctx context.Context, userID, cond string) ([]*TimeEntry, error) {
	rows, err := r.db.Query(ctx, `
		SELECT te.id, te.user_id, te.ref_type, te.ref_id, COALESCE(te.description, ''),
		       te.started_at, te.ended_at, te.duration_min, te.created_at,
		       te.infrastructure_id, COALESCE(i.name, ''),
		       te.pending, COALESCE(pf.first_name || ' ' || pf.last_name, ''), te.target_kind, te.it_asset_id, COALESCE(te.gone_label, '')
		FROM time_entries te
		LEFT JOIN infrastructure i ON te.infrastructure_id = i.id
		LEFT JOIN users pf ON pf.id = te.pending_from
		WHERE te.user_id=$1 AND `+cond+`
		ORDER BY te.started_at DESC LIMIT 200`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []*TimeEntry
	for rows.Next() {
		e := &TimeEntry{}
		if err := rows.Scan(&e.ID, &e.UserID, &e.RefType, &e.RefID, &e.Description,
			&e.StartedAt, &e.EndedAt, &e.DurationMin, &e.CreatedAt,
			&e.InfrastructureID, &e.InfraName, &e.Pending, &e.PendingFrom, &e.TargetKind, &e.ITAssetID, &e.Gone); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// ListAll: alle Zeiteintraege aller Nutzer im Zeitraum (nur fuer Admin/Manager-Ansicht).
func (r *Repository) ListAll(ctx context.Context, from, to string) ([]*TimeEntry, error) {
	rows, err := r.db.Query(ctx, `
		SELECT te.id, te.user_id, te.ref_type, te.ref_id, COALESCE(te.description, ''),
		       te.started_at, te.ended_at, te.duration_min, te.created_at,
		       te.infrastructure_id, COALESCE(i.name, ''),
		       u.first_name || ' ' || u.last_name,
		       te.pending, COALESCE(pf.first_name || ' ' || pf.last_name, ''), te.target_kind, te.it_asset_id, COALESCE(te.gone_label, '')
		FROM time_entries te
		JOIN users u ON te.user_id = u.id
		LEFT JOIN infrastructure i ON te.infrastructure_id = i.id
		LEFT JOIN users pf ON pf.id = te.pending_from
		WHERE te.started_at::date BETWEEN $1 AND $2
		ORDER BY te.started_at DESC`,
		from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []*TimeEntry
	for rows.Next() {
		e := &TimeEntry{}
		if err := rows.Scan(&e.ID, &e.UserID, &e.RefType, &e.RefID, &e.Description,
			&e.StartedAt, &e.EndedAt, &e.DurationMin, &e.CreatedAt,
			&e.InfrastructureID, &e.InfraName, &e.UserName, &e.Pending, &e.PendingFrom, &e.TargetKind, &e.ITAssetID, &e.Gone); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// ListByUserIDs: Zeiteintraege mehrerer Nutzer im Zeitraum - fuer
// Vorgesetzte, die (ohne volle Admin/Manager-Rolle) die Zeiten ihrer
// direkten und indirekten Unteruser auswerten duerfen.
func (r *Repository) ListByUserIDs(ctx context.Context, userIDs []string, from, to string) ([]*TimeEntry, error) {
	if len(userIDs) == 0 {
		return nil, nil
	}
	rows, err := r.db.Query(ctx, `
		SELECT te.id, te.user_id, te.ref_type, te.ref_id, COALESCE(te.description, ''),
		       te.started_at, te.ended_at, te.duration_min, te.created_at,
		       te.infrastructure_id, COALESCE(i.name, ''),
		       u.first_name || ' ' || u.last_name,
		       te.pending, COALESCE(pf.first_name || ' ' || pf.last_name, ''), te.target_kind, te.it_asset_id, COALESCE(te.gone_label, '')
		FROM time_entries te
		JOIN users u ON te.user_id = u.id
		LEFT JOIN infrastructure i ON te.infrastructure_id = i.id
		LEFT JOIN users pf ON pf.id = te.pending_from
		WHERE te.user_id = ANY($1) AND te.started_at::date BETWEEN $2 AND $3
		ORDER BY te.started_at DESC`,
		userIDs, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []*TimeEntry
	for rows.Next() {
		e := &TimeEntry{}
		if err := rows.Scan(&e.ID, &e.UserID, &e.RefType, &e.RefID, &e.Description,
			&e.StartedAt, &e.EndedAt, &e.DurationMin, &e.CreatedAt,
			&e.InfrastructureID, &e.InfraName, &e.UserName, &e.Pending, &e.PendingFrom, &e.TargetKind, &e.ITAssetID, &e.Gone); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// UpdateEntryInput: Felder, die bei einer manuellen Korrektur geaendert werden koennen.
type UpdateEntryInput struct {
	Description string     `json:"description"`
	StartedAt   time.Time  `json:"started_at"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
}

func (r *Repository) ListByRef(ctx context.Context, refType RefType, refID string) ([]*TimeEntry, error) {
	rows, err := r.db.Query(ctx, `
		SELECT te.id, te.user_id, te.ref_type, te.ref_id, COALESCE(te.description, ''),
		       te.started_at, te.ended_at, te.duration_min, te.created_at,
		       te.infrastructure_id, COALESCE(i.name, ''),
		       u.first_name || ' ' || u.last_name,
		       te.pending, COALESCE(pf.first_name || ' ' || pf.last_name, ''), te.target_kind, te.it_asset_id, COALESCE(te.gone_label, '')
		FROM time_entries te
		JOIN users u ON te.user_id = u.id
		LEFT JOIN infrastructure i ON te.infrastructure_id = i.id
		LEFT JOIN users pf ON pf.id = te.pending_from
		WHERE te.ref_type=$1 AND te.ref_id=$2
		ORDER BY te.started_at DESC`,
		refType, refID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []*TimeEntry
	for rows.Next() {
		e := &TimeEntry{}
		rows.Scan(&e.ID, &e.UserID, &e.RefType, &e.RefID, &e.Description,
			&e.StartedAt, &e.EndedAt, &e.DurationMin, &e.CreatedAt,
			&e.InfrastructureID, &e.InfraName, &e.UserName, &e.Pending, &e.PendingFrom, &e.TargetKind, &e.ITAssetID, &e.Gone)
		entries = append(entries, e)
	}
	return entries, nil
}

func (r *Repository) GetRunning(ctx context.Context, userID string) (*TimeEntry, error) {
	e := &TimeEntry{}
	err := r.db.QueryRow(ctx, `
		SELECT id, user_id, ref_type, ref_id, COALESCE(description, ''), started_at, created_at, target_kind, it_asset_id
		FROM time_entries
		WHERE user_id=$1 AND ended_at IS NULL
		ORDER BY started_at DESC LIMIT 1`, userID).Scan(
		&e.ID, &e.UserID, &e.RefType, &e.RefID, &e.Description,
		&e.StartedAt, &e.CreatedAt, &e.TargetKind, &e.ITAssetID,
	)
	if err != nil {
		return nil, err
	}
	return e, nil
}

func (r *Repository) Summary(ctx context.Context, userID, from, to string) ([]*Summary, error) {
	rows, err := r.db.Query(ctx, `
		SELECT ref_type, ref_id,
		       COALESCE(SUM(duration_min), 0) AS total_min,
		       COUNT(*) AS entry_count
		FROM time_entries
		WHERE user_id=$1
		  AND started_at::date BETWEEN $2 AND $3
		  AND ended_at IS NOT NULL AND NOT pending
		GROUP BY ref_type, ref_id
		ORDER BY total_min DESC`,
		userID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var summaries []*Summary
	for rows.Next() {
		s := &Summary{}
		rows.Scan(&s.RefType, &s.RefID, &s.TotalMin, &s.EntryCount)
		s.TotalHours = float64(s.TotalMin) / 60.0
		summaries = append(summaries, s)
	}
	return summaries, nil
}

// MonthlyByDay: Summe der Minuten je Tag im angegebenen Zeitraum (für Balkendiagramm)
func (r *Repository) MonthlyByDay(ctx context.Context, userID, from, to string) ([]*DayTotal, error) {
	rows, err := r.db.Query(ctx, `
		SELECT started_at::date::text AS day, COALESCE(SUM(duration_min), 0) AS total_min
		FROM time_entries
		WHERE user_id=$1 AND started_at::date BETWEEN $2 AND $3 AND ended_at IS NOT NULL AND NOT pending
		GROUP BY started_at::date
		ORDER BY started_at::date`,
		userID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var days []*DayTotal
	for rows.Next() {
		d := &DayTotal{}
		if err := rows.Scan(&d.Date, &d.TotalMin); err != nil {
			return nil, err
		}
		days = append(days, d)
	}
	return days, nil
}

// MonthlyByCategory: Summe der Minuten je Zuordnung (Kostenstelle falls gesetzt,
// sonst Typ-Label) im angegebenen Zeitraum (für Tortendiagramm)
func (r *Repository) MonthlyByCategory(ctx context.Context, userID, from, to string) ([]*CategoryTotal, error) {
	rows, err := r.db.Query(ctx, `
		SELECT COALESCE(NULLIF(i.name, ''), CASE te.ref_type
				WHEN 'ticket' THEN 'Ticket'
				WHEN 'fault' THEN 'Störung'
				WHEN 'maintenance' THEN 'Wartung'
				WHEN 'production' THEN CASE te.target_kind WHEN 'it_asset' THEN 'IT-Asset' WHEN 'plant' THEN 'Anlage' ELSE 'Sonstiges' END
				ELSE te.ref_type::text
			END) AS label,
			COALESCE(SUM(te.duration_min), 0) AS total_min
		FROM time_entries te
		LEFT JOIN infrastructure i ON te.infrastructure_id = i.id
		WHERE te.user_id=$1 AND te.started_at::date BETWEEN $2 AND $3 AND te.ended_at IS NOT NULL AND NOT te.pending
		GROUP BY label
		ORDER BY total_min DESC`,
		userID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var cats []*CategoryTotal
	for rows.Next() {
		c := &CategoryTotal{}
		if err := rows.Scan(&c.Label, &c.TotalMin); err != nil {
			return nil, err
		}
		cats = append(cats, c)
	}
	return cats, nil
}

// ErrEntryNotFound: keine (eigene) Zeitbuchung mit dieser Kennung.
var ErrEntryNotFound = errors.New("eintrag nicht gefunden oder keine berechtigung")

// ── Service ──────────────────────────────────────────────────

type Service struct {
	repo *Repository
	// writable: darf auf den Vorgang (noch) gebucht werden? nil = immer; sonst der
	// Fehler (z. B. archive.ErrArchived) – gesetzt vom Web (archive_guard.go).
	writable func(ctx context.Context, refType, refID string) error
	// w: die eine Schreibstelle für time_entries (internal/core/timecheck)
	w *timecheck.Writer
	// workStop: beendet beim Start einer Zeit die laufende Arbeit am Terminal (gesetzt vom Web)
	workStop WorkStopper
}

// WorkStopper beendet beim Start einer Zeit in derselben Transaktion die laufende Arbeit der
// Person am Terminal. stopped nil = es lief keine. afterCommit (darf nil sein) läuft erst nach dem
// erfolgreichen Commit – dort Seiteneffekte außerhalb der Datenbank.
type WorkStopper func(ctx context.Context, tx pgx.Tx, userID string, at time.Time) (stopped *timecheck.Stopped, afterCommit func(), err error)

func NewService(repo *Repository) *Service {
	s := &Service{repo: repo}
	if repo != nil {
		s.w = timecheck.New(repo.db)
	}
	return s
}

// Writer: die Schreibstelle der Zeiterfassung (aus dem Pool des Repository).
func (s *Service) Writer() *timecheck.Writer { return s.w }

// SetWorkStopper verbindet das Beenden der Terminal-Arbeit beim Start einer Zeit (vor dem ersten Gebrauch).
func (s *Service) SetWorkStopper(f WorkStopper) { s.workStop = f }

// SetRecordGuard verbindet die Prüfung „Vorgang änderbar“ (archivierte Vorgänge nehmen
// keine neuen Zeitbuchungen an). Gilt für Start (Web und Schnittstelle).
func (s *Service) SetRecordGuard(f func(ctx context.Context, refType, refID string) error) {
	s.writable = f
}

// NoticeRunning: Antwort, wenn dieselbe Zeit schon läuft (Entscheidung 4).
const NoticeRunning = "Die Zeit läuft schon."

func (s *Service) Start(ctx context.Context, in *CreateEntryInput, userID string) (*TimeEntry, error) {
	e, _, err := s.StartWith(ctx, in, userID, timecheck.Opts{})
	return e, err
}

// StartWith legt eine Zeit über die Schreibstelle an. Ohne Ende (Start): Läuft für die Person schon
// eine Zeit mit gleichem ref_type, ref_id und target_kind, kommt diese zurück (Result.Running, nichts
// geschrieben, nichts beendet). Sonst enden die laufenden Zeiten der Person jetzt (StopRunning,
// vergessene nur bis zur Regelarbeitszeit), dann die Arbeit am Terminal (WorkStopper), danach wird
// angelegt. Mit Ende (manuell): nur anlegen. Modus aus o (Vorgabe Strict: Überschneidung →
// *database.Refusal). Alles in einer Transaktion: lehnt etwas ab, bleibt nichts beendet.
func (s *Service) StartWith(ctx context.Context, in *CreateEntryInput, userID string, o timecheck.Opts) (*TimeEntry, timecheck.Result, error) {
	if s.writable != nil && in != nil && in.RefID != "" {
		if err := s.writable(ctx, string(in.RefType), in.RefID); err != nil {
			return nil, timecheck.Result{}, err
		}
	}
	ent := timecheck.Entry{
		UserID:      userID,
		RefType:     string(in.RefType),
		RefID:       in.RefID,
		Description: in.Description,
		StartedAt:   in.StartedAt,
		EndedAt:     in.EndedAt,
		TargetKind:  in.TargetKind,
	}
	if in.InfrastructureID != nil {
		ent.InfrastructureID = *in.InfrastructureID
	}
	if in.ITAssetID != nil {
		ent.ITAssetID = *in.ITAssetID
	}
	// ohne Beginn: jetzt – beim Start derselbe Zeitpunkt, an dem die laufenden Zeiten enden
	// (sonst begänne die neue Zeit vor deren Ende und überschnitte sich mit ihnen)
	startNow := ent.StartedAt.IsZero()
	if startNow {
		ent.StartedAt = time.Now()
	}
	// Eingabe zuerst prüfen – auch der Zweig „die Zeit läuft schon“ darf eine unzulässige Eingabe nicht
	// stillschweigend übergehen.
	if err := timecheck.Validate(ent.StartedAt, ent.EndedAt); err != nil {
		return nil, timecheck.Result{}, err
	}
	o.StopRunning = false // beendet wird hier selbst (StopRunning jetzt, dann WorkStopper)
	var (
		out   *TimeEntry
		res   timecheck.Result
		after []func()
	)
	err := s.w.InTx(ctx, func(tx pgx.Tx) error {
		out, res, after = nil, timecheck.Result{}, nil // InTx wiederholt nie; frisch, damit nach einem Fehler nichts Halbes bleibt
		var stopped []timecheck.Stopped
		if ent.EndedAt == nil {
			if err := timecheck.Lock(ctx, tx, userID); err != nil {
				return err
			}
			var runID string
			err := tx.QueryRow(ctx, `SELECT id::text FROM time_entries
				WHERE user_id = $1::uuid AND ended_at IS NULL AND ref_type::text = $2 AND ref_id::text = $3
				  AND target_kind IS NOT DISTINCT FROM NULLIF($4::text, '')
				ORDER BY started_at DESC, id DESC LIMIT 1 FOR UPDATE`, userID, ent.RefType, strings.ToLower(ent.RefID), ent.TargetKind).Scan(&runID)
			switch {
			case err == nil: // dieselbe Zeit läuft schon: nichts schreiben, nichts beenden
				e, err := getEntry(ctx, tx, runID)
				if err != nil {
					return err
				}
				out = e
				res = timecheck.Result{ID: runID, StartedAt: e.StartedAt, Running: true}
				return nil
			case !errors.Is(err, pgx.ErrNoRows):
				return err
			}
			now := time.Now()
			if startNow {
				ent.StartedAt = now
			}
			st, err := s.w.StopRunning(ctx, tx, userID, now)
			if err != nil {
				return err
			}
			stopped = st
			if s.workStop != nil {
				ws, ac, err := s.workStop(ctx, tx, userID, now)
				if err != nil {
					return err
				}
				if ws != nil {
					stopped = append(stopped, *ws)
				}
				if ac != nil {
					after = append(after, ac)
				}
			}
		}
		r, err := s.w.Create(ctx, tx, ent, o)
		if err != nil {
			return err
		}
		r.Stopped = append(stopped, r.Stopped...)
		res = r
		if r.Skipped { // nur im Modus FitGap: nichts gebucht
			return nil
		}
		out, err = getEntry(ctx, tx, r.ID)
		return err
	})
	if err != nil {
		return nil, timecheck.Result{}, err
	}
	for _, f := range after {
		f()
	}
	return out, res, nil
}

// Stop beendet eine eigene laufende Zeit (endedAt leer = jetzt), volle Dauer.
func (s *Service) Stop(ctx context.Context, id, userID string, endedAt time.Time) error {
	_, err := s.StopWith(ctx, id, userID, endedAt)
	return err
}

// StopWith beendet eine eigene laufende Zeit von Hand bei at (leer = jetzt): volle Dauer, auf die
// freie Lücke gekürzt (timecheck.Writer.Stop). Fremde oder unbekannte Zeit → ErrEntryNotFound,
// schon beendet → timecheck.ErrNotRunning.
func (s *Service) StopWith(ctx context.Context, id, userID string, at time.Time) (timecheck.Result, error) {
	if at.IsZero() {
		at = time.Now()
	}
	var res timecheck.Result
	err := s.w.InTx(ctx, func(tx pgx.Tx) error {
		var err error
		res, err = s.w.Stop(ctx, tx, id, userID, at)
		return err
	})
	if err != nil {
		return timecheck.Result{}, notFound(err)
	}
	return res, nil
}

// notFound: timecheck.ErrNotFound heißt hier ErrEntryNotFound (gleicher Satz wie bisher).
func notFound(err error) error {
	if errors.Is(err, timecheck.ErrNotFound) {
		return ErrEntryNotFound
	}
	return err
}

// owner: isAdmin darf fremde Buchungen ändern und löschen (leer = jede Person).
func owner(userID string, isAdmin bool) string {
	if isAdmin {
		return ""
	}
	return userID
}

func (s *Service) GetRunning(ctx context.Context, userID string) (*TimeEntry, error) {
	return s.repo.GetRunning(ctx, userID)
}

func (s *Service) ListByUser(ctx context.Context, userID, from, to string) ([]*TimeEntry, error) {
	if from == "" {
		from = time.Now().AddDate(0, -1, 0).Format("2006-01-02")
	}
	if to == "" {
		to = time.Now().Format("2006-01-02")
	}
	return s.repo.ListByUser(ctx, userID, from, to)
}

func (s *Service) ListByRef(ctx context.Context, refType RefType, refID string) ([]*TimeEntry, error) {
	return s.repo.ListByRef(ctx, refType, refID)
}

func (s *Service) Summary(ctx context.Context, userID, from, to string) ([]*Summary, error) {
	if from == "" {
		from = time.Now().AddDate(0, -1, 0).Format("2006-01-02")
	}
	if to == "" {
		to = time.Now().Format("2006-01-02")
	}
	return s.repo.Summary(ctx, userID, from, to)
}

// monthRange liefert den ersten und letzten Tag eines Kalendermonats als "2006-01-02"-Strings.
func monthRange(year, month int) (string, string) {
	first := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.Local)
	last := first.AddDate(0, 1, -1)
	return first.Format("2006-01-02"), last.Format("2006-01-02")
}

func (s *Service) MonthlyByDay(ctx context.Context, userID string, year, month int) ([]*DayTotal, error) {
	from, to := monthRange(year, month)
	return s.repo.MonthlyByDay(ctx, userID, from, to)
}

func (s *Service) MonthlyByCategory(ctx context.Context, userID string, year, month int) ([]*CategoryTotal, error) {
	from, to := monthRange(year, month)
	return s.repo.MonthlyByCategory(ctx, userID, from, to)
}

func (s *Service) ExportMonth(ctx context.Context, userID string, year, month int) ([]*TimeEntry, error) {
	from, to := monthRange(year, month)
	all, err := s.repo.ListByUser(ctx, userID, from, to)
	// unbestaetigte Eintraege gehoeren (noch) nicht in den Export
	var out []*TimeEntry
	for _, e := range all {
		if !e.Pending {
			out = append(out, e)
		}
	}
	return out, err
}

func (s *Service) ListTextOpen(ctx context.Context, userID string) ([]*TimeEntry, error) {
	return s.repo.ListTextOpen(ctx, userID)
}

func (s *Service) ListPending(ctx context.Context, userID string) ([]*TimeEntry, error) {
	return s.repo.ListPending(ctx, userID)
}

// Delete löscht eine Buchung über die Schreibstelle; isAdmin=true auch fremde.
func (s *Service) Delete(ctx context.Context, id, userID string, isAdmin bool) error {
	err := s.w.InTx(ctx, func(tx pgx.Tx) error {
		_, err := s.w.Delete(ctx, tx, id, owner(userID, isAdmin))
		return err
	})
	return notFound(err)
}

func (s *Service) ListAll(ctx context.Context, from, to string) ([]*TimeEntry, error) {
	return s.repo.ListAll(ctx, from, to)
}

func (s *Service) ListByUserIDs(ctx context.Context, userIDs []string, from, to string) ([]*TimeEntry, error) {
	return s.repo.ListByUserIDs(ctx, userIDs, from, to)
}

// Update ändert Beschreibung (leer = unverändert), Beginn und Ende über die Schreibstelle (Strict:
// eine geänderte Zeit wird geprüft). isAdmin=true erlaubt das Bearbeiten fremder Einträge.
func (s *Service) Update(ctx context.Context, id, userID string, isAdmin bool, in *UpdateEntryInput) error {
	c := timecheck.Change{StartedAt: in.StartedAt, EndedAt: in.EndedAt}
	if in.Description != "" {
		d := in.Description
		c.Description = &d
	}
	err := s.w.InTx(ctx, func(tx pgx.Tx) error {
		_, err := s.w.Change(ctx, tx, id, owner(userID, isAdmin), c, timecheck.Opts{ActorID: userID})
		return err
	})
	return notFound(err)
}

// ── Handler ──────────────────────────────────────────────────

type Handler struct {
	svc *Service
	can func(r *http.Request, perm string) bool
	// resolve prüft Ziele ohne Vorgang (target_kind); nil = nicht unterstützt
	resolve TargetResolver
	// DeleteOther löscht eine fremde Zeitbuchung, wenn die Person es in der Abteilung der Buchung darf
	// (gesetzt von internal/web, prüft und löscht im selben Stand). status 0 = gelöscht, sonst Code und
	// Grund. Ohne sie lassen sich nur eigene Buchungen löschen.
	DeleteOther func(r *http.Request, id string) (status int, err error)
	// DeleteOwnAllowed und StartAllowed: Monatsgrenze der Zeitkorrektur (internal/web).
	// status 0 = erlaubt, sonst Code und Grund.
	DeleteOwnAllowed func(r *http.Request, id string) (status int, err error)
	// ExportName: Anlagenname im Export für die anfragende Person (Anlagen im Bau, gesetzt von internal/web).
	ExportName func(r *http.Request, infraID, name string) string
	// MaskEntries: Titel nicht sichtbarer Vorgänge in unbestätigten Vorschlägen (gesetzt von internal/web).
	MaskEntries  func(r *http.Request, entries []*TimeEntry)
	StartAllowed func(r *http.Request, started time.Time) (status int, err error)
	// RefAllowed prüft den Vorgang einer Buchung (ref_type, ref_id): Sicht wie in der Oberfläche (internal/web).
	RefAllowed TargetResolver
}

func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// SetPermChecker verbindet den Handler mit Rollen & Rechte.
func (h *Handler) SetPermChecker(f func(r *http.Request, perm string) bool) { h.can = f }

// SetTargetResolver verbindet die Prüfung von Zielen ohne Vorgang (Anlage, IT-Asset, Sonstiges).
func (h *Handler) SetTargetResolver(f TargetResolver) { h.resolve = f }

// viewAll: Zeiten anderer sehen und bearbeiten (Recht timetracking.view_all;
// ohne Prüfer wie früher nur admin und manager).
func (h *Handler) viewAll(r *http.Request) bool {
	if h.can != nil {
		return h.can(r, "timetracking.view_all")
	}
	role, _ := r.Context().Value(middleware.RoleKey).(string)
	return role == "admin" || role == "manager"
}

func (h *Handler) Routes(jwtSecret string) chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.Auth(jwtSecret))

	r.Post("/", h.Start)
	r.Get("/", h.List)
	r.Get("/running", h.GetRunning)
	r.Get("/summary", h.Summary)
	r.Get("/monthly/days", h.MonthlyByDay)
	r.Get("/monthly/categories", h.MonthlyByCategory)
	r.Get("/export.csv", h.ExportCSV)
	r.Post("/{id}/stop", h.Stop)
	r.Delete("/{id}", h.Delete)
	r.Get("/ref/{type}/{id}", h.ListByRef)

	return r
}

// checkRef: Buchung auf einen Vorgang – Art und Kennung müssen stimmen, sonst Ablehnung mit Feld statt
// eines Fehlers der Datenbank.
func checkRef(in *CreateEntryInput) error {
	if !ValidRef(in.RefType) {
		return &response.FieldError{Field: "ref_type", Text: "Diese Zeitart gibt es nicht (erlaubt: ticket, fault, project, maintenance, production, task)"}
	}
	if _, err := uuid.Parse(in.RefID); err != nil {
		return &response.FieldError{Field: "ref_id", Text: "Bitte den Vorgang angeben"}
	}
	return nil
}

func (h *Handler) Start(w http.ResponseWriter, r *http.Request) {
	var in CreateEntryInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	if h.StartAllowed != nil {
		if code, err := h.StartAllowed(r, in.StartedAt); code != 0 {
			response.Fail(w, code, err)
			return
		}
	}
	if in.TargetKind != "" { // Zeit ohne Vorgang: Anlage, IT-Asset oder Sonstiges
		if !ValidTarget(in.TargetKind) {
			response.Error(w, 400, "target_kind: erlaubt sind plant, it_asset, other")
			return
		}
		if h.resolve == nil {
			response.Error(w, 400, "Zeit ohne Vorgang wird hier nicht unterstützt")
			return
		}
		if code, msg := h.resolve(r, &in); code != 0 {
			response.Error(w, code, msg)
			return
		}
	} else if in.ITAssetID != nil {
		response.Error(w, 400, "it_asset_id gehört zu target_kind it_asset")
		return
	} else if err := checkRef(&in); err != nil {
		response.Fail(w, http.StatusBadRequest, err)
		return
	} else if h.RefAllowed != nil {
		if code, msg := h.RefAllowed(r, &in); code != 0 {
			response.Error(w, code, msg)
			return
		}
	}
	e, res, err := h.svc.StartWith(r.Context(), &in, userID, timecheck.Opts{})
	if errors.Is(err, archive.ErrArchived) {
		response.Error(w, http.StatusLocked, err.Error())
		return
	}
	if err != nil { // Ablehnung (Überschneidung, Zukunft, Ende vor Beginn) → 409 mit dem Satz
		response.Fail(w, http.StatusInternalServerError, err)
		return
	}
	out := startResponse{TimeEntry: e, Stopped: stoppedOut(res.Stopped)}
	if res.Running {
		out.Notice = NoticeRunning
		response.JSON(w, http.StatusOK, out)
		return
	}
	response.JSON(w, http.StatusCreated, out)
}

// startResponse: die Buchung wie bisher, dazu die beim Start beendeten Zeiten und ein Hinweis.
type startResponse struct {
	*TimeEntry
	Notice  string        `json:"notice,omitempty"`
	Stopped []stoppedJSON `json:"stopped,omitempty"`
}

// stoppedJSON: eine beim Start beendete Zeit; stale = vergessen, nur bis zur Regelarbeitszeit gebucht;
// skipped = mit 0 Minuten beendet, die Strecke war schon anders gebucht (neu in Zeit 1, abwärtsverträglich).
// work = laufende Arbeit am Terminal: id ist dann die Kennung der dabei angelegten Zeitbuchung (fehlt ohne
// Buchung), nie die der Sitzung; stale = vergessen, ohne Buchung beendet.
type stoppedJSON struct {
	ID      string `json:"id,omitempty"`
	Minutes int    `json:"minutes"`
	Stale   bool   `json:"stale"`
	Skipped bool   `json:"skipped"`
	Work    bool   `json:"work,omitempty"`
}

// stoppedOut: die beendeten Zeiten für die Antwort (nil ohne).
func stoppedOut(list []timecheck.Stopped) []stoppedJSON {
	var out []stoppedJSON
	for _, st := range list {
		out = append(out, stoppedJSON{ID: st.ID, Minutes: st.Minutes, Stale: st.Stale, Skipped: st.Skipped, Work: st.Work})
	}
	return out
}

func (h *Handler) Stop(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in StopEntryInput
	// leerer Körper: Stopp jetzt; ein Körper, der sich nicht lesen lässt (auch Reste hinter dem JSON-Wert),
	// stoppt nichts
	dec := json.NewDecoder(r.Body)
	err := dec.Decode(&in)
	if err == nil {
		var rest json.RawMessage
		if err = dec.Decode(&rest); errors.Is(err, io.EOF) {
			err = nil
		} else if err == nil {
			err = errors.New("mehr als ein JSON-Wert")
		}
	}
	if err != nil && !errors.Is(err, io.EOF) {
		response.Error(w, http.StatusBadRequest, "ungültige eingabe")
		return
	}
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	res, err := h.svc.StopWith(r.Context(), id, userID, in.EndedAt)
	switch {
	case errors.Is(err, ErrEntryNotFound): // fremd oder unbekannt
		response.Fail(w, http.StatusNotFound, err)
		return
	case errors.Is(err, timecheck.ErrNotRunning):
		response.Fail(w, http.StatusConflict, err)
		return
	case err != nil: // Ablehnung → 409 mit dem Satz, sonst der allgemeine Satz
		response.Fail(w, http.StatusInternalServerError, err)
		return
	}
	response.JSON(w, http.StatusOK, map[string]any{"status": "gestoppt", "minutes": res.Minutes, "shortened": res.Shortened, "skipped": res.Skipped})
}

func (h *Handler) GetRunning(w http.ResponseWriter, r *http.Request) {
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	e, err := h.svc.GetRunning(r.Context(), userID)
	if err != nil {
		response.JSON(w, 200, nil)
		return
	}
	response.JSON(w, 200, e)
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	from := r.URL.Query().Get("from")
	to := r.URL.Query().Get("to")
	entries, err := h.svc.ListByUser(r.Context(), userID, from, to)
	if err != nil {
		response.Fail(w, http.StatusInternalServerError, err)
		return
	}
	if h.MaskEntries != nil {
		h.MaskEntries(r, entries)
	}
	response.JSON(w, 200, entries)
}

func (h *Handler) ListByRef(w http.ResponseWriter, r *http.Request) {
	refType := RefType(chi.URLParam(r, "type"))
	refID := chi.URLParam(r, "id")
	entries, err := h.svc.ListByRef(r.Context(), refType, refID)
	if err != nil {
		response.Fail(w, http.StatusInternalServerError, err)
		return
	}
	response.JSON(w, 200, entries)
}

func (h *Handler) Summary(w http.ResponseWriter, r *http.Request) {
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	from := r.URL.Query().Get("from")
	to := r.URL.Query().Get("to")
	summaries, err := h.svc.Summary(r.Context(), userID, from, to)
	if err != nil {
		response.Fail(w, http.StatusInternalServerError, err)
		return
	}
	response.JSON(w, 200, summaries)
}

// parseYearMonth liest ?year=&month= aus der Query, mit dem aktuellen Monat als Vorgabe.
func parseYearMonth(r *http.Request) (int, int) {
	now := time.Now()
	year := now.Year()
	month := int(now.Month())
	if v := r.URL.Query().Get("year"); v != "" {
		if y, err := strconv.Atoi(v); err == nil {
			year = y
		}
	}
	if v := r.URL.Query().Get("month"); v != "" {
		if m, err := strconv.Atoi(v); err == nil && m >= 1 && m <= 12 {
			month = m
		}
	}
	return year, month
}

func (h *Handler) MonthlyByDay(w http.ResponseWriter, r *http.Request) {
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	year, month := parseYearMonth(r)
	days, err := h.svc.MonthlyByDay(r.Context(), userID, year, month)
	if err != nil {
		response.Fail(w, http.StatusInternalServerError, err)
		return
	}
	response.JSON(w, 200, days)
}

func (h *Handler) MonthlyByCategory(w http.ResponseWriter, r *http.Request) {
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	year, month := parseYearMonth(r)
	cats, err := h.svc.MonthlyByCategory(r.Context(), userID, year, month)
	if err != nil {
		response.Fail(w, http.StatusInternalServerError, err)
		return
	}
	response.JSON(w, 200, cats)
}

func (h *Handler) ExportCSV(w http.ResponseWriter, r *http.Request) {
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	year, month := parseYearMonth(r)
	entries, err := h.svc.ExportMonth(r.Context(), userID, year, month)
	if err != nil {
		response.Fail(w, http.StatusInternalServerError, err)
		return
	}

	filename := fmt.Sprintf("zeiterfassung_%04d-%02d.csv", year, month)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)

	cw := csv.NewWriter(w)
	cw.Write([]string{"Datum", "Start", "Ende", "Dauer (Minuten)", "Typ", "Kostenstelle", "Beschreibung"})
	for _, e := range entries {
		endedStr := ""
		if e.EndedAt != nil {
			endedStr = e.EndedAt.Format("15:04")
		}
		durStr := ""
		if e.DurationMin != nil {
			durStr = strconv.Itoa(*e.DurationMin)
		}
		cw.Write([]string{
			csvCell(e.StartedAt.Format("2006-01-02")),
			csvCell(e.StartedAt.Format("15:04")),
			csvCell(endedStr),
			csvCell(durStr),
			csvCell(e.TypeLabel()),
			csvCell(h.exportName(r, e)),
			csvCell(e.DisplayTitle()),
		})
	}
	cw.Flush()
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	if h.DeleteOwnAllowed != nil {
		if code, err := h.DeleteOwnAllowed(r, id); code != 0 {
			response.Fail(w, code, err)
			return
		}
	}
	err := h.svc.Delete(r.Context(), id, userID, false)
	if errors.Is(err, ErrEntryNotFound) { // keine eigene Buchung
		code := http.StatusNotFound
		if h.DeleteOther != nil { // DeleteOther prüft Recht bzw. Vorgesetzte selbst
			code, err = h.DeleteOther(r, id)
		}
		if code != 0 {
			response.Fail(w, code, err)
			return
		}
	}
	if err != nil {
		response.Fail(w, http.StatusInternalServerError, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": "gelöscht"})
}

// ── Helpers ──────────────────────────────────────────────────

func formatDuration(min int) string {
	h := min / 60
	m := min % 60
	if h > 0 {
		return fmt.Sprintf("%dh %02dmin", h, m)
	}
	return fmt.Sprintf("%dmin", m)
}

// csvCell schützt eine Zelle vor Formeln in Tabellenkalkulationen: Beginnt sie mit = + - @ Tabulator oder
// Zeilenumbruch, steht ein Apostroph davor.
func csvCell(s string) string {
	if s != "" && strings.ContainsAny(s[:1], "=+-@\t\r") {
		return "'" + s
	}
	return s
}

func (h *Handler) exportName(r *http.Request, e *TimeEntry) string {
	if h.ExportName == nil || e.InfrastructureID == nil {
		return e.InfraName
	}
	return h.ExportName(r, *e.InfrastructureID, e.InfraName)
}
