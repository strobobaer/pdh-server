package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Rechte der Einträge im Reiter „Prüfungen & Nachweise“ einer Anlage – immer mit
// der Abteilung der Anlage (hasPermIn). Ein Datenbankfehler beim Lesen der
// Abteilungen verweigert alles.

var (
	errObligationDenied     = errors.New("Keine Berechtigung für diesen Eintrag")
	errObligationNotFound   = errors.New("Eintrag nicht gefunden")
	errObligationSuperseded = errors.New("Diese Fassung wurde ersetzt und lässt sich nicht mehr ändern")
	errObligationLocked     = errors.New("Freigegebene und abgenommene Pflichtenhefte lassen sich nicht ändern – erst auf Entwurf zurücksetzen oder eine neue Fassung anlegen")
	// Eine Art-Änderung weg von Cybersecurity würde Nachweise und Dateien für Personen ohne das Recht sichtbar machen.
	errObligationCyberEvidence = errors.New("Ein Cybersecurity-Eintrag mit Nachweisen oder Dateien lässt sich nicht in eine andere Art ändern. Bitte einen neuen Eintrag anlegen.")
)

// obligationRights: was die Person an einem Eintrag dieser Art darf.
type obligationRights struct{ View, Edit, Release, Delete bool }

// obligationRightsFrom ist die reine Regel hinter obligationRightsAt. has fragt
// ein Recht an der Anlage (mit Abteilung) ab.
//   - View: nur Cybersecurity braucht infrastructure.cyber; sonst prüft die
//     Seite der Anlage die Sicht.
//   - Edit: Cybersecurity infrastructure.cyber, sonst infrastructure.obligations
//     oder infrastructure.edit.
//   - Release: infrastructure.edit; Delete: infrastructure.admin (beide mit View).
func obligationRightsFrom(has func(perm string) bool, deptErr error, kind string) obligationRights {
	if deptErr != nil {
		return obligationRights{}
	}
	def, _ := obligationKindDefOf(kind)
	var rt obligationRights
	rt.View = !def.Cyber || has(permInfraCyber)
	if def.Cyber {
		rt.Edit = has(permInfraCyber)
	} else {
		rt.Edit = has("infrastructure.obligations") || has("infrastructure.edit")
	}
	rt.Release = rt.View && has("infrastructure.edit")
	rt.Delete = rt.View && has("infrastructure.admin")
	return rt
}

// obligationRightsFn liest die Abteilungen der Anlage einmal; die Funktion liefert die Rechte
// der Person für jede Art. Ohne Rechteverwaltung, ohne Sicht auf die Anlagenseiten (infrastructure.view
// oder .edit) oder bei einem Lesefehler: alles verweigert – auch auf den schreibenden Wegen.
func (h *Handler) obligationRightsFn(r *http.Request, infraID string) func(kind string) obligationRights {
	if h.rbac == nil || !h.canViewInfra(r) {
		return func(string) obligationRights { return obligationRights{} }
	}
	u := getUser(r)
	if u == nil {
		return func(string) obligationRights { return obligationRights{} }
	}
	// Abteilung und Bau-Sperre der Anlage einmal (recordPermCheck); ein Lesefehler verweigert alles.
	check, _, err := h.recordPermCheck(r.Context(), u.ID, string(u.Role), "infrastructure", infraID)
	return func(kind string) obligationRights {
		return obligationRightsFrom(check, err, kind)
	}
}

// obligationRightsAt: die Rechte der Person an der Anlage für Einträge dieser Art.
func (h *Handler) obligationRightsAt(r *http.Request, infraID, kind string) obligationRights {
	return h.obligationRightsFn(r, infraID)(kind)
}

// obligationKindOf: Art eines Eintrags an genau dieser Anlage (pgx.ErrNoRows, wenn es ihn
// dort nicht gibt).
func (h *Handler) obligationKindOf(ctx context.Context, infraID, oid string) (string, error) {
	if _, err := uuid.Parse(oid); err != nil {
		return "", pgx.ErrNoRows
	}
	if _, err := uuid.Parse(infraID); err != nil {
		return "", pgx.ErrNoRows
	}
	var kind string
	err := h.db.QueryRow(ctx, `SELECT kind FROM infra_obligations WHERE id = $1::uuid AND infrastructure_id = $2::uuid`, oid, infraID).Scan(&kind)
	return kind, err
}

// obligationAccess prüft einen vorhandenen Eintrag: gibt es ihn an dieser Anlage, darf die
// Person ihn sehen (Cybersecurity: sonst „nicht gefunden“, damit nichts verraten wird) und
// bringt need ihr Recht mit.
// Die Abteilungen werden einmal gelesen; rightsFor liefert die Rechte für eine andere Art
// (Art-Wechsel beim Speichern).
type obligationAccessInfo struct {
	Kind      string
	Rights    obligationRights
	RightsFor func(kind string) obligationRights
}

func (h *Handler) obligationAccess(r *http.Request, infraID, oid string, need func(obligationRights) bool) (obligationAccessInfo, error) {
	kind, err := h.obligationKindOf(r.Context(), infraID, oid)
	if err != nil {
		return obligationAccessInfo{}, obligationReadErr(err, "lesen")
	}
	rightsFor := h.obligationRightsFn(r, infraID)
	rt := rightsFor(kind)
	if !rt.View {
		return obligationAccessInfo{}, errObligationNotFound
	}
	if !need(rt) {
		return obligationAccessInfo{}, errObligationDenied
	}
	return obligationAccessInfo{Kind: kind, Rights: rt, RightsFor: rightsFor}, nil
}

// obligationReadErr: „nicht gefunden“ nur für fehlende Zeilen; jeder andere Fehler wird
// protokolliert und zeigt eine neutrale Meldung.
func obligationReadErr(err error, what string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return errObligationNotFound
	}
	componentLog("pruefpflichten").Error().Err(err).Msg(what)
	return errors.New("Der Eintrag konnte gerade nicht gelesen werden – bitte später noch einmal versuchen")
}

// obligationHistory schreibt einen Verlaufseintrag. Cybersecurity-Einträge gehören nie in die
// Historie der Anlage (sie sieht jeder mit Sicht auf die Anlage), sondern in die des Eintrags.
func (h *Handler) obligationHistory(ctx context.Context, infraID, oid string, cyber bool, field, oldV, newV, msg, uid string) {
	if cyber {
		h.addHistory(ctx, "obligation", oid, "update", field, oldV, newV, msg, uid)
		return
	}
	h.addHistory(ctx, "infrastructure", infraID, "update", field, oldV, newV, msg, uid)
}

// obligationIsCyber: gehört die Art zu den unsichtbaren Cybersecurity-Einträgen?
func obligationIsCyber(kind string) bool {
	def, _ := obligationKindDefOf(kind)
	return def.Cyber
}

// obligationPlainErr: Text für die Anzeige, nie der Wortlaut der Datenbank.
func obligationPlainErr(err error) error {
	return errors.New(plainErr(err))
}

// obligationStatusTargets: Zielstatus, die per Knopf gesetzt werden dürfen („ersetzt“ entsteht nur
// über eine neue Fassung).
var obligationStatusTargets = map[string]struct{ msg, hist string }{
	"draft":    {"Pflichtenheft zurück auf Entwurf gesetzt", "Pflichtenheft zurück auf Entwurf"},
	"released": {"Pflichtenheft freigegeben", "Pflichtenheft freigegeben"},
	"accepted": {"Pflichtenheft abgenommen", "Pflichtenheft abgenommen"},
}

// InfraObligationStatusWeb: POST /infrastructure/{id}/obligations/{oid}/status – Pflichtenheft
// freigeben, als abgenommen setzen oder zurück auf Entwurf.
func (h *Handler) InfraObligationStatusWeb(w http.ResponseWriter, r *http.Request) {
	infraID, oid := chi.URLParam(r, "id"), chi.URLParam(r, "oid")
	r.ParseForm()
	back := func(err error) {
		http.Redirect(w, r, obligationBack(infraID, "", err), http.StatusSeeOther)
	}
	// Sicht zuerst, damit ein unsichtbarer Eintrag nichts verrät; dann die Art, dann das Recht.
	acc, err := h.obligationAccess(r, infraID, oid, func(obligationRights) bool { return true })
	if err != nil {
		back(err)
		return
	}
	if acc.Kind != "specification" {
		back(errors.New("Nur Pflichtenhefte haben einen Status"))
		return
	}
	if !acc.Rights.Release {
		back(errObligationDenied)
		return
	}
	status := strings.TrimSpace(r.FormValue("status"))
	target, ok := obligationStatusTargets[status]
	if !ok {
		back(errors.New("Bitte Entwurf, Freigegeben oder Abgenommen wählen"))
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		back(obligationPlainErr(err))
		return
	}
	defer tx.Rollback(ctx)
	var title, old string
	if err := tx.QueryRow(ctx, `SELECT title, status FROM infra_obligations
		WHERE id = $1::uuid AND infrastructure_id = $2::uuid AND kind = 'specification' FOR UPDATE`, oid, infraID).Scan(&title, &old); err != nil {
		back(obligationReadErr(err, "status lesen"))
		return
	}
	if old == "superseded" {
		back(errObligationSuperseded)
		return
	}
	uid := getUser(r).ID
	if status == "draft" {
		_, err = tx.Exec(ctx, `UPDATE infra_obligations SET status = 'draft', released_by = NULL, released_at = NULL, updated_at = NOW() WHERE id = $1::uuid`, oid)
	} else {
		_, err = tx.Exec(ctx, `UPDATE infra_obligations SET status = $2, released_by = $3::uuid, released_at = NOW(), updated_at = NOW() WHERE id = $1::uuid`, oid, status, nullID(uid))
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		componentLog("pruefpflichten").Error().Err(err).Msg("status")
		back(obligationPlainErr(err))
		return
	}
	h.obligationHistory(ctx, infraID, oid, false, "Pflichtenheft", obligationStatusLabels[old], obligationStatusLabels[status], target.hist+": "+title, uid)
	http.Redirect(w, r, obligationBack(infraID, target.msg, nil), http.StatusSeeOther)
}

// InfraObligationNewVersionWeb: POST /infrastructure/{id}/obligations/{oid}/new-version – neue
// Fassung eines Pflichtenhefts: Kopie als Entwurf, die alte Fassung gilt danach als ersetzt.
func (h *Handler) InfraObligationNewVersionWeb(w http.ResponseWriter, r *http.Request) {
	infraID, oid := chi.URLParam(r, "id"), chi.URLParam(r, "oid")
	r.ParseForm()
	back := func(err error) {
		http.Redirect(w, r, obligationBack(infraID, "", err), http.StatusSeeOther)
	}
	acc, err := h.obligationAccess(r, infraID, oid, func(obligationRights) bool { return true })
	if err != nil {
		back(err)
		return
	}
	if acc.Kind != "specification" {
		back(errors.New("Nur Pflichtenhefte haben Fassungen"))
		return
	}
	if !acc.Rights.Edit && !acc.Rights.Release { // welches Recht gilt, hängt vom Status ab (unten, unter der Sperre)
		back(errObligationDenied)
		return
	}
	version := strings.TrimSpace(r.FormValue("version"))
	if version == "" || len([]rune(version)) > 40 {
		back(errors.New("Bitte die neue Fassung angeben (höchstens 40 Zeichen)"))
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		back(obligationPlainErr(err))
		return
	}
	defer tx.Rollback(ctx)
	var title, status string
	if err := tx.QueryRow(ctx, `SELECT title, status FROM infra_obligations
		WHERE id = $1::uuid AND infrastructure_id = $2::uuid AND kind = 'specification' FOR UPDATE`, oid, infraID).Scan(&title, &status); err != nil {
		back(obligationReadErr(err, "neue fassung lesen"))
		return
	}
	if status == "superseded" {
		back(errObligationSuperseded)
		return
	}
	// Eine freigegebene oder abgenommene Fassung zu ersetzen heißt, sie aus dem Verkehr zu ziehen: dafür
	// braucht es das Recht zum Freigeben; ein Entwurf lässt sich mit dem Recht zum Bearbeiten ersetzen.
	if (status == "released" || status == "accepted") && !acc.Rights.Release {
		back(errObligationDenied)
		return
	}
	if status == "draft" && !acc.Rights.Edit {
		back(errObligationDenied)
		return
	}
	uid := getUser(r).ID
	// Intervall und nächste Fälligkeit gehen mit (sonst ginge die Erinnerung verloren); „zuletzt erledigt“ nicht.
	_, err = tx.Exec(ctx, `INSERT INTO infra_obligations (infrastructure_id, kind, title, basis, inspector, interval_months, remind_days, next_due,
			responsible_to, notes, partner_id, details, version, status, created_by)
		SELECT infrastructure_id, kind, title, basis, inspector, interval_months, remind_days, next_due,
			responsible_to, notes, partner_id, details, $2, 'draft', $3::uuid
		FROM infra_obligations WHERE id = $1::uuid`, oid, version, nullID(uid))
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE infra_obligations SET status = 'superseded', updated_at = NOW() WHERE id = $1::uuid`, oid)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		componentLog("pruefpflichten").Error().Err(err).Msg("neue fassung")
		back(obligationPlainErr(err))
		return
	}
	h.obligationHistory(ctx, infraID, oid, false, "Pflichtenheft", "", version, "Neue Fassung des Pflichtenhefts: "+title, uid)
	http.Redirect(w, r, obligationBack(infraID, "Neue Fassung "+version+" angelegt – die bisherige gilt als ersetzt", nil), http.StatusSeeOther)
}

// obligationLockedErr: warum ein Ändern keine Zeile getroffen hat (ersetzt, gesperrt oder inzwischen geändert).
func (h *Handler) obligationLockedErr(ctx context.Context, oid string) error {
	var kind, status string
	if err := h.db.QueryRow(ctx, `SELECT kind, status FROM infra_obligations WHERE id = $1::uuid`, oid).Scan(&kind, &status); err != nil {
		return obligationReadErr(err, "sperre lesen")
	}
	if err := obligationLockErr(kind, status); err != nil {
		return err
	}
	return errors.New("Der Eintrag wurde inzwischen geändert – bitte neu laden")
}

// obligationLockErr ist die Sperrregel der Pflichtenhefte (ändern, Dateien am Eintrag): eine
// ersetzte Fassung bleibt, wie sie ist; ein freigegebenes oder abgenommenes Pflichtenheft ändert
// sich erst nach „zurück auf Entwurf“ oder in einer neuen Fassung. nil = nicht gesperrt.
func obligationLockErr(kind, status string) error {
	switch {
	case kind == "specification" && status == "superseded":
		return errObligationSuperseded
	case kind == "specification" && (status == "released" || status == "accepted"):
		return errObligationLocked
	}
	return nil
}
