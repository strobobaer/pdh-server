package web

// Vier-Augen-Prinzip bei der Freigabe von Formularen (0.82.476): Einstellung unter Formulare › Einstellungen. Fehlt der
// Wert oder lässt er sich nicht lesen, gilt das Vier-Augen-Prinzip. Ausgeschaltet darf, wer das Freigaberecht für das
// Dokument hat, auch die eigene Revision freigeben; sie bleibt als Selbstfreigabe vermerkt und wird gemeldet.

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/document"
)

const (
	settingFourEyes = "forms.four_eyes"
	// formsSettingsRef: ref_type der Einstellungen „Formulare“ im Verlauf; ref_id ist saverSettingsRef (es gibt sie nur einmal).
	formsSettingsRef = "forms_settings"
	msgFourEyes      = "Du hast diese Revision bearbeitet oder eingereicht. Eine zweite Person mit dem Recht „Formulare freigeben“ muss sie freigeben – oder der Formular-Administrator schaltet das Vier-Augen-Prinzip unter Formulare › Einstellungen aus."
	msgFourEyesOwn   = "Du hast diese Revision bearbeitet oder eingereicht. Eine zweite Person (Formular-Administrator) muss sie freigeben – oder der Formular-Administrator schaltet das Vier-Augen-Prinzip unter Formulare › Einstellungen aus."
)

// formsFourEyes: gilt das Vier-Augen-Prinzip? Nur ein gelesenes „0“ schaltet es aus.
func (h *Handler) formsFourEyes(ctx context.Context) bool {
	return h.appSetting(ctx, settingFourEyes, "1") != "0"
}

// fourEyesLink: liegt es nur am Vier-Augen-Prinzip und darf die Person es umstellen (Verweis zu den Einstellungen)?
func (h *Handler) fourEyesLink(r *http.Request, why string) bool {
	if why != msgFourEyes && why != msgFourEyesOwn {
		return false
	}
	ok, _ := h.docCan(r, nil, dactSettings)
	return ok
}

func fourEyesText(on bool) string {
	if on {
		return "eingeschaltet"
	}
	return "ausgeschaltet"
}

// saveFourEyes speichert den Schalter und vermerkt eine Änderung im Verlauf – beides in einer Transaktion.
func (h *Handler) saveFourEyes(ctx context.Context, on bool, uid string) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	// auch ohne Zeile nacheinander: zwei gleichzeitige Änderungen vermerken je ihren wirklichen Vorgänger
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, settingFourEyes); err != nil {
		return err
	}
	old := "1"
	if err := tx.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, settingFourEyes).Scan(&old); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	was := old != "0"
	if was == on {
		return nil
	}
	v := "0"
	if on {
		v = "1"
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, settingFourEyes, v); err != nil {
		return err
	}
	if err := writeHistory(ctx, tx, formsSettingsRef, saverSettingsRef, "updated", settingFourEyes, fourEyesText(was), fourEyesText(on),
		"Vier-Augen-Prinzip bei der Freigabe von Formularen geändert", uid); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	componentLog("formulare").Info().Str("user", uid).Bool("vorher", was).Bool("vier_augen", on).Msg("vier-augen-prinzip der formularfreigabe geändert")
	return nil
}

// draftStamp: der Stand eines Entwurfs für „Freigeben“; "" bei einem Lesefehler – damit wird nichts freigegeben.
func (h *Handler) draftStamp(ctx context.Context, q document.Q, rev *document.Revision) string {
	if rev == nil || rev.State != document.StateDraft {
		return ""
	}
	s, err := h.docStore().DraftStamp(ctx, q, rev)
	if err != nil {
		componentLog("formulare").Error().Err(err).Str("dokument", rev.DocumentID).Msg("stand des entwurfs berechnen")
		return ""
	}
	return s
}

// draftSaved: Bearbeitungszeit und Stand gleich nach dem Speichern, noch in dessen Transaktion gelesen – sonst könnte die
// Zeichenfläche den Stand einer anderen Person bekommen, die unmittelbar danach gespeichert hat.
func (h *Handler) draftSaved(ctx context.Context, tx pgx.Tx, revID string) (edited, stamp string, err error) {
	rev, err := h.docStore().RevisionByID(ctx, tx, revID)
	if err != nil {
		return "", "", err
	}
	if rev.EditedAt != nil {
		edited = rev.EditedAt.Format(time.RFC3339Nano)
	}
	return edited, h.draftStamp(ctx, tx, rev), nil
}

// fourEyesLast: die letzte Änderung für die Einstellungsseite (leer: nie geändert).
func (h *Handler) fourEyesLast(r *http.Request) string {
	var val, by string
	var at time.Time
	err := h.db.QueryRow(r.Context(), `SELECT COALESCE(h.new_value, ''), COALESCE(NULLIF(trim(concat_ws(' ', u.first_name, u.last_name)), ''), u.username, '–'), h.created_at
		FROM record_history h LEFT JOIN users u ON u.id = h.created_by
		WHERE h.ref_type = $1 AND h.ref_id = $2::uuid AND h.field_name = $3 ORDER BY h.created_at DESC LIMIT 1`,
		formsSettingsRef, saverSettingsRef, settingFourEyes).Scan(&val, &by, &at)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			componentLog("formulare").Error().Err(err).Msg("verlauf des vier-augen-prinzips laden")
		}
		return ""
	}
	return tr(h.requestLang(r), val) + " · " + by + " · " + at.In(time.Local).Format("02.01.2006 15:04")
}
