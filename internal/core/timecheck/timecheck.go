package timecheck

import (
	"context"
	"errors"
	"strings"
	"time"
	_ "time/tzdata" // Europe/Berlin auch auf Systemen ohne Zeitzonendaten

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/database"
)

// Location: Ortszeit für Meldungen und Tagesgrenzen (Europe/Berlin, Rückfall time.Local).
var Location *time.Location

func init() {
	if l, err := time.LoadLocation("Europe/Berlin"); err == nil {
		Location = l
		return
	}
	Location = time.Local
}

// StaleNote: Vermerk an einer vergessenen Zeit, die beim Beenden durch StopRunning nur bis zur
// Regelarbeitszeit gebucht wurde (Entwurf 12).
const StaleNote = "vergessen – nur bis zur Regelarbeitszeit gebucht, Ende bitte nachtragen"

// Mode: wie mit einer Überschneidung umgegangen wird.
type Mode int

const (
	Strict  Mode = iota // Überschneidung → *database.Refusal (Person hat die Zeit eingegeben)
	FitGap              // vom PDH abgeleitete Zeit: auf die späteste freie Lücke kürzen, nichts frei → nichts buchen
	FitEdit             // von der Person korrigierte Zeit: in die längste freie Strecke des gewünschten Bereichs einpassen, nichts frei → *database.Refusal
)

// Entry: eine neue Zeitbuchung. Leere Zeichenketten bei den Kennungen heißen NULL.
type Entry struct {
	UserID, RefType, RefID, Description                             string
	StartedAt                                                       time.Time
	EndedAt                                                         *time.Time // nil = läuft
	InfrastructureID, ITAssetID, TargetKind, OriginVia, PendingFrom string
	Pending                                                         bool
}

// Opts steuert eine Schreibaktion.
type Opts struct {
	Mode        Mode
	StopRunning bool   // vor dem Anlegen laufende Zeiten der Person beenden (nur Zeiten, nicht Terminal-Arbeit)
	ActorID     string // wer bucht; ≠ UserID → Meldung nennt die Person beim Namen
	Confirm     bool   // Zeit 2: Bestätigung gegeben – in Zeit 1 ohne Wirkung
	Reason      string // Zeit 2: Grund – in Zeit 1 ohne Wirkung
	// AllowMissingTarget: schon begonnene Arbeit abschließen (Ende, Korrektur), auch wenn die Aufgabe weg ist.
	// Neue Buchungen lassen das false.
	AllowMissingTarget bool
}

// Change: neue Werte einer vorhandenen Buchung.
type Change struct {
	StartedAt   time.Time
	EndedAt     *time.Time
	Description *string // nil = unverändert
}

// Stopped: eine beendete laufende Zeit (StopRunning, Stop mit Kette, Create mit StopRunning).
// ID ist immer die Kennung der beendeten Zeile, auch bei Skipped (Zeile mit 0 Minuten beendet).
type Stopped struct {
	ID, Title          string
	Work               bool // laufende Arbeit am Terminal (gesetzt vom WorkStopper, Aufgabe 6)
	StartedAt, EndedAt time.Time
	Minutes            int
	Shortened, Skipped bool
	Stale              bool // vergessen (länger als StaleAfter): nur bis zur Regelarbeitszeit gebucht, Vermerk StaleNote
	Regular            int  // bei Stale: Regelarbeitszeit in Minuten, mit der gekappt wurde
	Detail             any  // frei für den Aufrufer (z. B. Verlauf am Terminal)
}

// Result: Ergebnis von Create, Change, Stop, Delete.
// ID ist bei Create leer, wenn nichts gebucht wurde (Skipped); bei Stop ist es die Kennung der
// Zeile, die mit 0 Minuten beendet wurde, bei Change mit FitGap und Skipped die der unveränderten Zeile.
type Result struct {
	ID        string
	StartedAt time.Time
	EndedAt   *time.Time
	Minutes   int
	Shortened bool // gekürzt auf die Lücke
	Skipped   bool // keine Lücke ≥ 1 min: nichts gebucht (bei Stop: mit 0 min beendet)
	Running   bool // StartWith: dieselbe Zeit lief schon, nichts geschrieben (Aufgabe 4)
	Stopped   []Stopped
}

// ConfirmNeeded: Zeit 2 – Buchung braucht eine Bestätigung. In Zeit 1 liefert kein Weg diesen Fehler.
type ConfirmNeeded struct{ Reasons []string }

func (e *ConfirmNeeded) Error() string { return strings.Join(e.Reasons, " ") }

var (
	ErrNotFound   = errors.New("Eintrag nicht gefunden oder keine Berechtigung.")
	ErrNotRunning = errors.New("Die Zeit läuft nicht mehr.")

	// errFitEditStopRunning: Programmierfehler – FitEdit (Korrektur von Hand) zählt laufende Zeiten als Belegung
	// und wird nie mit StopRunning kombiniert (Create und Change weisen es ab, bevor etwas gelesen wird).
	errFitEditStopRunning = errors.New("timecheck: FitEdit nicht zusammen mit StopRunning")
)

// AfterWrite: Zeit 2 rechnet hier Tag und Woche neu. Läuft in der Transaktion nach jedem Schreiben.
type AfterWrite func(ctx context.Context, tx pgx.Tx, userID string, from, to time.Time) error

// Writer ist die einzige Stelle, die time_entries schreibt. Bei jedem Fehler rollt der Aufrufer
// zurück; die Methoden hinterlassen auch ohne das keinen Teilzustand.
type Writer struct {
	pool  *pgxpool.Pool
	after AfterWrite

	beforeInsert func() // nur für Tests: läuft in Create nach der Vorprüfung, vor dem Anlegen
}

func New(pool *pgxpool.Pool) *Writer { return &Writer{pool: pool} }

// SetAfterWrite setzt den Haken, der nach jedem Schreiben läuft (vor dem ersten Gebrauch).
func (w *Writer) SetAfterWrite(f AfterWrite) { w.after = f }

// InTx: Begin, fn, Commit. Ablehnungen von Auslösern kommen als *database.Refusal zurück.
func (w *Writer) InTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return err
	}
	done := false
	defer func() { // auch bei einer Panic in fn bleibt nichts offen
		if !done {
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
	}()
	if err := fn(tx); err != nil {
		return database.Refused(err)
	}
	done = true
	if err := tx.Commit(ctx); err != nil {
		return database.Refused(err)
	}
	return nil
}

// afterWrite ruft den Haken mit dem Zeitraum auf; ein laufendes Ende zählt bis jetzt.
func (w *Writer) afterWrite(ctx context.Context, tx pgx.Tx, userID string, from, to time.Time) error {
	if w.after == nil {
		return nil
	}
	if to.Before(from) {
		from, to = to, from
	}
	return w.after(ctx, tx, userID, from, to)
}

func endOrNow(e *time.Time) time.Time {
	if e == nil {
		return time.Now()
	}
	return *e
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// trunc: die Datenbank speichert Mikrosekunden; alle Vergleiche laufen auf diesem Raster.
func trunc(t time.Time) time.Time { return t.Truncate(time.Microsecond) }

func truncPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := trunc(*t)
	return &v
}

func samePtr(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// Minutes: nil solange die Zeit läuft, 0 bei Ende ≤ Beginn, sonst max(1, ganze Minuten).
func Minutes(start time.Time, end *time.Time) *int {
	if end == nil {
		return nil
	}
	n := 0
	if end.After(start) {
		n = int(end.Sub(start) / time.Minute)
		if n < 1 {
			n = 1
		}
	}
	return &n
}

func minutesVal(start time.Time, end *time.Time) int {
	if m := Minutes(start, end); m != nil {
		return *m
	}
	return 0
}

// staleDescription hängt den Vermerk einer vergessenen Zeit an.
func staleDescription(desc string) string {
	if strings.TrimSpace(desc) == "" {
		return StaleNote
	}
	return desc + " – " + StaleNote
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F'):
		default:
			return false
		}
	}
	return true
}
