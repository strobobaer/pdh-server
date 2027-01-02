package web

// Einstellungen des Impressums im Reiter „Firma“ (app_settings): Firmendaten auf der Anmeldeseite zeigen (ab Werk aus)
// und Adresse des Quellcodes (nur nötig, wenn das PDH geändert wurde: AGPL § 13). Recht wie bei den Firmenstammdaten.
// POST /infrastructure/company/imprint, Teil der Vorlage company-panel; Verlauf in record_history (ref_type 'company').

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

const (
	keyImprintPublic = "imprint.public_company"
	keyImprintSource = "imprint.source_url"

	imprintFieldPublic = "Impressum: Firmendaten ohne Anmeldung zeigen"
	imprintFieldSource = "Impressum: Adresse des Quellcodes"
)

type imprintSettings struct {
	Loaded bool   // gelesen; sonst ist beides unbekannt
	Public bool   // Firmendaten auf /login/impressum
	Source string // eigene Adresse des Quellcodes; "" = Vorgabe (pdhSourceURL)
}

// SourceURL: die Adresse, die überall gilt; "" solange die Einstellung nicht lesbar ist.
func (s imprintSettings) SourceURL() string {
	switch {
	case !s.Loaded:
		return ""
	case s.Source != "":
		return s.Source
	}
	return pdhSourceURL
}

func (s imprintSettings) DefaultSource() string { return pdhSourceURL }

// readImprintSettings liest beide Werte in einem Zug.
func readImprintSettings(ctx context.Context, q rowQuerier) (imprintSettings, error) {
	var public string
	var s imprintSettings
	err := q.QueryRow(ctx, `SELECT COALESCE((SELECT value FROM app_settings WHERE key = $1), ''),
		COALESCE((SELECT value FROM app_settings WHERE key = $2), '')`, keyImprintPublic, keyImprintSource).Scan(&public, &s.Source)
	if err != nil {
		return imprintSettings{}, err
	}
	s.Public, s.Loaded = public == "1", true
	return s, nil
}

// imprintSettings: nicht lesbar heißt „nicht öffentlich“ und „Adresse unbekannt“, nie die Vorgabe.
func (h *Handler) imprintSettings(ctx context.Context) imprintSettings {
	if h.db == nil {
		return imprintSettings{}
	}
	s, err := readImprintSettings(ctx, h.db)
	if err != nil {
		componentLog("firma").Error().Err(err).Msg("einstellungen des impressums nicht lesbar")
	}
	return s
}

type errImprintInput struct{ text string }

func (e errImprintInput) Error() string { return e.text }

// cleanSourceURL prüft die Adresse des Quellcodes; leer oder gleich der Vorgabe = Vorgabe.
func cleanSourceURL(lang, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.TrimSuffix(raw, "/") == pdhSourceURL {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, " \t\r\n") || utf8.RuneCountInString(raw) > 300 {
		return "", errImprintInput{tr(lang, "Adresse des Quellcodes: bitte mit https:// eingeben, ohne Benutzer und Kennwort, höchstens 300 Zeichen.")}
	}
	return raw, nil
}

func (h *Handler) saveImprintSettings(ctx context.Context, next imprintSettings, userID string) error {
	if h.db == nil {
		return errors.New("keine Datenbank")
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('imprint.settings'))`); err != nil {
		return err
	}
	old, err := readImprintSettings(ctx, tx)
	if err != nil {
		return err
	}
	onOff := func(on bool) string {
		if on {
			return "an"
		}
		return "aus"
	}
	flag := map[bool]string{true: "1", false: "0"}
	next.Loaded = true
	var by any
	if userID != "" {
		by = userID
	}
	var changed []string
	for _, c := range []struct{ key, value, field, old, new string }{
		{keyImprintPublic, flag[next.Public], imprintFieldPublic, onOff(old.Public), onOff(next.Public)},
		{keyImprintSource, next.Source, imprintFieldSource, old.SourceURL(), next.SourceURL()},
	} {
		if c.old == c.new {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, c.key, c.value); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
			VALUES ('company', $1::uuid, 'updated', $2, $3, $4, $5, $6::uuid)`,
			companyRefID, c.field, c.old, c.new, c.field+": "+c.old+" → "+c.new, by); err != nil {
			return err
		}
		changed = append(changed, c.field+": "+c.old+" → "+c.new)
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if len(changed) > 0 {
		ev := componentLog("stammdaten").Info().Str("von", userID).Strs("geändert", changed)
		if next.Public && !old.Public {
			ev = ev.Str("hinweis", "ohne Anmeldung sichtbar: Name, Anschrift, Telefon, E-Mail, Website, Sitz, Register, Geschäftsführung, Aufsichtsrat und USt-IdNr.")
		}
		ev.Msg("einstellungen des impressums geändert")
	}
	return nil
}

// CompanyImprintSaveWeb: POST /infrastructure/company/imprint
func (h *Handler) CompanyImprintSaveWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.canEditCompany(r) {
		http.Error(w, "keine berechtigung – „Firmenstammdaten bearbeiten“ muss überall gelten, nicht nur in einer Abteilung", http.StatusForbidden)
		return
	}
	uid := ""
	if u := getUser(r); u != nil {
		uid = u.ID
	}
	// Nur der Formularrumpf zählt, und nur vollständig: nichts aus der Adresse schaltet etwas frei.
	if err := r.ParseForm(); err != nil || !r.PostForm.Has("source_url") {
		http.Error(w, "ungültige anfrage", http.StatusBadRequest)
		return
	}
	next := imprintSettings{Public: r.PostForm.Get("public") == "1"}
	var err error
	if next.Source, err = cleanSourceURL(lang, r.PostForm.Get("source_url")); err == nil {
		err = h.saveImprintSettings(r.Context(), next, uid)
	}
	msg, errText := tr(lang, "Impressum gespeichert."), ""
	var in errImprintInput
	if errors.As(err, &in) {
		msg, errText = "", in.text
	} else if err != nil {
		componentLog("firma").Error().Err(err).Msg("einstellungen des impressums speichern")
		msg, errText = "", tr(lang, "Nicht gespeichert – bitte erneut versuchen.")
	}
	d := h.companyPanel(r, h.company(r.Context()), msg, errText)
	if errText != "" && d.Imprint.Loaded { // Eingabe stehen lassen
		d.Imprint.Public, d.Imprint.Source = next.Public, strings.TrimSpace(r.PostForm.Get("source_url"))
	}
	h.renderCompanyPanel(w, d)
}
