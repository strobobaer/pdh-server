package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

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

// archiveDays: eingestellte Tage einer Art (Schlüssel wie archive.Kinds); ohne Eintrag
// die Vorgabe, außerhalb von 0–3650 begrenzt.
func (h *Handler) archiveDays(ctx context.Context, kind string) int {
	key, ok := appsettings.ArchiveDaysKeys[kind]
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(h.getUpdateSetting(ctx, key, strconv.Itoa(appsettings.DefaultArchiveDays))))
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
	key, ok := appsettings.ArchiveDaysKeys[kind]
	if !ok {
		return errors.New("unbekannte Art")
	}
	n, err := parseArchiveDays(raw)
	if err != nil {
		return err
	}
	return h.setUpdateSetting(ctx, key, strconv.Itoa(n))
}

// DowntimeSettingsWeb: POST /core/settings/downtime-web (archive_days) – Tage bis zum
// automatischen Archivieren beendeter Stillstände (downtime.edit; die Schranke prüft ebenfalls).
func (h *Handler) DowntimeSettingsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permDowntimeEdit) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	back := "/core/settings?notice="
	if err := h.saveArchiveDays(r.Context(), "downtime", r.FormValue("archive_days")); err != nil {
		if errors.Is(err, errArchiveDaysRange) {
			http.Redirect(w, r, back+url.QueryEscape(err.Error())+"#downtime", http.StatusSeeOther)
			return
		}
		http.Error(w, "Einstellung konnte nicht gespeichert werden", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, back+url.QueryEscape("Stillstände: Einstellung gespeichert.")+"#downtime", http.StatusSeeOther)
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
		days := h.archiveDays(ctx, k.Key)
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

// archiveTick: ein Lauf des Tagesdienstes; false = wegen der Wartungssperre ausgelassen.
func (h *Handler) archiveTick() bool {
	if h.maintSkip("archivieren") {
		return false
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
	return true
}

// StartArchiveScheduler archiviert einmal täglich erledigte Vorgänge nach der je Art
// eingestellten Zahl von Tagen (nur am aktiven Server, nicht in der Wartungssperre).
func (h *Handler) StartArchiveScheduler(ctx context.Context) {
	if h.db == nil {
		return
	}
	go func() {
		timer := time.NewTimer(7 * time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if !h.archiveTick() {
					timer.Reset(time.Minute) // nach der Sperre bald nachholen
					continue
				}
				timer.Reset(24 * time.Hour)
			}
		}
	}()
}
