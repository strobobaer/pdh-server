package web

// Sichtregeln je Art der Datei (Sicherheitspaket 7, Entwurf 2026-12-19-uploads-anmeldung-design.md Abschnitt 7).
// Grundsatz: Wer die Detailseite (bzw. den Reiter, der die Datei zeigt) sehen darf, darf die Datei sehen. Es gibt
// keine eigene Parallelregel – aufgerufen werden die Funktionen der Detailseiten.
//
// AttachmentRefVisible ist auch der Einstieg für die Anhangsliste der Schnittstelle (GET /api/v1/attachments/{art}/{id}).

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// uploadRefTables: Arten von Anhängen, deren Datensatz es in einer Tabelle gibt (Prüfung „gelöscht = verwaist“).
// Jede Art, in die attachments schreibt, braucht hier oder in uploadRowSight eine Regel; unbekannte Arten gelten als
// verwaist und sind nur Administratoren zugänglich (TestUploadsEveryAttachmentRefHasRule).
var uploadRefTables = map[string]string{
	"ticket": "tickets", "fault": "faults", "task": "tasks", "maintenance_task": "maintenance_tasks",
	setupRef: "setup_times", "project": "projects", "kvp": "kvp_ideas", "infrastructure": "infrastructure",
	"inventory": "spare_parts", "storage": "storage_nodes", "business_partner": "business_partners",
	"ms_document": "ms_documents", refPurchase: "purchase_orders",
}

// uploadRefsWithoutRecord: Arten ohne eigenen Datensatz (jede angemeldete Person bzw. nach Recht).
var uploadRefsWithoutRecord = []string{"help", "display", "maint_check_item", "maint_check_result"}

// AttachmentRefVisible: darf die angemeldete Person (im Kontext der Anfrage) die Dateien dieses Datensatzes sehen?
// gone = es gibt den Datensatz nicht (mehr) oder die Art ist unbekannt. Fehler = nicht prüfbar (im Zweifel nicht
// ausliefern). rel ist der Pfad der Datei unter uploads ("" für die Liste eines Datensatzes).
func (h *Handler) AttachmentRefVisible(r *http.Request, refType, refID, docKind, rel string) (visible, gone bool, err error) {
	res, err := h.uploadRowSight(r, rel, uploadFile{RefType: refType, RefID: refID, DocKind: docKind})
	if err != nil {
		return false, false, err
	}
	return res == sightYes, res == sightGone, nil
}

// uploadRowSight: Sicht der Person (getUser) auf eine Datei, mit Zwischenspeicher (30 s je Server).
func (h *Handler) uploadRowSight(r *http.Request, rel string, f uploadFile) (uploadSight, error) {
	u := getUser(r)
	group := ""
	if f.RefType == "inventory" && uploadPartPublic(rel, f.DocKind) {
		group = "pub"
	}
	key := u.ID + "|" + f.RefType + "|" + f.RefID + "|" + group
	if res, ok := h.uploadSightCached(key); ok {
		return res, nil
	}
	res, err := h.uploadRowSightUncached(r, rel, f)
	if err == nil {
		h.uploadSightStore(key, res)
	}
	return res, err
}

func (h *Handler) uploadSightCached(key string) (uploadSight, bool) {
	s := &h.uploads
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	e, ok := s.cache[key]
	if !ok || time.Now().After(e.until) {
		return 0, false
	}
	return e.res, true
}

func (h *Handler) uploadSightStore(key string, res uploadSight) {
	s := &h.uploads
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if s.cache == nil || len(s.cache) >= uploadsSightMax {
		s.cache = map[string]uploadSightEntry{}
	}
	s.cache[key] = uploadSightEntry{res, time.Now().Add(uploadsSightTTL)}
}

// uploadPartPublic: Teilebilder (bild-…), Datenblätter und Handbücher eines Ersatzteils sieht jede angemeldete Person
// (auch Terminal und Betriebsmittelausgabe).
func uploadPartPublic(rel, docKind string) bool {
	return docKind == "datasheet" || docKind == "manual" || strings.HasPrefix(uploadBase(rel), "bild-")
}

func (h *Handler) uploadRowSightUncached(r *http.Request, rel string, f uploadFile) (uploadSight, error) {
	ctx := r.Context()
	refType, id := f.RefType, f.RefID
	switch refType {
	case "help", "display":
		return sightYes, nil // jede angemeldete Person (Gäste am Leitstand nur über ihren eigenen Weg)
	case "maint_check_item": // Bild an einem Vorlagen-Punkt: wer Wartung sehen oder bearbeiten darf
		if h.hasPerm(r, "maintenance.view") || h.hasPerm(r, "maintenance.edit") {
			return sightYes, nil
		}
		return sightNo, nil
	case "maint_check_result": // Foto an einem Prüfpunkt: wie der Wartungsauftrag des Schritts
		var taskID string
		switch err := h.db.QueryRow(ctx, `SELECT task_id::text FROM maintenance_task_steps WHERE id = $1::uuid`, id).Scan(&taskID); {
		case errors.Is(err, pgx.ErrNoRows):
			return sightGone, nil
		case err != nil:
			return 0, err
		}
		refType, id = "maintenance_task", taskID
	}
	table, known := uploadRefTables[refType]
	if !known || !bareUUIDRe.MatchString(id) {
		return sightGone, nil
	}
	var exists bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE id = $1::uuid)`, id).Scan(&exists); err != nil {
		return 0, err
	}
	if !exists {
		return sightGone, nil
	}
	ok, err := h.uploadRecordVisible(r, ctx, refType, id, rel, f.DocKind)
	if err != nil {
		return 0, err
	}
	if ok {
		return sightYes, nil
	}
	return sightNo, nil
}

// uploadRecordVisible: Sichtregel je Art des Datensatzes (Entwurf Abschnitt 7).
func (h *Handler) uploadRecordVisible(r *http.Request, ctx context.Context, refType, id, rel, docKind string) (bool, error) {
	switch refType {
	case "ticket", "fault", "task", "maintenance_task", setupRef, "project":
		// wie die Kurzansicht (WorkBrief): Abteilung, Bau-Sperre und Ansichtsrecht der Art
		if s := h.requestScope(r); s != nil {
			ok, err := h.recordInScopeErr(ctx, s, refType, id)
			if err != nil {
				return false, err
			}
			if !ok || h.scopeLockDenied(ctx, s, refType, id) {
				return false, nil
			}
		}
		if !h.canViewRec(r, refType, id) {
			return false, nil
		}
		if refType == setupRef && !h.setupCan(r, permSetupView, id) {
			return false, nil
		}
		return true, nil
	case "kvp":
		return h.canViewRec(r, "kvp", id), nil
	case "infrastructure":
		// strenger als die Anlagenseite: Ansichtsrecht in der Abteilung der Anlage, Bau-Sperre
		return h.hasPermRec(r, "infrastructure.view", "infrastructure", id) || h.hasPermRec(r, "infrastructure.edit", "infrastructure", id), nil
	case "inventory":
		if uploadPartPublic(rel, docKind) {
			return true, nil
		}
		return h.canSeePart(r, id), nil
	case "storage":
		return h.canSeeStorage(r, id), nil
	case "business_partner":
		return h.rbac != nil && h.canViewPartners(r), nil
	case refPurchase:
		return h.hasPermRec(r, permPurchaseView, refPurchase, id), nil
	case "ms_document":
		return h.canMSView(r), nil
	}
	return false, nil
}
