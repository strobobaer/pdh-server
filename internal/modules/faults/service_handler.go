package faults

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"pdh/internal/core/assignees"
	"pdh/internal/core/feedtext"
	"sort"
	"strings"
	"time"

	"pdh/internal/core/addins"
	"pdh/internal/core/origin"
	"pdh/internal/core/synclink"
	"pdh/internal/modules/inventory"
	"pdh/pkg/appsettings"
	"pdh/pkg/database"
	"pdh/pkg/middleware"
	"pdh/pkg/response"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Service
type Service struct {
	repo    *Repository
	copilot *Copilot
}

func NewService(repo *Repository, copilot *Copilot) *Service {
	globalFaultRepo = repo
	return &Service{repo: repo, copilot: copilot}
}

var eventBus *addins.EventBus

// SetEventBus verbindet dieses Modul mit dem Add-in-Ereignis-Bus (wird in main.go gesetzt).
func SetEventBus(b *addins.EventBus) { eventBus = b }

var faultLinker *synclink.Linker
var globalFaultRepo *Repository

// notifyFaultLinkerStatus ruft den synclink-Hook auf (falls gesetzt).
// Eigene Funktion, damit repository.go keinen Import von synclink braucht.
func notifyFaultLinkerStatus(ctx context.Context, faultID, status, userID string) {
	if faultLinker != nil {
		faultLinker.OnFaultStatusChanged(ctx, faultID, status, userID)
	}
}

// SetLinker verbindet das faults-Modul mit dem synclink-Paket (wird in
// main.go gesetzt), um Status und Massnahmen mit einem verknuepften
// Ticket zu synchronisieren.
func SetLinker(l *synclink.Linker) {
	faultLinker = l
	l.RegisterFault(
		func(ctx context.Context, faultID, status, userID string) error {
			return globalFaultRepo.SetStatusDirect(ctx, faultID, status, userID)
		},
		func(ctx context.Context, faultID, description, userID string) error {
			return globalFaultRepo.AddActionDirect(ctx, faultID, description, userID)
		},
		func(ctx context.Context, faultID string) (string, error) {
			return globalFaultRepo.GetLinkedTicketID(ctx, faultID)
		},
		func(ctx context.Context, faultID string) (string, error) {
			return globalFaultRepo.GetLinkedTaskID(ctx, faultID)
		},
	)
}

func (s *Service) Create(ctx context.Context, in *CreateFaultInput, userID string) (*Fault, error) {
	var ids []string
	if len(in.Assignees) > 0 {
		var err error
		if ids, err = assignees.Check(ctx, s.repo.db, in.Assignees); err != nil {
			return nil, err
		}
		if len(ids) > 0 {
			in.AssignedTo = &ids[0]
		}
	}
	f := s.newFault(ctx, in, userID)
	if len(ids) > 1 {
		// Vorgang und Liste in einer Transaktion: bei einem Fehler bleibt nichts Halbes zurück,
		// das beim erneuten Senden doppelt angelegt würde.
		if err := pgx.BeginFunc(ctx, s.repo.db, func(tx pgx.Tx) error {
			if err := s.repo.CreateTx(ctx, tx, f); err != nil {
				return err
			}
			_, err := assignees.Set(ctx, tx, assignees.Fault, f.ID, ids, userID)
			return err
		}); err != nil {
			return nil, err
		}
	} else if err := s.repo.Create(ctx, f); err != nil {
		return f, err
	}
	s.AfterCreate(f)
	return f, nil
}

// CreateInTx legt die Störung wie Create an, aber in der Transaktion tx des
// Aufrufers (z. B. Abgleich: Störung und Herkunftseintrag gemeinsam). Deck-
// Abgleich und Ereignis laufen hier NICHT: der Aufrufer ruft nach dem Commit
// AfterCreate auf.
func (s *Service) CreateInTx(ctx context.Context, tx pgx.Tx, in *CreateFaultInput, userID string) (*Fault, error) {
	f := s.newFault(ctx, in, userID)
	if err := s.repo.CreateTx(ctx, tx, f); err != nil {
		return f, err
	}
	return f, nil
}

// AfterCreate erledigt, was nach dem Anlegen einer Störung folgt (Deck-Abgleich,
// Ereignis "fault.created"). Create ruft es selbst auf.
func (s *Service) AfterCreate(f *Fault) {
	s.syncFaultAsync(f)
	if eventBus != nil {
		eventBus.Publish("fault.created", map[string]interface{}{
			"id": f.ID, "title": f.Title, "severity": string(f.Severity), "created_by": f.CreatedBy,
		})
	}
}

// newFault baut die Störung aus der Eingabe samt Vorgabe-Fälligkeit.
func (s *Service) newFault(ctx context.Context, in *CreateFaultInput, userID string) *Fault {
	f := &Fault{
		Title:            in.Title,
		Description:      in.Description,
		Symptoms:         in.Symptoms,
		Severity:         in.Severity,
		InfrastructureID: in.InfrastructureID,
		AssignedTo:       in.AssignedTo,
		ResponsibleTo:    in.ResponsibleTo,
		AssignedGroupID:  in.AssignedGroupID,
		CreatedBy:        userID,
		CostCenterID:     in.CostCenterID,
		ReporterName:     in.ReporterName,
	}
	f.Origin, f.OriginLabel = origin.Clean(in.Origin, in.OriginLabel)
	if in.ID != nil { // vorgegebene Kennung (insertFault nimmt sie statt pdh_uuid_v7())
		f.ID = *in.ID
	}
	if in.DueDate != nil {
		f.DueDate = in.DueDate
		return f
	}
	days := appsettings.GetInt(ctx, s.repo.db, appsettings.KeyDefaultDueDaysFault, appsettings.DefaultDueDaysFallback)
	due := time.Now().AddDate(0, 0, days)
	f.DueDate = &due
	return f
}

func (s *Service) GetByID(ctx context.Context, id string) (*Fault, error) {
	f, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return f, err
	}
	m, err := assignees.Load(ctx, s.repo.db, assignees.Fault, []string{f.ID})
	f.Assignees = m[f.ID]
	return f, err
}

func (s *Service) List(ctx context.Context, status FaultStatus) ([]*Fault, error) {
	return s.repo.List(ctx, status)
}

// UpdateStatus: Wechsel zwischen den offenen Status (z. B. Board per Ziehen) mit
// Verlauf und Abgleich verknüpfter Vorgänge. Abschließen geht nur über Resolve.
func (s *Service) UpdateStatus(ctx context.Context, id string, status FaultStatus, userID string) error {
	switch status {
	case StatusDetected, StatusAnalyzing, StatusInProgress, StatusPending:
		return s.repo.UpdateStatus(ctx, id, status, userID)
	}
	return fmt.Errorf(`bitte die Störung über "Beheben" abschließen, nicht über die Status-Auswahl`)
}

func (s *Service) Analyze(ctx context.Context, faultID string) (*CopilotAnalysis, error) {
	fault, err := s.repo.GetByID(ctx, faultID)
	if err != nil {
		return nil, err
	}
	s.repo.UpdateStatus(ctx, faultID, StatusAnalyzing, "")
	analysis, err := s.copilot.Analyze(ctx, fault)
	if err != nil {
		s.repo.UpdateStatus(ctx, faultID, StatusDetected, "")
		return nil, err
	}
	s.repo.UpdateStatus(ctx, faultID, StatusInProgress, "")
	return analysis, nil
}

// Ask: allgemeine Copilot-Frage ohne Stoerungsbezug.
func (s *Service) Ask(ctx context.Context, question string) (string, error) {
	return s.copilot.Ask(ctx, question)
}

// Translate: Meldetext ins Deutsche (Easy-Mode); ohne Copilot ein Fehler.
func (s *Service) Translate(ctx context.Context, text string) (string, error) {
	if s == nil || s.copilot == nil {
		return "", fmt.Errorf("Copilot nicht eingerichtet")
	}
	return s.copilot.Translate(ctx, text)
}

// FindPartDocuments: Datenblatt und Handbuch eines Ersatzteils ueber Claude suchen.
func (s *Service) FindPartDocuments(ctx context.Context, q PartDocQuery) ([]PartDocHit, error) {
	if s == nil || s.copilot == nil {
		return nil, ErrNoWebSearch
	}
	return s.copilot.FindPartDocuments(ctx, q)
}

// Copilot: der laufende Copilot (fuer die Diagnose in den Server-Einstellungen).
func (s *Service) Copilot() *Copilot {
	if s == nil {
		return nil
	}
	return s.copilot
}

func (s *Service) GetAnalysis(ctx context.Context, faultID string) (*CopilotAnalysis, error) {
	return s.repo.GetAnalysis(ctx, faultID)
}

// SimilarFaults: geloeste Stoerungen, die der angegebenen aehneln.
func (s *Service) SimilarFaults(ctx context.Context, faultID string, limit int) ([]SimilarFault, error) {
	f, err := s.repo.GetByID(ctx, faultID)
	if err != nil {
		return nil, err
	}
	return s.repo.SimilarFaults(ctx, f, limit)
}

func (s *Service) Chat(ctx context.Context, faultID, userID, message string, history []anthropicMessage) (string, error) {
	fault, err := s.repo.GetByID(ctx, faultID)
	if err != nil {
		return "", err
	}
	return s.copilot.Chat(ctx, fault, history, message)
}

func (s *Service) Resolve(ctx context.Context, faultID, resolution, rootCause, userID string, noPartsNeeded bool) error {
	return s.resolveFrom(ctx, faultID, "", resolution, rootCause, userID, noPartsNeeded)
}

// errStatusChanged: die Störung hat nicht mehr den erwarteten Status (ResolveFrom).
var errStatusChanged = errors.New("störung inzwischen geändert")

// ResolveFrom wie Resolve, aber nur, wenn die Störung noch den Status „from“ hat und
// nicht erledigt ist (Board per Ziehen; Wettlaufschutz über die Datenbank, also auch
// über beide Server). changed = false: inzwischen geändert oder abgeschlossen – dann
// ist nichts abgeschlossen. Geprüft vor dem Buchen der Teile und im Abschluss-Update.
func (s *Service) ResolveFrom(ctx context.Context, faultID, from, resolution, rootCause, userID string, noPartsNeeded bool) (bool, error) {
	if from == "" {
		return false, fmt.Errorf("erwarteter status fehlt")
	}
	err := s.resolveFrom(ctx, faultID, from, resolution, rootCause, userID, noPartsNeeded)
	if errors.Is(err, errStatusChanged) {
		return false, nil
	}
	return err == nil, err
}

// ErrAlreadyClosed: die Störung ist schon gelöst bzw. geschlossen (z. B. eben auf dem
// Board oder am anderen Server) – Resolve schließt nie zweimal ab, nichts wird
// gebucht oder überschrieben. Der Text ist für Anwender (übersetzt über tr).
var ErrAlreadyClosed = errors.New("Inzwischen geändert – bitte die Seite neu laden.")

// resolveFromTx: Abschluss-Update mit Verlauf in der Transaktion des Aufrufers, nur
// für eine noch offene Störung (Status nicht erledigt – seit 0.82.102 archiviert der
// Abschluss nicht mehr, „nicht archiviert“ hieße nicht mehr „offen“; mit from != ""
// zusätzlich im Status „from“). Sonst errStatusChanged (from gesetzt) bzw.
// ErrAlreadyClosed und nichts geschrieben. Archiviert wird nach der Frist im Tageslauf.
func resolveFromTx(ctx context.Context, tx pgx.Tx, id, from, resolution, rootCause, userID string, noPartsNeeded bool) error {
	// eine im Lesebereich eingetragene Lösung/Ursache bleibt: Lösung wird angehängt, eine leere
	// Ursache lässt die eingetragene stehen (die Zeile ist dabei gesperrt)
	resolution, err := feedtext.ResolutionForClose(ctx, tx, "faults", id, userID, resolution)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx,
		`UPDATE faults SET status='resolved', resolution=$1,
		root_cause=CASE WHEN btrim($2::text) = '' THEN root_cause ELSE $2::text END, no_parts_needed=$4,
		resolved_at=NOW(), updated_at=NOW()
		WHERE id=$3 AND status::text NOT IN ('resolved', 'closed') AND ($5::text = '' OR status::text = $5::text)`,
		resolution, rootCause, id, noPartsNeeded, from)
	if err != nil {
		return database.Refused(err)
	}
	if tag.RowsAffected() != 1 {
		if from != "" {
			return errStatusChanged
		}
		return ErrAlreadyClosed
	}
	// Verlauf wie bisher „am Rande“: ein Fehler hier hält den Abschluss nicht auf
	// (eigener Sicherungspunkt, damit die Transaktion gültig bleibt)
	if sp, err := tx.Begin(ctx); err == nil {
		if _, err := sp.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, created_by, message)
			VALUES ('fault', $1, 'resolved', 'status', 'resolved', $2, 'Störung gelöst')`, id, userID); err != nil {
			_ = sp.Rollback(ctx)
		} else {
			_ = sp.Commit(ctx)
		}
	}
	return nil
}

// claimPendingPart nimmt einen nicht reservierten Eintrag der Merkliste in der
// Abschluss-Transaktion an sich (löscht ihn). true nur für den Aufrufer, der ihn
// wirklich entfernt hat – nur der bucht das Teil. Ein paralleler Abschluss wartet auf
// die gesperrte Zeile; scheitert die Buchung, bleibt der Eintrag mit dem Rollback da.
func claimPendingPart(ctx context.Context, tx pgx.Tx, id string) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM fault_pending_parts WHERE id=$1::uuid AND NOT reserved`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Service) resolveFrom(ctx context.Context, faultID, from, resolution, rootCause, userID string, noPartsNeeded bool) error {
	// Vorprüfung: schon abgeschlossen bzw. nicht mehr im erwarteten Status → nichts tun
	var open bool
	switch err := s.repo.db.QueryRow(ctx, `SELECT status::text NOT IN ('resolved', 'closed') AND ($2::text = '' OR status::text = $2::text)
		FROM faults WHERE id=$1::uuid`, faultID, from).Scan(&open); {
	case errors.Is(err, pgx.ErrNoRows):
		if from != "" {
			return errStatusChanged
		}
	case err != nil:
		return err
	case !open:
		if from != "" {
			return errStatusChanged
		}
		return ErrAlreadyClosed
	}
	actionCount, err := s.repo.CountActions(ctx, faultID)
	if err != nil {
		return err
	}
	if actionCount == 0 {
		return fmt.Errorf("bitte mindestens eine durchgeführte maßnahme erfassen, bevor die störung gelöst werden kann")
	}

	pendingParts, err := s.repo.GetPendingParts(ctx, faultID)
	if err != nil {
		return err
	}
	if !noPartsNeeded && len(pendingParts) == 0 {
		return fmt.Errorf(`bitte verwendete Ersatzteile erfassen oder "keine Teile benötigt" bestätigen`)
	}

	// Reservierungen verbrauchen, Merkliste leeren, Teile buchen (Warenausgang) und die Störung abschließen in EINER
	// Transaktion: ganz oder gar nicht. Nur wer einen Eintrag entfernt hat, bucht ihn –
	// zwei gleichzeitige Abschlüsse (Board und Assistent, beide Server) buchen ein Teil
	// so nie doppelt; der zweite wartet, bis der erste fertig ist. Scheitert eine
	// Buchung oder das Abschluss-Update, bleibt die Merkliste unverändert und der
	// Vorgang offen.
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := inventory.LockRecord(ctx, tx, "fault", faultID); err != nil { // vor den Buchungen, sonst Verklemmung mit Reservieren
		return err
	}
	var booked []*inventory.StockMovement
	if invService != nil {
		// Reservierungen sind bereits abgebucht und werden nur noch zum Verbrauch
		// (bedingt auf „reserviert“, ein zweiter Aufruf ändert nichts mehr)
		if booked, err = invService.ConsumeReservationsInTx(ctx, tx, "fault", faultID); err != nil {
			return fmt.Errorf("Reservierungen konnten nicht verbucht werden: %w", err)
		}
		// Feste Reihenfolge (Teil, Lagerort): gleichzeitige Abschlüsse sperren die Bestände
		// in derselben Reihenfolge – kein Deadlock zwischen zwei Vorgängen.
		sort.SliceStable(pendingParts, func(i, j int) bool {
			if pendingParts[i].PartID != pendingParts[j].PartID {
				return pendingParts[i].PartID < pendingParts[j].PartID
			}
			return pendingParts[i].StorageNodeID < pendingParts[j].StorageNodeID
		})
		for _, pp := range pendingParts {
			if pp.Reserved {
				continue
			}
			claimed, cerr := claimPendingPart(ctx, tx, pp.ID)
			if cerr != nil {
				return cerr
			}
			if !claimed {
				continue // schon von einem anderen Abschluss gebucht
			}
			m, bookErr := invService.BookInTx(ctx, tx, &inventory.BookMovementInput{
				PartID: pp.PartID, Type: inventory.MovementOut, Qty: pp.Qty,
				StorageNodeID: pp.StorageNodeID, Reference: "Störung " + faultID, FaultID: faultID,
			}, pp.CreatedBy)
			if bookErr != nil {
				return fmt.Errorf("Buchung für Ersatzteil \"%s\" fehlgeschlagen: %w", pp.PartName, bookErr)
			}
			booked = append(booked, m)
		}
	}
	if err := resolveFromTx(ctx, tx, faultID, from, resolution, rootCause, userID, noPartsNeeded); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	inventory.PublishBooked(booked...)
	if err == nil && eventBus != nil {
		eventBus.Publish("fault.resolved", map[string]interface{}{
			"id": faultID, "resolution": resolution, "root_cause": rootCause, "resolved_by": userID,
		})
	}
	if err == nil && faultLinker != nil {
		faultLinker.OnFaultStatusChanged(ctx, faultID, "resolved", userID)
	}
	return err
}

func (s *Service) UpdateCostCenter(ctx context.Context, id string, costCenterID *string) error {
	return s.repo.UpdateCostCenter(ctx, id, costCenterID)
}

// UpdateDueDate setzt/löscht das Fälligkeitsdatum einer Störung (z.B. per
// Drag im Dashboard-Zeitstrahl). dueDate == nil löscht es wieder.
func (s *Service) UpdateDueDate(ctx context.Context, id string, dueDate *time.Time) error {
	return s.repo.UpdateDueDate(ctx, id, dueDate)
}

// QuickResolve schließt eine Störung OHNE die Pflichtprüfung (mind. eine
// Maßnahme, Ersatzteile/"keine benötigt") ab. Gedacht für den generischen
// Archivieren-Weg (z.B. versehentlich angelegte Datensätze), das Verwerfen im
// Leitstand und den Abgleich. Eine schon erledigte Störung wird nicht noch einmal
// abgeschlossen. archive: zusätzlich sofort archivieren (Verwerfen,
// POST /records/…/archive) – sonst archiviert erst der Tageslauf nach der Frist (0.82.102).
func (s *Service) QuickResolve(ctx context.Context, faultID, resolution, rootCause, userID string, archive bool) error {
	resolved, err := s.repo.quickResolve(ctx, faultID, resolution, rootCause, userID, archive)
	if err == nil && resolved && eventBus != nil {
		eventBus.Publish("fault.resolved", map[string]interface{}{
			"id": faultID, "resolution": resolution, "root_cause": rootCause, "resolved_by": userID,
		})
	}
	return err
}

// Handler
type Handler struct {
	svc *Service
	// PendingPartAllowed: Material am Vorgang reservieren und entfernen (internal/web/record_material.go);
	// nicht verdrahtet = niemand darf es.
	PendingPartAllowed inventory.PendingPartCheck
	// Downtime: Stillstandszeit beim Beheben über die Schnittstelle (internal/web/resolve_downtime.go);
	// nicht verdrahtet = Angabe wird abgelehnt statt stillschweigend verworfen.
	Downtime DowntimeHook
}

// DowntimeHook: Prüfung vor und Anlegen nach dem Beheben. Check liefert (Plan, 0, "") oder (nil, Statuscode,
// Meldung); ein Plan ist nil, wenn nichts anzulegen ist.
type DowntimeHook struct {
	Check  func(r *http.Request, id string, minutes int, reasonID string) (plan any, code int, msg string)
	Create func(ctx context.Context, r *http.Request, plan any, id, userID string) (ok bool, text string)
}

func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

func (h *Handler) Routes(jwtSecret string) chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.Auth(jwtSecret))

	r.Get("/", h.List)
	r.Post("/", h.Create)
	r.Get("/{id}", h.GetByID)
	r.Post("/{id}/analyze", h.Analyze)
	r.Get("/{id}/analysis", h.GetAnalysis)
	r.Post("/{id}/chat", h.Chat)
	r.Post("/{id}/resolve", h.Resolve)
	r.Post("/{id}/cost-center", h.UpdateCostCenter)
	r.Post("/{id}/due-date", h.UpdateDueDate)
	r.Post("/{id}/actions", h.AddAction)
	r.Get("/{id}/actions", h.GetActions)
	r.Delete("/{id}/actions/{actionID}", h.DeleteAction)
	r.Get("/{id}/parts-usage", h.GetPartsUsage)
	r.Post("/{id}/pending-parts", h.AddPendingPart)
	r.Get("/{id}/pending-parts", h.GetPendingParts)
	r.Delete("/{id}/pending-parts/{partItemID}", h.DeletePendingPart)

	return r
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	status := FaultStatus(r.URL.Query().Get("status"))
	faults, err := h.svc.List(r.Context(), status)
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	response.JSON(w, http.StatusOK, faults)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	var in CreateFaultInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, http.StatusBadRequest, "ungueltige eingabe")
		return
	}
	if response.Refused(w, response.Need("title", in.Title, "Bitte einen Titel angeben")) {
		return
	}
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	fault, err := h.svc.Create(r.Context(), &in, userID)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, assignees.ErrTooMany) || errors.Is(err, assignees.ErrUnknownUser) {
			code = http.StatusBadRequest
		}
		response.Error(w, code, err.Error())
		return
	}
	response.JSON(w, http.StatusCreated, fault)
}

func (h *Handler) GetByID(w http.ResponseWriter, r *http.Request) {
	fault, err := h.svc.GetByID(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusNotFound, "stoerung nicht gefunden")
		return
	}
	response.JSON(w, http.StatusOK, fault)
}

func (h *Handler) Analyze(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	analysis, err := h.svc.Analyze(r.Context(), id)
	if err != nil {
		response.Error(w, http.StatusInternalServerError, "copilot analyse fehlgeschlagen: "+err.Error())
		return
	}
	response.JSON(w, http.StatusOK, analysis)
}

func (h *Handler) GetAnalysis(w http.ResponseWriter, r *http.Request) {
	analysis, err := h.svc.GetAnalysis(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusNotFound, "keine analyse vorhanden")
		return
	}
	response.JSON(w, http.StatusOK, analysis)
}

func (h *Handler) Chat(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Message string             `json:"message"`
		History []anthropicMessage `json:"history"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, http.StatusBadRequest, "ungueltige eingabe")
		return
	}
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	reply, err := h.svc.Chat(r.Context(), id, userID, in.Message, in.History)
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	response.JSON(w, http.StatusOK, map[string]string{"reply": reply})
}

func (h *Handler) Resolve(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in ResolveInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, http.StatusBadRequest, "ungueltige eingabe")
		return
	}
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	// Stillstandszeit vor dem ersten Schreiben prüfen: Fehler = Abbruch, die Störung bleibt offen
	var plan any
	if in.DowntimeMinutes != 0 {
		if h.Downtime.Check == nil || h.Downtime.Create == nil {
			response.Error(w, http.StatusBadRequest, "Stillstandszeit wird hier nicht unterstützt.")
			return
		}
		p, code, msg := h.Downtime.Check(r, id, in.DowntimeMinutes, in.DowntimeReasonID)
		if code != 0 {
			response.Error(w, code, msg)
			return
		}
		plan = p
	}
	if err := h.svc.Resolve(r.Context(), id, in.Resolution, in.RootCause, userID, in.NoPartsNeeded); err != nil {
		response.Fail(w, http.StatusInternalServerError, err)
		return
	}
	out := map[string]string{"status": "resolved"}
	if plan != nil { // scheitert das Anlegen, bleibt das Beheben gültig (Hinweis "warning")
		if ok, text := h.Downtime.Create(context.WithoutCancel(r.Context()), r, plan, id, userID); ok {
			out["downtime"] = text
		} else if text != "" {
			out["warning"] = text
		}
	}
	response.JSON(w, http.StatusOK, out)
}

// UpdateDueDate setzt/löscht das Fälligkeitsdatum einer Störung, z.B. per
// Drag im Dashboard-Zeitstrahl. Erwartet JSON {"due_date": "2026-08-01"}
// (leerer String löscht das Datum wieder).
func (h *Handler) UpdateDueDate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		DueDate string `json:"due_date"`
	}
	if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			response.Error(w, http.StatusBadRequest, "ungueltige eingabe")
			return
		}
	} else {
		if err := r.ParseForm(); err != nil {
			response.Error(w, http.StatusBadRequest, "ungueltige eingabe")
			return
		}
		in.DueDate = r.FormValue("due_date")
	}
	var dueDate *time.Time
	if in.DueDate != "" {
		parsed, err := time.Parse("2006-01-02", in.DueDate)
		if err != nil {
			response.Error(w, http.StatusBadRequest, "ungueltiges datum")
			return
		}
		dueDate = &parsed
	}
	if err := h.svc.UpdateDueDate(r.Context(), id, dueDate); err != nil {
		response.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	response.JSON(w, http.StatusOK, map[string]string{"status": "gespeichert"})
}

// UpdateCostCenter akzeptiert sowohl JSON als auch normale Formulardaten
// (fuer htmx-Formulare wie in fault_detail.gohtml).
func (h *Handler) UpdateCostCenter(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var costCenterID *string

	if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		var in struct {
			CostCenterID *string `json:"cost_center_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			response.Error(w, http.StatusBadRequest, "ungueltige eingabe")
			return
		}
		costCenterID = in.CostCenterID
	} else {
		if err := r.ParseForm(); err != nil {
			response.Error(w, http.StatusBadRequest, "ungueltige eingabe")
			return
		}
		if v := r.FormValue("cost_center_id"); v != "" {
			costCenterID = &v
		}
	}

	if err := h.svc.UpdateCostCenter(r.Context(), id, costCenterID); err != nil {
		response.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	response.JSON(w, http.StatusOK, map[string]string{"status": "aktualisiert"})
}

// SimilarForText: geloeste Stoerungen, die einer erst entstehenden Meldung
// aehneln (Erstellungs-Assistent).
func (s *Service) SimilarForText(ctx context.Context, title, description string, infraID *string, limit int) ([]SimilarFault, error) {
	f := &Fault{ID: "00000000-0000-0000-0000-000000000000", Title: title, Description: description, InfrastructureID: infraID}
	return s.repo.SimilarFaults(ctx, f, limit)
}

// UpdateStatusFrom wechselt zwischen offenen Status nur, wenn der Status noch
// „from“ ist und die Störung nicht archiviert (Board per Ziehen, Wettlaufschutz).
// changed = false: inzwischen geändert, nichts geschrieben. Danach Verlauf und
// Abgleich verknüpfter Vorgänge wie UpdateStatus.
func (s *Service) UpdateStatusFrom(ctx context.Context, id, from string, status FaultStatus, userID string) (bool, error) {
	changed, err := s.UpdateStatusIn(ctx, s.repo.db, id, from, status, userID)
	if changed {
		s.StatusChanged(ctx, id, status, userID)
	}
	return changed, err
}

// UpdateStatusIn schreibt den Wechsel wie UpdateStatusFrom über db – auch in einer Transaktion des
// Aufrufers. Nach dem Commit StatusChanged aufrufen.
func (s *Service) UpdateStatusIn(ctx context.Context, db statusExec, id, from string, status FaultStatus, userID string) (bool, error) {
	switch status {
	case StatusDetected, StatusAnalyzing, StatusInProgress, StatusPending:
	default:
		return false, fmt.Errorf(`bitte die Störung über "Beheben" abschließen, nicht über die Status-Auswahl`)
	}
	tag, err := db.Exec(ctx, `UPDATE faults SET status=$1, updated_at=NOW()
		WHERE id=$2::uuid AND status::text=$3 AND archived_at IS NULL`, status, id, from)
	if err != nil || tag.RowsAffected() != 1 {
		return false, err
	}
	if userID != "" {
		_, _ = db.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, created_by, message)
			VALUES ('fault', $1, 'status', 'status', $2, $3, $4, 'Status geändert')`, id, from, string(status), userID)
	}
	return true, nil
}

type statusExec interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// StatusChanged: Abgleich verknüpfter Vorgänge nach einem Statuswechsel.
func (s *Service) StatusChanged(ctx context.Context, id string, status FaultStatus, userID string) {
	if userID != "" {
		notifyFaultLinkerStatus(ctx, id, string(status), userID)
	}
}
