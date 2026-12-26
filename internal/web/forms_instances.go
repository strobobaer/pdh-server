package web

// Ausfüllformulare D9b: ausgefüllte Formulare (Instanzen). Speicher und Bezug.
// Eine Instanz ist an eine feste Revision gebunden (Schnappschuss der wirksamen Definition), bleibt Entwurf, bis sie
// abgegeben wird, und ist danach unveränderlich (Migration 423). Stornieren geht nur mit Grund (forms.admin).
// Rechte: ausfüllen und abgeben mit forms.view an der Abteilung der Instanz (hasPermRec), Storno nur forms.admin.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/document"
)

// formInstRef: Datensatzart der ausgefüllten Formulare (Abteilungsprüfung in perm_gate.go).
const formInstRef = "form_instance"

// Zustände einer Instanz.
const (
	fiDraft     = "draft"
	fiSubmitted = "submitted"
	fiVoid      = "void"
)

// formInst: eine ausgefüllte (oder angefangene) Formularinstanz.
type formInst struct {
	ID, DocID, DocNumber, DocName string
	Rev                           int
	Fingerprint                   string
	Def                           document.Definition
	State                         string
	Version                       int
	CreatedBy, CreatedName        string
	CreatedAt, UpdatedAt          time.Time
	DeptID, DeptName              string
	RefKind, RefArt, RefID        string
	RefLabel                      string
	AnswersFP                     string
	SubmittedAt                   *time.Time
	SubmittedName                 string
	PDFAtt, PDFSha                string
	VoidReason, VoidName          string
	VoidAt                        *time.Time
	FromApp                       bool   // in der PDH-App begonnen (D9d)
	AppDevice                     string // Bezeichnung des Telefons beim Anlegen
}

// fiAtt: Metadaten eines Fotos oder einer Unterschrift (ohne Bilddaten).
type fiAtt struct {
	ID, Key, Kind, Filename, Sha string
	Size                         int
	ClientID, ClientSha          string // Kennung und Prüfsumme, wie das Telefon sie gesendet hat ("" = PC oder Terminal)
}

// fiSign: eine Unterschrift der Instanz.
type fiSign struct {
	Key, Name, ImageSha, AttID string
	ContentFP                  string // Inhaltsstand, den die Unterschrift bestätigt
	At                         time.Time  // Serverzeit: sie gilt
	DeviceAt                   *time.Time // Offline-Unterschrift der App: Uhrzeit laut Gerät (nur zur Anzeige)
}

const formInstCols = `i.id::text, i.document_id::text, d.doc_number, d.name, i.revision, i.doc_fingerprint, i.definition, i.state, i.version,
	i.created_by::text, i.created_name, i.created_at, i.updated_at, COALESCE(i.department_id::text, ''), COALESCE(dp.name, ''),
	COALESCE(i.ref_kind, ''), COALESCE(i.ref_art, ''), COALESCE(i.ref_id::text, ''), i.ref_label, COALESCE(i.answers_fp, ''),
	i.submitted_at, COALESCE(i.submitted_name, ''), COALESCE(i.pdf_attachment_id::text, ''), COALESCE(i.pdf_sha256, ''),
	COALESCE(i.void_reason, ''), COALESCE(i.void_name, ''), i.void_at, i.app_device_id IS NOT NULL, COALESCE(i.app_device_label, '')`

const formInstFrom = ` FROM form_instances i JOIN documents d ON d.id = i.document_id LEFT JOIN departments dp ON dp.id = i.department_id`

func scanFormInst(row pgx.Row) (*formInst, error) {
	fi := &formInst{}
	var def []byte
	if err := row.Scan(&fi.ID, &fi.DocID, &fi.DocNumber, &fi.DocName, &fi.Rev, &fi.Fingerprint, &def, &fi.State, &fi.Version,
		&fi.CreatedBy, &fi.CreatedName, &fi.CreatedAt, &fi.UpdatedAt, &fi.DeptID, &fi.DeptName,
		&fi.RefKind, &fi.RefArt, &fi.RefID, &fi.RefLabel, &fi.AnswersFP,
		&fi.SubmittedAt, &fi.SubmittedName, &fi.PDFAtt, &fi.PDFSha, &fi.VoidReason, &fi.VoidName, &fi.VoidAt,
		&fi.FromApp, &fi.AppDevice); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(def, &fi.Def); err != nil {
		return nil, err
	}
	return fi, nil
}

// formInstLoad liest eine Instanz; lock sperrt die Zeile bis zum Ende der Transaktion.
func formInstLoad(ctx context.Context, q document.Q, id string, lock bool) (*formInst, error) {
	sql := `SELECT ` + formInstCols + formInstFrom + ` WHERE i.id = $1::uuid`
	if lock {
		sql += ` FOR UPDATE OF i`
	}
	return scanFormInst(q.QueryRow(ctx, sql, id))
}

// formInstAnswers liest die gespeicherten Antworten (Zahlen als float64, Haken als bool).
func formInstAnswers(ctx context.Context, q document.Q, id string) (map[string]any, error) {
	rows, err := q.Query(ctx, `SELECT key, value FROM form_answers WHERE instance_id = $1::uuid`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]any{}
	for rows.Next() {
		var k string
		var raw []byte
		if err := rows.Scan(&k, &raw); err != nil {
			return nil, err
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// formInstAtts: Fotos und Unterschriftsbilder (ohne Daten), nach Feld und Reihenfolge.
func formInstAtts(ctx context.Context, q document.Q, id string) ([]fiAtt, error) {
	rows, err := q.Query(ctx, `SELECT id::text, key, kind, filename, sha256, size_bytes, COALESCE(client_id::text, ''), COALESCE(client_sha256, '') FROM form_attachments
		WHERE instance_id = $1::uuid ORDER BY key, position, created_at, id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []fiAtt
	for rows.Next() {
		var a fiAtt
		if err := rows.Scan(&a.ID, &a.Key, &a.Kind, &a.Filename, &a.Sha, &a.Size, &a.ClientID, &a.ClientSha); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// formInstSigns: die Unterschriften der Instanz.
func formInstSigns(ctx context.Context, q document.Q, id string) ([]fiSign, error) {
	rows, err := q.Query(ctx, `SELECT key, signer_name, signed_at, image_sha256, attachment_id::text, COALESCE(content_fp, ''), device_signed_at FROM form_signatures
		WHERE instance_id = $1::uuid ORDER BY key`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []fiSign
	for rows.Next() {
		var s fiSign
		if err := rows.Scan(&s.Key, &s.Name, &s.At, &s.ImageSha, &s.AttID, &s.ContentFP, &s.DeviceAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// formInstExtra: Zahl der Fotos je Feld und unterschriebene Felder.
func formInstExtra(atts []fiAtt, signs []fiSign) document.Extra {
	ex := document.Extra{Photos: map[string]int{}, Signed: map[string]bool{}}
	for _, a := range atts {
		if a.Kind == "photo" {
			ex.Photos[a.Key]++
		}
	}
	for _, s := range signs {
		ex.Signed[s.Key] = true
	}
	return ex
}

// ── Bezug ───────────────────────────────────────────────────────────────────

// formRef: ein gewählter Bezug eines Formulars.
type formRef struct {
	Kind, Art, ID, Label string
}

func (f formRef) empty() bool { return f.Kind == "" }

// formRecordArts: Vorgangsarten als Bezug (Art -> Datensatzart der Anhänge, Ansichtsrecht, Tabelle).
var formRecordArts = map[string]struct{ Perm, Table, Label string }{
	"ticket": {"tickets.view", "tickets", "Ticket"}, "fault": {"faults.view", "faults", "Störung"},
	"task": {"tasks.view", "tasks", "Aufgabe"}, "maintenance_task": {"maintenance.view", "maintenance_tasks", "Wartungsauftrag"},
}

// formRefObjectType: Datensatzart für Abteilung und Anhang je Bezugsart.
func formRefObjectType(f formRef) string {
	switch f.Kind {
	case document.RefAsset:
		return "infrastructure"
	case document.RefGauge:
		return gaugeRef
	case document.RefStorage:
		return "storage"
	case document.RefRecord:
		return f.Art
	}
	return ""
}

// formRefResolve prüft den Bezug (gibt es ihn, darf die Person ihn sehen) und liefert seinen Namen.
// ok = false: nicht gefunden oder nicht erlaubt (beides gleich beantwortet).
func (h *Handler) formRefResolve(r *http.Request, kind, art, id string) (formRef, bool) {
	ref := formRef{Kind: kind, Art: art, ID: id}
	if !isUUIDString(id) || h.db == nil {
		return ref, false
	}
	ctx := r.Context()
	var label string
	var err error
	switch kind {
	case document.RefAsset:
		if !h.hasPermRec(r, "infrastructure.view", "infrastructure", id) {
			return ref, false
		}
		err = h.db.QueryRow(ctx, `SELECT name FROM infrastructure WHERE id = $1::uuid`, id).Scan(&label)
	case document.RefGauge:
		if !h.gaugeCan(r, permGaugesView, id) {
			return ref, false
		}
		err = h.db.QueryRow(ctx, `SELECT number || ' ' || name FROM gauges WHERE id = $1::uuid AND hidden_at IS NULL`, id).Scan(&label)
	case document.RefStorage:
		if !h.hasPermRec(r, "inventory.view", "storage", id) {
			return ref, false
		}
		err = h.db.QueryRow(ctx, `SELECT name FROM storage_nodes WHERE id = $1::uuid`, id).Scan(&label)
	case document.RefPerson:
		u := getUser(r)
		if u == nil {
			return ref, false
		}
		if id != u.ID {
			all, ids := h.peopleSight(r)
			if !all && !ids[id] {
				return ref, false
			}
		}
		err = h.db.QueryRow(ctx, `SELECT TRIM(first_name || ' ' || last_name) FROM users WHERE id = $1::uuid`, id).Scan(&label)
	case document.RefRecord:
		ra, known := formRecordArts[art]
		if !known || !h.hasPermRec(r, ra.Perm, art, id) {
			return ref, false
		}
		err = h.db.QueryRow(ctx, `SELECT COALESCE(to_jsonb(r)->>'title', '') FROM `+ra.Table+` r WHERE r.id = $1::uuid`, id).Scan(&label)
		if err == nil {
			label = ra.Label + " " + label
		}
	default:
		return ref, false
	}
	formDBNote(ctx, err)
	if err != nil || strings.TrimSpace(label) == "" {
		return ref, false
	}
	ref.Label = strings.TrimSpace(label)
	return ref, true
}

// formInstDept: die Abteilung einer neuen Instanz – die des Bezugs, sonst die der Person ("" = keine).
func (h *Handler) formInstDept(ctx context.Context, ref formRef, userID string) string {
	if ot := formRefObjectType(ref); ot != "" {
		if d := h.recordDepartments(ctx, ot, ref.ID); len(d) > 0 {
			return d[0]
		}
	}
	if ref.Kind == document.RefPerson {
		var d string
		if h.db.QueryRow(ctx, `SELECT COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid`, ref.ID).Scan(&d) == nil && d != "" {
			return d
		}
	}
	var d string
	if h.db.QueryRow(ctx, `SELECT COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid`, userID).Scan(&d) == nil {
		return d
	}
	return ""
}

// ── Sicht ───────────────────────────────────────────────────────────────────

// hasPermDept: das Recht an einer Abteilung ("" = Datensatz ohne Abteilung: nur mit dem Recht überall) – für den
// Fall, dass es die Zeile noch nicht gibt (wie hasPermRec an der Abteilung des Datensatzes).
func (h *Handler) hasPermDept(r *http.Request, perm, dept string) bool {
	u := getUser(r)
	if h.rbac == nil || u == nil || !h.hasPerm(r, perm) {
		return false
	}
	if dept == "" {
		dept = docNoDept
	}
	return h.hasPermIn(r, perm, []string{dept})
}

// formViewableDepts: die Abteilungen (samt „keine Abteilung“ als Platzhalter), in denen die Person das Recht
// forms.view hat – für die Sicht in der SQL-Abfrage der Listen.
func (h *Handler) formViewableDepts(r *http.Request) []string {
	out := []string{}
	if h.hasPermDept(r, permFormsView, "") {
		out = append(out, docNoDept)
	}
	rows, err := h.db.Query(r.Context(), `SELECT id::text FROM departments`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil && h.hasPermDept(r, permFormsView, id) {
			out = append(out, id)
		}
	}
	return out
}

// formInstMayFill: darf die Person an dieser Instanz ausfüllen? Das Ausfüllrecht (forms.view) an der Abteilung
// der Instanz (hasPermRec) – auch für den Ersteller, damit ein verlorenes Recht nicht durch Besitz umgangen wird.
func (h *Handler) formInstMayFill(r *http.Request, fi *formInst) bool {
	return fi != nil && h.hasPermRec(r, permFormsView, formInstRef, fi.ID)
}

// formInstCanView: darf die Person die Instanz ansehen? Entwürfe sehen nur die Person selbst (mit dem Ausfüllrecht
// an der Abteilung) und Formular-Administratoren (überall). Abgegebene und stornierte: die Person selbst (eigene
// Formulare bleiben einsehbar) oder forms.view an der Abteilung.
func (h *Handler) formInstCanView(r *http.Request, fi *formInst) bool {
	u := getUser(r)
	if u == nil || fi == nil {
		return false
	}
	// Bezug an einer Anlage im Bau: auch die eigene Person und die Verwaltung nur mit Sicht darauf
	if h.recordLocked(r.Context(), u.ID, string(u.Role), formInstRef, fi.ID) {
		return false
	}
	if fi.State == fiDraft {
		return (fi.CreatedBy == u.ID && h.formInstMayFill(r, fi)) || h.formsAll(r, permFormsAdmin)
	}
	return fi.CreatedBy == u.ID || h.hasPermRec(r, permFormsView, formInstRef, fi.ID)
}

// formInstEditable: Entwurf der angemeldeten Person, die noch ausfüllen darf (nur sie füllt aus).
func (h *Handler) formInstEditable(r *http.Request, fi *formInst) bool {
	u := getUser(r)
	return u != nil && fi != nil && fi.State == fiDraft && fi.CreatedBy == u.ID && h.formInstMayFill(r, fi)
}

// formMayFile: darf die Person am Bezug Dateien ablegen (Reiter „Dokumente“)? Genau die Regel des Hochladens und
// der Anhangsliste dort (apiAttachmentView, api_read_guard.go): wer den Datensatz auf seiner Seite sieht – bei
// Vorgängen auch als Beteiligte, mit Abteilung und Bau-Sperre (canViewRec), bei Anlagen mit canViewInfra, bei
// Lagerorten mit canSeeStorage. Eine eigene Ableitung gibt es hier nicht (sonst laufen beide auseinander).
func (h *Handler) formMayFile(r *http.Request, f formRef) bool {
	switch f.Kind {
	case document.RefAsset, document.RefStorage, document.RefRecord:
		rt := formRefObjectType(f)
		if _, known := formRecordArts[f.Art]; f.Kind == document.RefRecord && !known {
			return false
		}
		if rt == "" || !isUUIDString(f.ID) || getUser(r) == nil {
			return false
		}
		return h.apiAttachmentView(r, rt, f.ID)
	}
	return false
}

var errFormInstGone = errors.New("formular: nicht gefunden")
