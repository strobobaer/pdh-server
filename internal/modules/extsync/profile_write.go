package extsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
)

// WriteProfile (0.82.94): Profil, Nachschlagetabellen, Feldzuordnung und Einträge der
// Zuordnungslisten in EINER Transaktion – alles oder nichts. Dazu prüft es unter
// Zeilensperre den Zustand des Profils (DenyStates/RequireState), damit z. B. ein
// Profil, das eine Person inzwischen scharf geschaltet hat, nie still geändert und
// auf Entwurf gesetzt wird (KI-Zugang, Vorlagen anwenden, Vorschläge übernehmen).

// ErrStateConflict: das Profil steht inzwischen in einem anderen Zustand (z. B. von
// einer Person scharf geschaltet) – es wurde nichts gespeichert.
var ErrStateConflict = errors.New("Der Zustand des Profils hat sich inzwischen geändert (z. B. scharf geschaltet oder angehalten) – nichts gespeichert. Bitte neu laden")

// ErrEntryChanged: ein Eintrag der Zuordnungslisten wurde inzwischen von jemand
// anderem zugeordnet – es wurde nichts gespeichert.
var ErrEntryChanged = errors.New("Ein Eintrag der Zuordnungslisten wurde inzwischen geändert – nichts gespeichert. Bitte neu laden")

// ErrDeptConflict: das Profil liegt inzwischen in einer anderen Abteilung als beim
// Prüfen der Rechte – es wurde nichts gespeichert.
var ErrDeptConflict = errors.New("Das Profil liegt inzwischen in einer anderen Abteilung – nichts gespeichert. Bitte neu laden und die Rechte prüfen")

// ErrMapsChanged: Profil, Nachschlagetabellen oder Feldzuordnung wurden seit dem
// Lesen geändert (ProfileWrite.ExpectFingerprint) – es wurde nichts gespeichert.
var ErrMapsChanged = errors.New("Die Zuordnungen wurden inzwischen geändert – bitte neu lesen und erneut vorschlagen")

// EntryWrite: ein noch nicht zugeordneter Eintrag einer Zuordnungsliste bekommt ein
// Ziel. Exists: die Nummer ist schon „gesehen“ (Zeile vorhanden, ohne Ziel).
// Geschrieben wird nur, solange der Eintrag noch kein Ziel hat.
type EntryWrite struct {
	Kind, ForeignKey, TargetID string
	Exists                     bool
	// GroupID, UserID, ResponsibleID: Zuständigkeit (nur Liste „Kategorie“,
	// "" = keine), vom Aufrufer gegen die Rechte geprüft.
	GroupID, UserID, ResponsibleID string
}

// ProfileWrite: was WriteProfile schreibt.
type ProfileWrite struct {
	// Profile: anlegen (ID leer, die ID wird gesetzt) oder ändern (wie SaveProfile);
	// nil = das Profil selbst bleibt, dann gilt ProfileID.
	Profile   *Profile
	ProfileID string
	UserID    string
	// SetLookups/SetMaps: Nachschlagetabellen bzw. Feldzuordnung ersetzen.
	SetLookups bool
	Lookups    []Lookup
	SetMaps    bool
	Maps       []FieldMap
	Entries    []EntryWrite
	// DenyStates: steht ein vorhandenes Profil in einem dieser Zustände, wird nichts
	// geschrieben (ErrStateConflict). RequireState: "" = egal, sonst genau dieser.
	DenyStates   []string
	RequireState string
	// CheckDept: das vorhandene Profil muss beim Schreiben (unter Zeilensperre) noch
	// in ExpectDept liegen ("" = keine Abteilung) – also in der Abteilung, für die
	// die Rechte geprüft wurden; sonst ErrDeptConflict.
	CheckDept  bool
	ExpectDept string
	// ExpectFingerprint: Stand von Profil, Nachschlagetabellen und Feldzuordnung beim
	// Lesen (ProfileFingerprint); "" = nicht prüfen. Weicht der Stand unter der
	// Zeilensperre ab, wird nichts geschrieben (ErrMapsChanged).
	ExpectFingerprint string
	// DraftNote: am Ende Zustand Entwurf mit diesem Hinweis ("" = Zustand, wie ihn
	// die einzelnen Schritte setzen).
	DraftNote string
}

// WriteProfile schreibt w in einer Transaktion.
func (s *Store) WriteProfile(ctx context.Context, w ProfileWrite) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("abgleich: profil speichern: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	isNew := w.Profile != nil && w.Profile.ID == ""
	fail := func(err error) error {
		if isNew {
			w.Profile.ID = "" // nichts angelegt
		}
		return err
	}
	id := w.ProfileID
	if w.Profile != nil {
		id = w.Profile.ID
	}
	if !isNew {
		if id == "" {
			return fmt.Errorf("abgleich: profil speichern: %w", ErrNotFound)
		}
		var state string
		var dept *string
		if err := tx.QueryRow(ctx, `SELECT state, department_id::text FROM sync_profiles WHERE id = $1 FOR UPDATE`, id).Scan(&state, &dept); err != nil {
			return notFound(err, "profil speichern")
		}
		if w.CheckDept {
			cur := ""
			if dept != nil {
				cur = *dept
			}
			if cur != w.ExpectDept {
				return ErrDeptConflict
			}
		}
		if slices.Contains(w.DenyStates, state) || (w.RequireState != "" && state != w.RequireState) {
			return ErrStateConflict
		}
		if w.ExpectFingerprint != "" {
			fp, err := profileFingerprintTx(ctx, tx, id)
			if err != nil {
				return err
			}
			if fp != w.ExpectFingerprint {
				return ErrMapsChanged
			}
		}
	}
	if w.Profile != nil {
		if err := saveProfileTx(ctx, tx, w.Profile, w.UserID); err != nil {
			return fail(err)
		}
		id = w.Profile.ID
	}
	if w.SetLookups {
		if err := replaceLookupsTx(ctx, tx, id, w.Lookups); err != nil {
			return fail(err)
		}
	}
	if w.SetMaps {
		if err := replaceMapsTx(ctx, tx, id, w.Maps); err != nil {
			return fail(err)
		}
	}
	for _, e := range w.Entries {
		var sql string
		if e.Exists {
			sql = `UPDATE sync_map_entries SET target_id = $4::uuid, seen_at = now(), updated_at = now()
				WHERE profile_id = $1::uuid AND kind = $2 AND foreign_key = $3 AND target_id IS NULL`
		} else {
			// Legt ein Lauf die Nummer inzwischen als „gesehen“ an (ohne Ziel), gilt
			// das noch als derselbe Stand.
			sql = `INSERT INTO sync_map_entries (profile_id, kind, foreign_key, target_id, seen_at)
				VALUES ($1::uuid, $2, $3, $4::uuid, now())
				ON CONFLICT (profile_id, kind, foreign_key) DO UPDATE
				SET target_id = EXCLUDED.target_id, seen_at = now(), updated_at = now()
				WHERE sync_map_entries.target_id IS NULL`
		}
		tag, err := tx.Exec(ctx, sql, id, e.Kind, e.ForeignKey, e.TargetID)
		if err != nil {
			return fail(fmt.Errorf("abgleich: zuordnungsliste speichern: %w", err))
		}
		if tag.RowsAffected() == 0 {
			return fail(ErrEntryChanged)
		}
		if e.GroupID != "" || e.UserID != "" || e.ResponsibleID != "" {
			if _, err := tx.Exec(ctx, `UPDATE sync_map_entries SET assign_group_id = NULLIF($4, '')::uuid,
					assign_user_id = NULLIF($5, '')::uuid, responsible_user_id = NULLIF($6, '')::uuid
				WHERE profile_id = $1::uuid AND kind = $2 AND foreign_key = $3`,
				id, e.Kind, e.ForeignKey, e.GroupID, e.UserID, e.ResponsibleID); err != nil {
				return fail(fmt.Errorf("abgleich: zuständigkeit speichern: %w", err))
			}
		}
	}
	if w.DraftNote != "" {
		if _, err := tx.Exec(ctx, `UPDATE sync_profiles SET state = 'entwurf', state_note = $2, updated_at = now() WHERE id = $1`,
			id, w.DraftNote); err != nil {
			return fail(fmt.Errorf("abgleich: zustand setzen: %w", err))
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(fmt.Errorf("abgleich: profil speichern: %w", err))
	}
	return nil
}

// profileFingerprintTx: ProfileFingerprint des gespeicherten Stands (in der
// Transaktion, nach der Zeilensperre).
func profileFingerprintTx(ctx context.Context, tx pgx.Tx, id string) (string, error) {
	p, err := scanProfile(tx.QueryRow(ctx, `SELECT `+profileCols+` FROM sync_profiles WHERE id = $1`, id))
	if err != nil {
		return "", notFound(err, "profil speichern")
	}
	lookups, err := listLookups(ctx, tx, id)
	if err != nil {
		return "", err
	}
	maps, err := listMaps(ctx, tx, id)
	if err != nil {
		return "", err
	}
	return ProfileFingerprint(p, lookups, maps), nil
}

// RetroFingerprint: ProfileFingerprint samt den Zuordnungslisten (Nummer → Ziel und
// Zuständigkeit). Die Listen bestimmen mit, was „Auf alle bisherigen Importe anwenden“
// ändert: Ändern sie sich nach der Vorschau, gilt diese nicht mehr.
func RetroFingerprint(p *Profile, lookups []Lookup, maps []FieldMap, targets map[string]map[string]MapTarget) string {
	raw, _ := json.Marshal(targets)
	sum := sha256.Sum256(append([]byte(ProfileFingerprint(p, lookups, maps)+"|"), raw...))
	return hex.EncodeToString(sum[:])
}

// ProfileFingerprint: Prüfsumme über die Einrichtung eines Profils – Quelle, Ziel,
// Regel, Filter, Vorgaben, Kommentartabelle, Rückmeldung, Abteilung und Verbindung,
// dazu Nachschlagetabellen und Feldzuordnung (ohne Kennungen der Zeilen). Zustand,
// Testzeitpunkte, Laufdaten und FeedbackFrom zählen nicht. Damit erkennt
// WriteProfile (ExpectFingerprint), dass jemand seit dem Lesen etwas geändert hat.
func ProfileFingerprint(p *Profile, lookups []Lookup, maps []FieldMap) string {
	type lk struct {
		Pos                                              int
		Label, Col, Schema, Table, KeyColumn, TextColumn string
	}
	type mp struct {
		Field, Col, Dir string
		Translate       map[string]string
		Fixed           *string
		Pos             int
	}
	v := struct {
		Conn, Dept, Target, RowCol, RowVal string
		Rule                               RowRule
		// Regel-Liste (0.82.101): ohne Angaben weggelassen, damit der Fingerabdruck
		// alter Profile gleich bleibt.
		Rules                       []TargetRule `json:",omitempty"`
		RowDefault                  string       `json:",omitempty"`
		Template, Schema, Table     string
		Keys                        []string
		Change, ChangeKind, Created string
		Filter                      string
		Window                      int
		Defaults                    map[string]string
		Comments                    *CommentTable
		CommentRules                []CommentRule `json:",omitempty"`
		Feedback                    *Feedback     `json:",omitempty"` // nie gespeichert: weggelassen
		AckReply                    *AckReply     `json:",omitempty"` // nie eingerichtet: weggelassen
		TimeZone                   string
		Name                        string
		Interval, MaxNew            int
		Lookups                     []lk
		Maps                        []mp
	}{Conn: p.ConnectionID, Target: p.TargetType, RowCol: p.RowTargetColumn, RowVal: p.RowTargetFaultValue,
		Rule: p.RowRule, Rules: p.RowRules, RowDefault: p.RowDefault, Template: p.Template, Schema: p.SourceSchema, Table: p.SourceTable, Keys: p.KeyColumns,
		Change: p.ChangeColumn, ChangeKind: p.ChangeKind, Created: p.CreatedColumn, Filter: p.FilterSQL,
		Window: p.WindowDays, Comments: p.SavedCommentTable(), CommentRules: p.CommentRules, Feedback: p.Feedback.normalized(), AckReply: p.AckReply.Normalized(), TimeZone: p.TimeZone,
		Name: p.Name, Interval: p.IntervalMinutes, MaxNew: p.MaxNew}
	if p.DepartmentID != nil {
		v.Dept = *p.DepartmentID
	}
	if len(p.Defaults) > 0 {
		v.Defaults = p.Defaults
	}
	for _, l := range lookups {
		v.Lookups = append(v.Lookups, lk{l.Position, l.Label, l.ForeignColumn, l.Schema, l.Table, l.KeyColumn, l.TextColumn})
	}
	for _, m := range maps {
		dir := m.Direction
		if dir == "" {
			dir = DirIn
		}
		tr := m.Translate
		if len(tr) == 0 {
			tr = nil
		}
		v.Maps = append(v.Maps, mp{m.PDHField, m.ForeignColumn, dir, tr, m.FixedValue, m.Position})
	}
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
