package web

// Rechte „Formulare“ (Dokumenten-Designer, Entwurf 8.5): forms.view, .create, .print, .release,
// .admin mit Abteilungsebene. Sie lösen die Rechte der Protokollierung (protocols.*) ab – diese
// bleiben als Zeilen in der Datenbank, werden aber nirgends mehr geprüft, angezeigt oder vergeben.
//
// Ein Dokument gehört einer Abteilung oder – als Firmendokument – keiner: dafür liefert
// recordDeptQuery("document") den Platzhalter „keine Abteilung“, sodass ändern, prüfen und
// freigeben nur mit dem Recht überall gelten. Lesen und verwenden dürfen Firmendokumente alle mit
// forms.view in irgendeiner Abteilung (verbindliche Vorlagen sieht jeder Leser).

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"pdh/internal/modules/document"
)

const (
	docRef           = "document"
	permFormsView    = "forms.view"
	permFormsCreate  = "forms.create"
	permFormsPrint   = "forms.print"
	permFormsRelease = "forms.release"
	permFormsAdmin   = "forms.admin"
	// permFormsSlides: Folien des Infobildschirms gestalten (D6, ersetzt terminal.slides.edit 1:1).
	permFormsSlides = "forms.slides"
	// permFormsLetterhead: den firmenweiten Kopf und Fuß gestalten (0.82.422). Gilt nur überall.
	permFormsLetterhead = "forms.letterhead"
	// docNoDept: Platzhalter-Abteilung eines Dokuments ohne Abteilung (Firmendokument).
	docNoDept = "00000000-0000-0000-0000-000000000000"
)

// retiredPerms: abgelöste Rechte. Sie werden nirgends geprüft, angezeigt oder vergeben; die Zeilen
// bleiben bis zur nächsten Nebenversion stehen (Rückfall beim Zurückspielen der Programmversion).
var retiredPerms = []string{"protocols.view", "protocols.create", "protocols.release", "protocols.send", "protocols.admin", "terminal.slides.edit", "labels.design"}

var errPermRetired = errors.New("dieses Recht gibt es nicht mehr; es wurde durch die Rechte „Formulare“ ersetzt")

// formsAny: Recht in irgendeiner Abteilung. „Erstellen“ schließt „lesen“ ein, außer es ist
// ausdrücklich verboten (ein Einzelverbot gilt vor dem Einschluss). „Drucken“ ist nie eingeschlossen.
func (h *Handler) formsAny(r *http.Request, perm string) bool {
	if h.hasPerm(r, perm) {
		return true
	}
	if perm != permFormsView || !h.hasPerm(r, permFormsCreate) {
		return false
	}
	u := getUser(r)
	return h.rbac == nil || u == nil || !h.rbac.Denied(u.ID, permFormsView)
}

// formsAll: Recht überall (Firmendokument, Einstellungen).
func (h *Handler) formsAll(r *http.Request, perm string) bool {
	u := getUser(r)
	if h.rbac == nil || u == nil {
		return false
	}
	if all, _ := h.rbac.Scope(u.ID, string(u.Role), perm); all {
		return true
	}
	if perm != permFormsView {
		return false
	}
	all, _ := h.rbac.Scope(u.ID, string(u.Role), permFormsCreate)
	return all && !h.rbac.Denied(u.ID, permFormsView)
}

// formsHas: das Recht für dieses Dokument. Firmendokumente (ohne Abteilung): lesen mit dem Recht
// irgendwo, alles andere nur mit dem Recht überall.
func (h *Handler) formsHas(r *http.Request, perm string, d *document.Document) bool {
	if d == nil {
		return false
	}
	if d.Scope == document.ScopePersonal {
		// Persönliche Dokumente gehören der Person: sie darf mit ihrem Recht (irgendwo); sonst nur Formular-Administratoren überall.
		if d.OwnerID != "" && d.OwnerID == formsUserID(r) {
			return h.formsAny(r, perm)
		}
		// Andere: Formular-Administratoren überall sehen und verwalten; Freigeben und Zurückgeben mit dem Recht überall.
		switch perm {
		case permFormsView, permFormsAdmin:
			return h.formsAll(r, permFormsAdmin)
		case permFormsRelease:
			return h.formsAll(r, permFormsRelease)
		}
		return false
	}
	company := d.DepartmentID == ""
	if company && perm == permFormsView && document.IsLetterhead(document.Kind(d.Kind)) && h.formsAll(r, permFormsLetterhead) {
		return true
	}
	if company && (perm == permFormsView) {
		return h.formsAny(r, perm)
	}
	if company {
		return h.formsAll(r, perm)
	}
	if h.hasPermIn(r, perm, []string{d.DepartmentID}) {
		return true
	}
	if perm == permFormsView && h.hasPermIn(r, permFormsCreate, []string{d.DepartmentID}) {
		u := getUser(r)
		return u != nil && h.rbac != nil && !h.rbac.Denied(u.ID, permFormsView)
	}
	return false
}

// Tätigkeiten an einem Dokument.
const (
	dactView     = "view"
	dactUse      = "use"
	dactEdit     = "edit"
	dactSubmit   = "submit"
	dactReview   = "review"
	dactRelease  = "release"
	dactDelete   = "delete"
	dactPrint    = "print"
	dactSettings = "settings"
)

// msgLabelDesigner: Etiketten sind Dokumente, ihre Bearbeitungsfläche ist der Etiketten-Designer.
const msgLabelDesigner = "Etikettenvorlagen bearbeitest du im Etiketten-Designer (Verwaltung, Etiketten-Designer)."

// docCan: darf die Person dies am Dokument? Der Grund steht zum Anzeigen an grauen Knöpfen.
func (h *Handler) docCan(r *http.Request, d *document.Document, action string) (bool, string) {
	if h.protoStandIn(r) && (action == dactRelease || action == dactReview || action == dactSubmit || action == dactEdit || action == dactDelete) {
		return false, msgProtoStandIn
	}
	// (D6 und D5)
	// Folien des Infobildschirms (Art slide): Gestalten, Einreichen und Freigeben verlangen allein das Recht
	// „Folien gestalten“ (überall); forms.create und forms.release genügen dafür nicht. Gelöscht wird nur im Infobildschirm.
	if d != nil && d.Kind == string(document.KindSlide) {
		switch action {
		case dactEdit, dactSubmit, dactReview, dactRelease:
			if h.formsAll(r, permFormsSlides) {
				return true, ""
			}
			return false, "Dir fehlt das Recht „Folien des Infobildschirms gestalten“ in allen Abteilungen."
		case dactView, dactUse:
			// Die Einstellungen einer Folie (Live-Objekt) sehen nur, die Folien gestalten dürfen.
			if h.formsAll(r, permFormsSlides) {
				return true, ""
			}
			return false, "Dir fehlt das Recht „Folien des Infobildschirms gestalten“ in allen Abteilungen."
		}
	}
	if d != nil && document.IsLabel(document.Kind(d.Kind)) && action != dactView && action != dactUse && action != dactPrint && action != dactSettings {
		return false, msgLabelDesigner
	}
	if d != nil && document.IsLetterhead(document.Kind(d.Kind)) {
		switch action {
		case dactEdit, dactSubmit:
			if h.formsAll(r, permFormsLetterhead) {
				return true, ""
			}
			return false, "Dir fehlt das Recht „Firmenkopf gestalten“ in allen Abteilungen."
		case dactDelete:
			return false, "Den Firmenkopf kann man nicht löschen."
		}
	}
	var perm, why string
	switch action {
	case dactView, dactUse:
		perm, why = permFormsView, "Dir fehlt das Recht „Formulare lesen und verwenden“."
	case dactEdit, dactSubmit:
		perm, why = permFormsCreate, "Dir fehlt das Recht „Formulare erstellen“ für dieses Dokument."
	case dactReview, dactRelease:
		perm, why = permFormsRelease, "Dir fehlt das Recht „Formulare freigeben“ für dieses Dokument."
	case dactPrint:
		perm, why = permFormsPrint, "Dir fehlt das Recht „Formulare drucken“."
	case dactDelete:
		if d != nil && h.formsHas(r, permFormsAdmin, d) {
			return true, ""
		}
		return false, "Löschen darf nur der Formular-Administrator."
	case dactSettings:
		if h.formsAll(r, permFormsAdmin) {
			return true, ""
		}
		return false, "Die Einstellungen darf nur der Formular-Administrator ändern."
	default:
		return false, "Unbekannte Tätigkeit."
	}
	if !h.formsHas(r, perm, d) {
		if d != nil && d.DepartmentID == "" && perm != permFormsView && perm != permFormsPrint {
			return false, why + " Firmendokumente braucht es das Recht in allen Abteilungen."
		}
		return false, why
	}
	return true, ""
}

// releaseDenied: Grund, warum die Person diese Revision nicht freigeben darf ("" = darf).
// Vier-Augen-Prinzip bei Firmendokumenten und Archivarten: nicht, wer zuletzt bearbeitet oder
// eingereicht hat. Gibt es außer der Person niemanden mit Freigaberecht oder ist das Prinzip ausgeschaltet
// (forms_four_eyes.go), ist Selbstfreigabe erlaubt (self = true; sie wird vermerkt und gemeldet).
func (h *Handler) releaseDenied(r *http.Request, d *document.Document, rev *document.Revision) (reason string, self bool) {
	if rev.State != document.StateReview {
		return "Nur Revisionen in Prüfung können freigegeben werden.", false
	}
	if ok, why := h.docCan(r, d, dactRelease); !ok {
		return why, false
	}
	uid := getUser(r).ID
	own := rev.EditedBy == uid || rev.SubmittedBy == uid || rev.CreatedBy == uid || slices.Contains(rev.Editors, uid)
	return h.ownReleaseDenied(r, d, own)
}

// draftReleaseDenied: Grund, warum die Person einen Entwurf nicht in einem Schritt einreichen und freigeben darf ("" = darf).
// Wer einreicht, ist immer beteiligt; unter der Zeilensperre entscheidet releaseDenied noch einmal.
func (h *Handler) draftReleaseDenied(r *http.Request, d *document.Document, rev *document.Revision) string {
	if rev.State != document.StateDraft {
		return "Die Revision ist kein Entwurf mehr. Bitte neu laden."
	}
	for _, act := range []string{dactSubmit, dactRelease} {
		if ok, why := h.docCan(r, d, act); !ok {
			return why
		}
	}
	why, _ := h.ownReleaseDenied(r, d, true)
	return why
}

// ownReleaseDenied: das Vier-Augen-Prinzip für dieses Dokument. own: die Person ist an der Revision beteiligt.
func (h *Handler) ownReleaseDenied(r *http.Request, d *document.Document, own bool) (reason string, self bool) {
	info, _ := document.Info(document.Kind(d.Kind))
	fourEyes := (d.DepartmentID == "" && d.Scope != document.ScopePersonal) || info.ArchiveRequired
	if d.Kind == string(document.KindSlide) {
		fourEyes = false // Freigabe einer Folie = Anzeigeänderung; das Recht „Folien gestalten“ wird ohnehin ausdrücklich vergeben
	}
	if !fourEyes || !own {
		return "", false
	}
	if h.formsFourEyes(r.Context()) && h.otherReleaser(r.Context(), d, getUser(r).ID) {
		if d.Scope == document.ScopePersonal {
			return msgFourEyesOwn, false
		}
		return msgFourEyes, false
	}
	return "", true
}

// otherReleaser: gibt es außer except noch eine aktive Person, die dieses Dokument freigeben darf?
func (h *Handler) otherReleaser(ctx context.Context, d *document.Document, except string) bool {
	rows, err := h.db.Query(ctx, `SELECT id::text, role FROM users WHERE active AND NOT is_system_user AND id <> $1::uuid`, except)
	if err != nil {
		return true // im Zweifel gilt das Vier-Augen-Prinzip
	}
	defer rows.Close()
	var depts []string
	if d.DepartmentID != "" {
		depts = []string{d.DepartmentID}
	}
	for rows.Next() {
		var id, role string
		if rows.Scan(&id, &role) != nil {
			return true
		}
		all, ds := h.rbac.Scope(id, role, permFormsRelease)
		if d.Scope == document.ScopePersonal {
			// Ein persönliches Dokument sehen nur die Eigentümerin und Formular-Administratoren überall: nur sie zählen.
			if adm, _ := h.rbac.Scope(id, role, permFormsAdmin); all && adm {
				return true
			}
			continue
		}
		if all || (d.DepartmentID != "" && len(ds) > 0 && h.rbac.HasPermissionInDepartment(id, role, permFormsRelease, depts)) {
			return true
		}
	}
	return rows.Err() != nil
}

// isRetiredPerm: abgelöstes Recht?
func isRetiredPerm(key string) bool { return slices.Contains(retiredPerms, key) }

// formsUserID: Kennung der angemeldeten Person (leer ohne Anmeldung).
func formsUserID(r *http.Request) string {
	if u := getUser(r); u != nil {
		return u.ID
	}
	return ""
}
