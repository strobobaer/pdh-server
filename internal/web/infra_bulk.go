package web

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/infrastructure"
)

// Infrastruktur → „Sammelanlegen“ (Übergeordnet + Ebene 1 von–bis + optional
// Ebene 2 von–bis) und Kopieren einer Anlage samt Unteranlagen
// (infrastructure/bulk.go). Formularfelder wie beim Lager (storage_bulk.go).

func infraBulkMsg(what string, res infrastructure.BulkResult) string {
	msg := fmt.Sprintf("%s: %d angelegt", what, res.Created)
	if res.Skipped > 0 {
		msg += fmt.Sprintf(", %d gab es schon", res.Skipped)
	}
	return msg
}

// infraBeforeCreateWrite: nur für Tests – läuft zwischen der ersten Prüfung und dem Schreiben beim
// Anlegen, Sammelanlegen und Kopieren (stellt einen gleichzeitigen Wechsel des Ziels in den Bau
// nach). Im Betrieb nil.
var infraBeforeCreateWrite func()

// infraInLockHook: nur für Tests – läuft beim Anlegen unter der Bau-Sperre vor dem Schreiben
// (stellt einen Panic im Schreiben nach). Im Betrieb nil.
var infraInLockHook func()

// infraWriteLock: nimmt die Bau-Sperre, verwirft den Zwischenspeicher und prüft unter der Sperre erneut
// (recheck); erst danach darf geschrieben werden.
func (h *Handler) infraWriteLock(r *http.Request, recheck func() error) (func(), error) {
	if hook := infraBeforeCreateWrite; hook != nil {
		hook()
	}
	release, err := h.holdConstruction(r.Context())
	if err != nil {
		return nil, err
	}
	h.forgetConstruction()
	if err := recheck(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// InfraBulkWeb: POST /infrastructure/bulk
func (h *Handler) InfraBulkWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canEditInfra(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	n1, err := namesFromForm(r, "l1")
	if err == nil && len(n1) == 0 {
		err = errors.New("Ebene 1: Name oder „von–bis“ angeben")
	}
	var n2 []string
	if err == nil {
		n2, err = namesFromForm(r, "l2")
	}
	if err == nil && len(n1)*max(1, len(n2)) > 2000 {
		err = fmt.Errorf("zu viele auf einmal (%d) – höchstens 2000", len(n1)*max(1, len(n2)))
	}
	if err != nil {
		infraRedirect(w, r, "/infrastructure", "", err)
		return
	}
	var parent *string
	p := strings.TrimSpace(r.FormValue("parent_id"))
	if p != "" {
		parent = &p
	}
	// Recht am übergeordneten Element (mit Abteilung), oberste Ebene nur mit dem Recht überall
	if err := h.infraParentAllowed(r, p); err != nil {
		infraRedirect(w, r, "/infrastructure", "", err)
		return
	}
	// Unter einem schon vorhandenen Element der Ebene 1 entsteht Ebene 2 in dessen Abteilung –
	// dort muss man ebenfalls bearbeiten dürfen
	if len(n2) > 0 {
		if err := h.infraBulkReuseAllowed(r, p, n1); err != nil {
			infraRedirect(w, r, "/infrastructure", "", err)
			return
		}
	}
	release, err := h.infraWriteLock(r, func() error {
		if err := h.infraParentAllowed(r, p); err != nil {
			return err
		}
		if len(n2) > 0 {
			return h.infraBulkReuseAllowed(r, p, n1)
		}
		return nil
	})
	if err != nil {
		infraRedirect(w, r, "/infrastructure", "", err)
		return
	}
	defer release()
	res, err := h.infra.BulkCreate(r.Context(), parent,
		infrastructure.BulkLevel{Type: infrastructure.InfraType(r.FormValue("l1_type")), Names: n1},
		infrastructure.BulkLevel{Type: infrastructure.InfraType(r.FormValue("l2_type")), Names: n2},
		r.FormValue("l2_join") == "1", r.FormValue("l2_sep"))
	if err == nil && parent != nil {
		h.addHistory(r.Context(), "infrastructure", *parent, "update", "", "", "", infraBulkMsg("Sammelanlegen", res), getUser(r).ID)
	}
	target := "/infrastructure"
	if parent != nil {
		target += "?open=" + *parent
	}
	infraRedirect(w, r, target, infraBulkMsg("Sammelanlegen", res), err)
}

// InfraCopyWeb: POST /infrastructure/{id}/copy
func (h *Handler) InfraCopyWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canEditInfra(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	names, err := namesFromForm(r, "c")
	if err == nil && len(names) == 0 {
		err = errors.New("Name oder „von–bis“ für die Kopie angeben")
	}
	if err != nil {
		infraRedirect(w, r, "/infrastructure", "", err)
		return
	}
	var target *string
	t := strings.TrimSpace(r.FormValue("target_id"))
	if t != "" {
		target = &t
	}
	id := chi.URLParam(r, "id")
	// Quelle ansehen dürfen (in ihrer Abteilung), am Ziel bearbeiten dürfen
	if !h.hasPermRec(r, "infrastructure.edit", "infrastructure", id) && !h.hasPermRec(r, "infrastructure.view", "infrastructure", id) {
		http.Error(w, "keine berechtigung (Anlage ansehen)", http.StatusForbidden)
		return
	}
	// Anlage im Bau: nichts aus einem Teilbaum kopieren, der für die Person gesperrt ist – auch nicht
	// die Unteranlagen einer sichtbaren Quelle – und keinen Bau ohne Sonderrecht nach außen
	// (construction_tree.go); gemeldet wie die übrigen Fehler der Seite
	if err := h.infraCopyConstructionAllowed(r, id, t, r.FormValue("children") == "1"); err != nil {
		infraRedirect(w, r, "/infrastructure", "", err)
		return
	}
	if err := h.infraParentAllowed(r, t); err != nil {
		infraRedirect(w, r, "/infrastructure", "", err)
		return
	}
	// Die Kopien behalten eine eigene Abteilung der Quelle – dort muss man bearbeiten dürfen
	if err := h.infraCopyDeptsAllowed(r, id, r.FormValue("children") == "1"); err != nil {
		infraRedirect(w, r, "/infrastructure", "", err)
		return
	}
	release, err := h.infraWriteLock(r, func() error {
		if err := h.infraCopyConstructionAllowed(r, id, t, r.FormValue("children") == "1"); err != nil {
			return err
		}
		if err := h.infraParentAllowed(r, t); err != nil {
			return err
		}
		return h.infraCopyDeptsAllowed(r, id, r.FormValue("children") == "1")
	})
	if err != nil {
		infraRedirect(w, r, "/infrastructure", "", err)
		return
	}
	defer release()
	res, err := h.infra.Copy(r.Context(), id, target, names, r.FormValue("children") == "1")
	if err == nil {
		h.addHistory(r.Context(), "infrastructure", id, "update", "", "", "", infraBulkMsg("Kopiert", res), getUser(r).ID)
	}
	dest := "/infrastructure"
	if target != nil {
		dest += "?open=" + *target
	}
	infraRedirect(w, r, dest, infraBulkMsg("Kopiert", res), err)
}

// infraBulkReuseAllowed: Sammelanlegen nimmt ein vorhandenes, gleichnamiges Element der
// Ebene 1 und legt Ebene 2 darunter an (erbt dessen Abteilung). Für jedes so genutzte
// Element gilt dasselbe Recht wie für ein Übergeordnetes.
func (h *Handler) infraBulkReuseAllowed(r *http.Request, parentID string, names []string) error {
	lower := make([]string, 0, len(names))
	for _, n := range names {
		lower = append(lower, strings.ToLower(strings.TrimSpace(n)))
	}
	rows, err := h.db.Query(r.Context(), `SELECT id::text, name FROM infrastructure
		WHERE parent_id IS NOT DISTINCT FROM NULLIF($1, '')::uuid AND active AND lower(name) = ANY($2::text[])`, parentID, lower)
	if err != nil {
		return err
	}
	type node struct{ id, name string }
	var found []node
	for rows.Next() {
		var n node
		if err := rows.Scan(&n.id, &n.name); err != nil {
			rows.Close()
			return err
		}
		found = append(found, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, n := range found {
		if !h.hasPermRec(r, "infrastructure.edit", "infrastructure", n.id) {
			return fmt.Errorf("Keine Berechtigung für das vorhandene Element „%s“", n.name)
		}
	}
	return nil
}

// infraCopyDeptsAllowed: Kopien übernehmen die eigene Abteilung der Quelle (und beim Kopieren
// mit Unteranlagen die jeder kopierten Unteranlage). Ohne eigene Abteilung erben sie vom Ziel,
// das schon geprüft ist. Jede übernommene Abteilung verlangt das Bearbeiten-Recht dort –
// sonst könnte man über das Kopieren Anlagen in fremden Abteilungen anlegen.
func (h *Handler) infraCopyDeptsAllowed(r *http.Request, srcID string, withChildren bool) error {
	q := `SELECT DISTINCT department_id::text FROM infrastructure WHERE id::text = $1 AND department_id IS NOT NULL`
	if withChildren {
		// wie copyInfra (infrastructure/bulk.go): nur aktive Unteranlagen, rekursiv
		q = `WITH RECURSIVE sub AS (
			SELECT id, department_id FROM infrastructure WHERE id::text = $1
			UNION ALL SELECT i.id, i.department_id FROM infrastructure i JOIN sub ON i.parent_id = sub.id WHERE i.active)
		SELECT DISTINCT department_id::text FROM sub WHERE department_id IS NOT NULL`
	}
	rows, err := h.db.Query(r.Context(), q, srcID)
	if err != nil {
		return err
	}
	var depts []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			rows.Close()
			return err
		}
		depts = append(depts, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, d := range depts {
		if !h.hasPermIn(r, "infrastructure.edit", []string{d}) {
			return errors.New("Keine Berechtigung: Die Quelle oder eine ihrer Unteranlagen gehört zu einer Abteilung, in der du nicht bearbeiten darfst")
		}
	}
	return nil
}
