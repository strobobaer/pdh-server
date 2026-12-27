package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/archive"
	"pdh/pkg/appsettings"
)

// Tage bis zur automatischen Archivierung erledigter Vorgänge (je Art einstellbar,
// Vorgabe 10, 0 = nie, höchstens 3650).

// archiveDaysLabel: Beschriftung des Feldes in allen Formularen.
const archiveDaysLabel = "Erledigte nach … Tagen archivieren (0 = nie)"

var errArchiveDaysRange = fmt.Errorf("Die Tage bis zum Archivieren müssen eine ganze Zahl von 0 bis %d sein (0 = nie).", appsettings.MaxArchiveDays)

// parseArchiveDays liest das Formularfeld: ganze Zahl 0–3650.
func parseArchiveDays(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 || n > appsettings.MaxArchiveDays {
		return 0, errArchiveDaysRange
	}
	return n, nil
}

// archiveDays: eingestellte Tage einer Art (Schlüssel wie archive.Kinds) für die
// Anzeige; ohne Eintrag oder bei einem Lesefehler die Vorgabe, außerhalb von 0–3650
// begrenzt. Der Tageslauf nimmt archiveDaysSetting (Lesefehler ≠ Vorgabe).
func (h *Handler) archiveDays(ctx context.Context, kind string) int {
	n, err := h.archiveDaysSetting(ctx, kind)
	if err != nil {
		return appsettings.DefaultArchiveDays
	}
	return n
}

// archiveDaysSetting liest die Tage einer Art: fehlt der Eintrag, gilt die Vorgabe;
// ein Lesefehler der Datenbank ist ein Fehler (der Tageslauf lässt die Art dann aus,
// statt mit der Vorgabe 10 zu archivieren). Unbekannte Art: 0 (nie).
func (h *Handler) archiveDaysSetting(ctx context.Context, kind string) (int, error) {
	key, ok := appsettings.ArchiveDaysKeys[kind]
	if !ok {
		return 0, nil
	}
	raw := strconv.Itoa(appsettings.DefaultArchiveDays)
	if h.db == nil { // nur Tests ohne Datenbank
		raw = h.getUpdateSetting(ctx, key, raw)
	} else {
		return archiveDaysFrom(ctx, h.db, kind)
	}
	return archiveDaysValue(raw), nil
}

// archiveDaysFrom: wie archiveDaysSetting, über Pool oder Transaktion.
func archiveDaysFrom(ctx context.Context, q setupDB, kind string) (int, error) {
	key, ok := appsettings.ArchiveDaysKeys[kind]
	if !ok {
		return 0, nil
	}
	raw := strconv.Itoa(appsettings.DefaultArchiveDays)
	var v string
	switch err := q.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1`, key).Scan(&v); {
	case err == nil:
		raw = v
	case errors.Is(err, pgx.ErrNoRows):
	default:
		return 0, fmt.Errorf("archiv-tage %s lesen: %w", kind, err)
	}
	return archiveDaysValue(raw), nil
}

func archiveDaysValue(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return appsettings.DefaultArchiveDays
	}
	if n < 0 {
		return 0
	}
	if n > appsettings.MaxArchiveDays {
		return appsettings.MaxArchiveDays
	}
	return n
}

// saveArchiveDays prüft und speichert die Tage einer Art.
func (h *Handler) saveArchiveDays(ctx context.Context, kind, raw string) error {
	key, value, err := archiveDaysEntry(kind, raw)
	if err != nil {
		return err
	}
	return h.setUpdateSetting(ctx, key, value)
}

// archiveDaysEntry: geprüfter Schlüssel und Wert einer Art.
func archiveDaysEntry(kind, raw string) (string, string, error) {
	key, ok := appsettings.ArchiveDaysKeys[kind]
	if !ok {
		return "", "", errors.New("unbekannte Art")
	}
	n, err := parseArchiveDays(raw)
	if err != nil {
		return "", "", err
	}
	return key, strconv.Itoa(n), nil
}

// DowntimeSettingsWeb: POST /core/settings/downtime-web (archive_days) – Tage bis zum
// automatischen Archivieren beendeter Stillstände (downtime.edit; die Schranke prüft ebenfalls).
// Das Feld steht in den Core-Einstellungen und auf der Karte „Stillstandsgründe“
// (back=catalog: zurück auf /infrastructure; ein anderes Ziel wird nie übernommen).
func (h *Handler) DowntimeSettingsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.coreMay(r, permDowntimeEdit) { // firmenweit: Recht überall
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	back := "/core/settings?abschnitt=stillstaende&notice="
	fromCatalog := r.FormValue("back") == "catalog"
	if err := h.saveArchiveDays(r.Context(), "downtime", r.FormValue("archive_days")); err != nil {
		if errors.Is(err, errArchiveDaysRange) && fromCatalog {
			http.Error(w, tr(h.requestLang(r), err.Error()), http.StatusBadRequest)
			return
		}
		if errors.Is(err, errArchiveDaysRange) {
			http.Redirect(w, r, coreSettingsBack(r, back+url.QueryEscape(err.Error())+"#downtime"), http.StatusSeeOther)
			return
		}
		http.Error(w, "Einstellung konnte nicht gespeichert werden", http.StatusInternalServerError)
		return
	}
	if fromCatalog {
		http.Redirect(w, r, downtimeCatalogBack, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, coreSettingsBack(r, back+url.QueryEscape("Stillstände: Einstellung gespeichert.")+"#downtime"), http.StatusSeeOther)
}

// archiveRun archiviert für jede Art die erledigten Vorgänge, deren Frist abgelaufen ist
// (eine Transaktion je Art, still, ohne updated_at). Ergebnis: Anzahl je Art.
func (h *Handler) archiveRun(ctx context.Context) (map[string]int, error) {
	out := map[string]int{}
	if h.db == nil {
		return out, nil
	}
	var errs []error
	for _, k := range archive.Kinds {
		days, err := h.archiveDaysSetting(ctx, k.Key)
		if err != nil { // Art in diesem Lauf auslassen, nie auf die Vorgabe zurückfallen
			errs = append(errs, err)
			continue
		}
		if days <= 0 {
			continue
		}
		tx, err := h.db.Begin(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", k.Key, err))
			continue
		}
		n, err := archive.Due(ctx, tx, k.Key, days, time.Now(), pdhSystemUserID)
		if err != nil {
			_ = tx.Rollback(ctx)
			errs = append(errs, fmt.Errorf("%s: %w", k.Key, err))
			continue
		}
		if err := tx.Commit(ctx); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", k.Key, err))
			continue
		}
		out[k.Key] = n
	}
	return out, errors.Join(errs...)
}

// archiveTick: ein Lauf des Tagesdienstes. ran = false: wegen der Wartungssperre
// ausgelassen; err: mindestens eine Art ist gescheitert (der Dienst versucht es nach
// archiveRetryAfter noch einmal – schon archivierte Zeilen überspringt Due).
func (h *Handler) archiveTick() (ran bool, err error) {
	if h.maintSkip("archivieren") {
		return false, nil
	}
	runCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := h.archiveRun(runCtx)
	if err != nil {
		componentLog("archiv").Error().Err(err).Msg("automatisch archivieren")
	}
	for kind, n := range res {
		if n > 0 {
			componentLog("archiv").Info().Str("art", kind).Int("anzahl", n).Msg("erledigte vorgänge archiviert")
		}
	}
	h.deviceIdentityNightly(runCtx) // Pipinet: Meldung vor Ablauf einer Geräteidentität
	h.saverPCNightly(runCtx) // Bildschirmschoner für Windows: alte PCs sperren, Programmdatei signieren
	return true, err
}

// Der Tageslauf läuft nachts um archiveHour:archiveMinute Ortszeit (nicht mitten in der
// Schicht); nach einem Fehler erneut nach archiveRetryAfter.
const (
	archiveHour       = 2
	archiveMinute     = 30
	archiveRetryAfter = 15 * time.Minute
)

// nextArchiveRun: die nächste 02:30 nach now (in der Zeitzone von now). Fällt 02:30
// bei der Zeitumstellung aus, normalisiert time.Date auf 03:30.
func nextArchiveRun(now time.Time) time.Time {
	next := time.Date(now.Year(), now.Month(), now.Day(), archiveHour, archiveMinute, 0, 0, now.Location())
	if !next.After(now) {
		next = time.Date(now.Year(), now.Month(), now.Day()+1, archiveHour, archiveMinute, 0, 0, now.Location())
	}
	return next
}

// StartArchiveScheduler archiviert einmal täglich nachts um 02:30 erledigte Vorgänge
// nach der je Art eingestellten Zahl von Tagen (nur am aktiven Server, nicht in der
// Wartungssperre). Der erste Lauf ist die nächste 02:30 nach dem Start.
func (h *Handler) StartArchiveScheduler(ctx context.Context) {
	if h.db == nil {
		return
	}
	// Bildschirmschoner für Windows: nach einem Update ist die Programmdatei neu gebaut – einmal kurz nach dem Start
	// signieren, damit PCs nicht bis zur Nacht auf die neue Fassung warten (am Spiegel und in der Wartung nicht).
	// Vorher Reste früherer Signierläufe (Ordner mit dem Schlüssel, z. B. nach einem Absturz) entfernen.
	removeStaleSignDirs(os.TempDir())
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Minute):
		}
		if h.maintSkip("bildschirmschoner signieren") {
			return
		}
		signCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		if _, err := h.ensureSignedPCProgram(signCtx, ""); err != nil &&
			!errors.Is(err, errPCNoBuild) && !errors.Is(err, errPCNoRecord) && !errors.Is(err, errPCNoCodeSign) && !errors.Is(err, errPCNoTool) {
			componentLog("schoner").Error().Err(err).Msg("programmdatei nach dem start signieren")
		}
	}()
	go func() {
		timer := time.NewTimer(time.Until(nextArchiveRun(time.Now())))
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				ran, err := h.archiveTick()
				switch {
				case !ran:
					timer.Reset(time.Minute) // nach der Sperre bald nachholen
				case err != nil:
					timer.Reset(archiveRetryAfter)
				default: // + 1 min: ein etwas früh feuernder Wecker trifft nicht noch einmal heute 02:30
					timer.Reset(time.Until(nextArchiveRun(time.Now().Add(time.Minute))))
				}
			}
		}
	}()
}
