package web

// Sichtregeln je Art der Datei (Sicherheitspaket 7, Entwurf 2026-12-19-uploads-anmeldung-design.md Abschnitt 7).
// Grundsatz: Wer die Anhänge eines Datensatzes über die Schnittstelle (GET /api/v1/attachments/{art}/{id}) sehen darf,
// darf auch die Datei unter /uploads öffnen – beides ist dieselbe Regel (apiAttachmentView, Sicherheitspaket 6a,
// dazu bei Vorgängen die Abteilung). Die Liste prüft sie unabhängig vom Modus des Uploads-Schalters immer
// (api_read_guard.go); für die Datei gilt ein Nein als 404, damit nicht erkennbar ist, ob der Datensatz existiert.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/cache"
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
	// Administrator mit Stammabteilung: der Eintrag gilt nur für genau diese erlaubten Abteilungen (Freigabe der Sitzung,
	// Bearer-Token ohne Freigabe, zweite Sitzung) – nie für eine andere Sitzung derselben Person (0.82.284).
	if lim := h.adminHomeLimit(r); len(lim) > 0 {
		sum := sha256.Sum256([]byte(strings.Join(lim, ",")))
		key += "|h:" + hex.EncodeToString(sum[:8])
	}
	if res, ok := h.uploadSightCached(key); ok {
		return res, nil
	}
	// Zwischenspeicher Valkey (Fail-closed: jeder Fehler = nicht gefunden, dann entscheidet die Datenbank)
	var cgen string
	useCache := cacheOn()
	if useCache {
		cctx, cancel := cacheCtx(r.Context())
		if res, ok := uploadSightFromCache(cctx, key); ok {
			cancel()
			h.uploadSightStore(key, res)
			return res, nil
		}
		g, err := cache.Default().Generation(cctx, cacheAreaUploads)
		cancel()
		if err != nil {
			useCache = false // gestört: nur die Datenbank, nichts schreiben
			cache.Default().NoteFallback()
		}
		cgen = g
	}
	res, err := h.uploadRowSightUncached(r, rel, f)
	if err == nil {
		h.uploadSightStore(key, res)
		if useCache {
			cctx, cancel := cacheCtx(r.Context())
			_ = cache.Default().SetAt(cctx, cacheAreaUploads, cgen, uploadSightCacheKey(key), []byte{byte('0' + int(res))}, uploadsSightTTL)
			cancel()
		}
	}
	return res, err
}

func uploadSightCacheKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:16])
}

// uploadSightFromCache liest die Sicht aus Valkey; nur eine der drei bekannten Antworten zählt als Treffer.
func uploadSightFromCache(ctx context.Context, key string) (uploadSight, bool) {
	b, ok, err := cache.Default().Get(ctx, cacheAreaUploads, uploadSightCacheKey(key))
	if err != nil {
		cache.Default().NoteFallback()
		return 0, false
	}
	if !ok || len(b) != 1 {
		return 0, false
	}
	switch v := uploadSight(b[0] - '0'); v {
	case sightYes, sightNo, sightGone:
		return v, true
	}
	return 0, false
}

// uploadSightLocalTTL: Mit Zwischenspeicher gilt der Speicher des Servers nur kurz davor (Entwurf: 1–2 s).
func uploadSightLocalTTL() time.Duration {
	if cacheOn() {
		return time.Second
	}
	return uploadsSightTTL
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
	s.cache[key] = uploadSightEntry{res, time.Now().Add(uploadSightLocalTTL())}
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
		if h.apiAttachmentView(r, "maint_check_item", id) {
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

// uploadRecordVisible: Sichtregel je Art des Datensatzes. Es gibt nur EINE Regel für Datei (/uploads) und Liste
// (/api/v1/attachments/{art}/{id}): apiAttachmentView (api_read_guard.go, Sicherheitspaket 6a) – dazu bei Vorgängen
// die Abteilung der Person. Eine Ausnahme: Teilebilder, Datenblätter und Handbücher eines Ersatzteils sieht jede
// angemeldete Person.
func (h *Handler) uploadRecordVisible(r *http.Request, ctx context.Context, refType, id, rel, docKind string) (bool, error) {
	switch refType {
	case "ticket", "fault", "task", "maintenance_task", setupRef, "project":
		if s := h.requestScope(r); s != nil {
			ok, err := h.recordInScopeErr(ctx, s, refType, id)
			if err != nil {
				return false, err
			}
			if !ok || h.scopeLockDenied(ctx, s, refType, id) {
				return false, nil
			}
		}
	case "inventory":
		if uploadPartPublic(rel, docKind) {
			return true, nil
		}
	}
	return h.apiAttachmentView(r, refType, id), nil
}
