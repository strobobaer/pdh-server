package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/attachments"
	"pdh/internal/modules/inventory"
)

// Dokumente der Inventur (Inventur Paket A, B6): Daten laden, Protokoll und Storno-Nachtrag als
// Anhang ablegen (ledger_jobs.go ruft das auf), Zählliste drucken, Unterlagen ansehen und den
// unterschriebenen Scan hochladen. Gezeichnet wird in stocktake_pdf.go. Die Dateien liegen unter
// uploads/stocktake und sind nur über diese Wege erreichbar (uploads.go).

const (
	refStocktake       = "stocktake"        // attachments.ref_type
	stocktakeDocSigned = "stocktake_signed" // unterschriebener Scan
)

// ── Laden ────────────────────────────────────────────────────

type stDocMeta struct {
	Legacy  bool   // abgeschlossen vor der Festschreibung (FE-34)
	Creator string // Benutzer für attachments.created_by
	Closer  string
	Undoer  string
}

// stSnapshot: die Stammdaten zum Abschluss (pdh_inventory_snapshot). Ohne Stand – offene
// Inventuren und solche von vor der Festschreibung – gelten die heutigen.
type stSnapshot struct {
	Nodes map[string][]string `json:"nodes"` // Lagerort -> Pfad
	Parts map[string][]string `json:"parts"` // Teil -> Nummer, Name, Einheit
	Users map[string]string   `json:"users"`
}

// loadStocktakeSnapshot: der Stand aus dem jüngsten Ereignis dieser Arten.
func loadStocktakeSnapshot(ctx context.Context, tx pgx.Tx, sessionID string, kinds ...string) (stSnapshot, error) {
	var out stSnapshot
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT details -> 'snapshot' FROM inventory_session_events
		WHERE session_id = $1::uuid AND kind = ANY($2) AND details ? 'snapshot' ORDER BY created_at DESC, id DESC LIMIT 1`,
		sessionID, kinds).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(raw, &out)
}

func (s stSnapshot) user(id, live string) string {
	if n, ok := s.Users[id]; ok {
		return n
	}
	return live
}

func (s stSnapshot) path(node string, live []string) []string {
	if p, ok := s.Nodes[node]; ok && len(p) > 0 {
		return p
	}
	return live
}

// name: Name des Lagerorts selbst (letzter Teil des Pfads).
func (s stSnapshot) name(node, live string) string {
	if p, ok := s.Nodes[node]; ok && len(p) > 0 {
		return p[len(p)-1]
	}
	return live
}

func (s stSnapshot) part(id string, number, name, unit *string) {
	if p, ok := s.Parts[id]; ok && len(p) == 3 {
		*number, *name, *unit = p[0], p[1], p[2]
	}
}

const stPathCTE = `WITH RECURSIVE p AS (
	SELECT id, ARRAY[name::text] AS path, 1 AS depth FROM storage_nodes WHERE parent_id IS NULL
	UNION ALL
	SELECT n.id, p.path || n.name::text, p.depth + 1 FROM storage_nodes n JOIN p ON n.parent_id = p.id WHERE p.depth < 50
)`

const stUserName = `COALESCE(NULLIF(btrim(concat_ws(' ', %[1]s.first_name, %[1]s.last_name)), ''), %[1]s.username, '')`

func stUser(alias string) string { return fmt.Sprintf(stUserName, alias) }

// comparePaths: Baumreihenfolge – der Oberort vor seinen Unterorten, Namen natürlich sortiert.
func comparePaths(a, b []string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] == b[i] {
			continue
		}
		if naturalLess(a[i], b[i]) {
			return -1
		}
		return 1
	}
	return len(a) - len(b)
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// loadStocktakeDocument: die Daten eines Dokuments, in tx gelesen.
func (h *Handler) loadStocktakeDocument(ctx context.Context, tx pgx.Tx, sessionID string) (*stDocument, stDocMeta, error) {
	d, meta := &stDocument{}, stDocMeta{}
	var from, to string
	var root []string
	var createdAt time.Time
	var bookedAt, cancelledAt, reversedAt *time.Time
	var bookedBy, cancelledBy, bookedID, cancelledID, reversedID, cancelReason, reversedReason string
	var fromID, toID, rootID string
	err := tx.QueryRow(ctx, stPathCTE+`
		SELECT s.status::text, COALESCE(s.number, ''), COALESCE(s.fiscal_year, ''), COALESCE(f.name, ''), COALESCE(t.name, ''),
		       r.path, s.created_at, `+stUser("cu")+`, s.created_by::text,
		       s.booked_at, `+stUser("bu")+`, COALESCE(s.booked_by::text, ''),
		       s.cancelled_at, `+stUser("au")+`, COALESCE(s.cancelled_by::text, ''), COALESCE(s.cancel_reason, ''),
		       s.reversed_at, `+stUser("ru")+`, COALESCE(s.reversed_by::text, ''), COALESCE(s.reversed_reason, ''),
		       EXISTS (SELECT 1 FROM inventory_session_events e WHERE e.session_id = s.id AND e.kind IN ('booked', 'cancelled') AND e.details ? 'legacy'),
		       COALESCE(s.from_node_id::text, ''), COALESCE(s.to_node_id::text, ''), COALESCE(s.root_node_id::text, '')
		  FROM inventory_sessions s
		  LEFT JOIN storage_nodes f ON f.id = s.from_node_id
		  LEFT JOIN storage_nodes t ON t.id = s.to_node_id
		  LEFT JOIN p r ON r.id = s.root_node_id
		  LEFT JOIN users cu ON cu.id = s.created_by
		  LEFT JOIN users bu ON bu.id = s.booked_by
		  LEFT JOIN users au ON au.id = s.cancelled_by
		  LEFT JOIN users ru ON ru.id = s.reversed_by
		 WHERE s.id = $1::uuid`, sessionID).Scan(
		&d.Status, &d.Number, &d.FiscalYear, &from, &to, &root, &createdAt, &d.CreatedBy, &meta.Creator,
		&bookedAt, &bookedBy, &bookedID, &cancelledAt, &cancelledBy, &cancelledID, &cancelReason,
		&reversedAt, &d.ReversedBy, &reversedID, &reversedReason, &meta.Legacy, &fromID, &toID, &rootID)
	if err != nil {
		return nil, meta, err
	}
	snap, err := loadStocktakeSnapshot(ctx, tx, sessionID, "booked", "cancelled")
	if err != nil {
		return nil, meta, err
	}
	from, to, root = snap.name(fromID, from), snap.name(toID, to), snap.path(rootID, root)
	d.CreatedBy, d.ReversedBy = snap.user(meta.Creator, d.CreatedBy), snap.user(reversedID, d.ReversedBy)
	bookedBy, cancelledBy = snap.user(bookedID, bookedBy), snap.user(cancelledID, cancelledBy)
	d.CreatedAt = createdAt.UTC()
	switch {
	case len(root) > 0:
		d.Place = strings.Join(root, " › ")
	case to != "" && to != from:
		d.Place = from + " – " + to
	default:
		d.Place = from
	}
	switch d.Status {
	case "booked", "reversed": // das Protokoll zeigt den gebuchten Stand; das Storno hat einen Nachtrag
		d.Status, d.ClosedAt, d.ClosedBy, meta.Closer = "booked", utcPtr(bookedAt), bookedBy, bookedID
	case "cancelled":
		d.ClosedAt, d.ClosedBy, meta.Closer, d.CancelReason = utcPtr(cancelledAt), cancelledBy, cancelledID, cancelReason
	}
	d.ReversedAt, d.ReversedReason, meta.Undoer = utcPtr(reversedAt), reversedReason, reversedID

	if err := stLoadRows(ctx, tx, sessionID, snap, d); err != nil {
		return nil, meta, err
	}
	counters, err := inventory.StocktakeCountersTx(ctx, tx, sessionID)
	if err != nil {
		return nil, meta, err
	}
	for _, c := range counters {
		d.Counters = append(d.Counters, stDocCounter{Name: snap.user(c.UserID, c.Name), Confirmed: c.Confirmed, ConfirmedAt: utcPtr(c.ConfirmedAt)})
	}
	if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT text_version FROM inventory_confirmations WHERE session_id = $1::uuid ORDER BY confirmed_at DESC, id DESC LIMIT 1), '')`,
		sessionID).Scan(&d.ConfirmVersion); err != nil {
		return nil, meta, err
	}
	var details []byte
	var exceptionID string
	err = tx.QueryRow(ctx, `SELECT COALESCE(e.reason, ''), e.details, COALESCE(e.user_id::text, ''), `+stUser("u")+`
		  FROM inventory_session_events e LEFT JOIN users u ON u.id = e.user_id
		 WHERE e.session_id = $1::uuid AND e.kind = 'booked_unconfirmed' ORDER BY e.created_at DESC, e.id DESC LIMIT 1`, sessionID).
		Scan(&d.ExceptionReason, &details, &exceptionID, &d.ExceptionBy)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return nil, meta, err
	default:
		var x struct {
			Names []string `json:"names"`
		}
		if err := json.Unmarshal(details, &x); err != nil {
			return nil, meta, err
		}
		d.ExceptionMissing = x.Names
		d.ExceptionBy = snap.user(exceptionID, d.ExceptionBy)
	}
	return d, meta, nil
}

// stLoadRows: Zeilen der Zählliste mit allen Zähleinträgen, in Baumreihenfolge.
func stLoadRows(ctx context.Context, tx pgx.Tx, sessionID string, snap stSnapshot, d *stDocument) error {
	rows, err := tx.Query(ctx, stPathCTE+`
		SELECT i.id::text, p.path, COALESCE(sp.part_number, ''), COALESCE(sp.name, ''), COALESCE(sp.unit, ''), sp.id IS NOT NULL,
		       i.expected_qty::float8, i.counted_qty::float8,
		       CASE WHEN s.status::text = 'open' THEN CASE WHEN sp.price > 0 THEN sp.price END ELSE i.unit_price END::float8,
		       s.status::text = 'open' OR i.price_source IS NOT NULL,
		       CASE WHEN s.status::text = 'open' THEN COALESCE((SELECT sum(r.qty) FROM spare_part_reservations r
		                 WHERE r.part_id = i.part_id AND r.storage_node_id = i.storage_node_id), 0) ELSE 0 END::float8,
		       COALESCE(i.part_id::text, ''), i.storage_node_id::text
		  FROM inventory_session_items i
		  JOIN inventory_sessions s ON s.id = i.session_id
		  JOIN p ON p.id = i.storage_node_id
		  LEFT JOIN spare_parts sp ON sp.id = i.part_id
		 WHERE i.session_id = $1::uuid`, sessionID)
	if err != nil {
		return err
	}
	type item struct {
		id   string
		path []string
		row  stDocRow
	}
	var items []*item
	byID := map[string]*item{}
	for rows.Next() {
		x := &item{}
		r := &x.row
		var partID, nodeID string
		if err := rows.Scan(&x.id, &x.path, &r.Number, &r.Name, &r.Unit, &r.HasPart, &r.Expected, &r.Counted, &r.Price, &r.PriceKnown, &r.Reserved, &partID, &nodeID); err != nil {
			rows.Close()
			return err
		}
		snap.part(partID, &r.Number, &r.Name, &r.Unit)
		x.path = snap.path(nodeID, x.path)
		r.Path = strings.Join(x.path, " › ")
		items, byID[x.id] = append(items, x), x
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	entries, err := tx.Query(ctx, `SELECT e.item_id::text, e.counted_qty::float8, `+stUser("u")+`, e.counted_at, e.source = 'legacy',
		       e.counted_by IS NULL, COALESCE(e.counted_by::text, '')
		  FROM inventory_count_entries e LEFT JOIN users u ON u.id = e.counted_by
		 WHERE e.session_id = $1::uuid ORDER BY e.counted_at, e.id`, sessionID)
	if err != nil {
		return err
	}
	defer entries.Close()
	for entries.Next() {
		var id, userID string
		var e stDocEntry
		var unnamed bool
		if err := entries.Scan(&id, &e.Qty, &e.By, &e.At, &e.Legacy, &unnamed, &userID); err != nil {
			return err
		}
		e.By = snap.user(userID, e.By)
		e.At = e.At.UTC()
		d.Unnamed = d.Unnamed || e.Legacy || unnamed
		if x := byID[id]; x != nil {
			x.row.Entries = append(x.row.Entries, e)
		}
	}
	if err := entries.Err(); err != nil {
		return err
	}
	slices.SortStableFunc(items, func(a, b *item) int {
		if c := comparePaths(a.path, b.path); c != 0 {
			return c
		}
		return comparePaths([]string{a.row.Name, a.row.Number, a.id}, []string{b.row.Name, b.row.Number, b.id})
	})
	for _, x := range items {
		d.Rows = append(d.Rows, x.row)
	}
	return nil
}

// stLoadStorno: die Gegenbuchungen eines Stornos.
func stLoadStorno(ctx context.Context, tx pgx.Tx, sessionID string, snap stSnapshot, d *stDocument) error {
	rows, err := tx.Query(ctx, stPathCTE+`
		SELECT p.path, COALESCE(sp.part_number, ''), COALESCE(sp.name, ''), COALESCE(sp.unit, ''),
		       (m.qty_after - m.qty_before)::float8, m.unit_price::float8, m.value_delta::float8,
		       COALESCE(m.part_id::text, ''), m.storage_node_id::text
		  FROM stock_movements m
		  JOIN p ON p.id = m.storage_node_id
		  LEFT JOIN spare_parts sp ON sp.id = m.part_id
		 WHERE m.stocktake_id = $1::uuid AND m.type::text = 'storno'
		 ORDER BY sp.name, m.id`, sessionID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type line struct {
		path []string
		s    stDocStorno
	}
	var lines []line
	for rows.Next() {
		var l line
		var partID, nodeID string
		if err := rows.Scan(&l.path, &l.s.Number, &l.s.Name, &l.s.Unit, &l.s.Qty, &l.s.Price, &l.s.Value, &partID, &nodeID); err != nil {
			return err
		}
		snap.part(partID, &l.s.Number, &l.s.Name, &l.s.Unit)
		l.path = snap.path(nodeID, l.path)
		l.s.Path = strings.Join(l.path, " › ")
		lines = append(lines, l)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	slices.SortStableFunc(lines, func(a, b line) int { return comparePaths(a.path, b.path) })
	for _, l := range lines {
		d.Storno = append(d.Storno, l.s)
	}
	return nil
}

// stocktakeHeader: Firmenkopf – gehört nicht zu den festgeschriebenen Daten.
func (h *Handler) stocktakeHeader(ctx context.Context, d *stDocument) {
	cp := h.company(ctx)
	d.Company = companyPrintFor(cp)
	if d.Company.Name == "" {
		d.Company.Name = h.branding().AppName
	}
	d.Legal, d.Logo = companyLegalLine(cp), h.exportLogoFile()
}

// ── Ablegen ──────────────────────────────────────────────────

// loadStocktakeReversal: die Daten des Storno-Nachtrags – Stammdaten mit dem Stand des Stornos.
func (h *Handler) loadStocktakeReversal(ctx context.Context, tx pgx.Tx, sessionID string) (*stDocument, stDocMeta, error) {
	d, meta, err := h.loadStocktakeDocument(ctx, tx, sessionID)
	if err != nil {
		return nil, meta, err
	}
	snap, err := loadStocktakeSnapshot(ctx, tx, sessionID, "reversed")
	if err != nil {
		return nil, meta, err
	}
	d.ReversedBy = snap.user(meta.Undoer, d.ReversedBy)
	return d, meta, stLoadStorno(ctx, tx, sessionID, snap, d)
}

// storeStocktakeDocument erzeugt Protokoll oder Storno-Nachtrag und legt den Anhang samt Prüfsumme
// in tx an (stocktakeProtocolMaker). Geändert oder gelöscht werden kann er danach nicht mehr.
func (h *Handler) storeStocktakeDocument(ctx context.Context, tx pgx.Tx, sessionID, docKind string) error {
	d, meta, err := h.loadStocktakeDocument(ctx, tx, sessionID)
	if err != nil {
		return err
	}
	h.stocktakeHeader(ctx, d)
	var data []byte
	var name, caption, by, base string
	switch docKind {
	case stocktakeDocProtocol:
		if d.Status == "open" {
			return errors.New("eine offene Inventur hat noch kein Protokoll")
		}
		if meta.Legacy {
			now := time.Now().UTC()
			d.Late = &now
		}
		data, err = renderStocktakeProtocol(d)
		name, caption, base, by = "Inventurprotokoll "+d.Number+".pdf", "Inventurprotokoll", "protokoll", meta.Closer
	case stocktakeDocReversal:
		if d.ReversedAt == nil {
			return errors.New("die Inventur ist nicht storniert")
		}
		if d, meta, err = h.loadStocktakeReversal(ctx, tx, sessionID); err != nil {
			return err
		}
		h.stocktakeHeader(ctx, d)
		var file, sum string
		err = tx.QueryRow(ctx, `SELECT filename, COALESCE(sha256, '') FROM attachments
			WHERE ref_type = $1 AND ref_id = $2::uuid AND doc_kind = $3`, refStocktake, sessionID, stocktakeDocProtocol).Scan(&file, &sum)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			if !meta.Legacy { // der Nachtrag ließe sich nicht mehr ändern
				return errors.New("das Protokoll fehlt noch")
			}
			d.Original = "kein Protokoll vorhanden"
		case err != nil:
			return err
		default:
			d.Original = file + ", SHA-256 " + sum
		}
		data, err = renderStocktakeReversal(d)
		name, caption, base, by = "Storno-Nachtrag "+d.Number+".pdf", "Storno-Nachtrag", "storno", meta.Undoer
	default:
		return fmt.Errorf("unbekannte Dokumentart %q", docKind)
	}
	if err != nil {
		return fmt.Errorf("pdf erzeugen: %w", err)
	}
	if by == "" {
		by = meta.Creator
	}
	return insertStocktakeFile(ctx, tx, sessionID, docKind, base, ".pdf", name, "application/pdf", caption, by, data)
}

// insertStocktakeFile schreibt die Datei (nie über eine vorhandene) und trägt sie mit Prüfsumme ein.
func insertStocktakeFile(ctx context.Context, tx pgx.Tx, sessionID, docKind, base, ext, filename, mimetype, caption, userID string, data []byte) error {
	dir := filepath.Join(attachments.UploadDir, refStocktake, sessionID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, base+"-"+randomHex(8)+ext)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		os.Remove(path)
		return err
	}
	sum := sha256.Sum256(data)
	_, err := tx.Exec(ctx, `INSERT INTO attachments (id, ref_type, ref_id, filename, filepath, mimetype, size_bytes, caption, doc_kind, sha256, created_by)
		VALUES (pdh_uuid_v7(), $1, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10::uuid)`,
		refStocktake, sessionID, filename, filepath.ToSlash(path), mimetype, len(data), caption, docKind, hex.EncodeToString(sum[:]), userID)
	if err != nil {
		os.Remove(path)
	}
	return err
}

// stocktakeDocuments erzeugt nach Buchen, Abbrechen oder Stornieren gleich die fälligen
// Dokumente. Ein Fehler hält den Vorgang nicht auf – der stündliche Nachlauf holt sie nach.
func (h *Handler) stocktakeDocuments(ctx context.Context, sessionID string) {
	if h.db == nil || h.stocktakeProtocol == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	log := componentLog("inventurprotokoll")
	rows, err := h.db.Query(ctx, `SELECT DISTINCT kind, details ? 'legacy' FROM inventory_session_events
		WHERE session_id = $1::uuid AND kind IN ('booked', 'cancelled', 'reversed') ORDER BY 1`, sessionID)
	if err != nil {
		log.Error().Err(err).Str("inventur", sessionID).Msg("verlauf nicht lesbar")
		return
	}
	var due []string // „booked“/„cancelled“ kommen vor „reversed“: erst das Protokoll, dann der Nachtrag
	for rows.Next() {
		var kind string
		var legacy bool
		if err := rows.Scan(&kind, &legacy); err != nil {
			break
		}
		switch {
		case legacy:
		case kind == "reversed":
			due = append(due, stocktakeDocReversal)
		default:
			due = append(due, stocktakeDocProtocol)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		log.Error().Err(err).Str("inventur", sessionID).Msg("verlauf nicht lesbar")
		return
	}
	for _, kind := range due {
		if _, err := h.ensureStocktakeProtocol(ctx, sessionID, kind); err != nil {
			log.Warn().Err(err).Str("inventur", sessionID).Str("art", kind).Msg("protokoll nicht erzeugt")
		}
	}
}

// StocktakeClosed: nach Buchen oder Abbrechen über die Schnittstelle (main.go).
func (h *Handler) StocktakeClosed(ctx context.Context, sessionID string) {
	h.stocktakeDocuments(ctx, sessionID)
}

// ── Rechte ───────────────────────────────────────────────────

const stocktakeDocNoPerm = "Inventur nicht gefunden, oder dir fehlt das Recht dazu."

// stocktakeDocAccess: Unterlagen sieht, wer an allen Lagerorten der Inventur inventory.book hat
// oder an allen inventory.audit (Abteilungsebene). items: Teile fremder Abteilungen neutral
// benannt (hidden = es gab welche). code != 0: abgelehnt.
func (h *Handler) stocktakeDocAccess(r *http.Request, id string) (req *http.Request, items []*inventory.StocktakeItem, hidden bool, code int, msg string) {
	fail := func(code int, msg string) (*http.Request, []*inventory.StocktakeItem, bool, int, string) {
		return nil, nil, false, code, msg
	}
	readFail := func(err error) (*http.Request, []*inventory.StocktakeItem, bool, int, string) {
		componentLog("inventurprotokoll").Error().Err(err).Str("inventur", id).Msg("rechte nicht prüfbar")
		return fail(http.StatusInternalServerError, "Die Unterlagen sind gerade nicht lesbar.")
	}
	if !isUUIDString(id) {
		return fail(http.StatusNotFound, stocktakeDocNoPerm)
	}
	req, c, m := h.stockAPIReq(r)
	if c != 0 {
		return fail(c, m)
	}
	if h.rbac == nil || getUser(req).IsSystemUser {
		return fail(http.StatusForbidden, stocktakeDocNoPerm)
	}
	items, err := h.inv.GetStocktakeItems(req.Context(), id)
	if err != nil {
		return readFail(err)
	}
	if len(items) == 0 {
		return fail(http.StatusNotFound, stocktakeDocNoPerm)
	}
	var nodes []string
	for _, it := range items {
		if n := strings.ToLower(it.StorageNodeID); !slices.Contains(nodes, n) {
			nodes = append(nodes, n)
		}
	}
	u := getUser(req)
	check, ok := h.recordPermBatch(req.Context(), u.ID, string(u.Role), "storage", nodes)
	if !ok {
		return fail(http.StatusInternalServerError, "Die Unterlagen sind gerade nicht lesbar.")
	}
	everywhere := func(perm string) bool {
		return !slices.ContainsFunc(nodes, func(n string) bool { return !check(n, perm) })
	}
	if !everywhere("inventory.book") && !everywhere("inventory.audit") {
		return fail(http.StatusForbidden, stocktakeDocNoPerm)
	}
	if h.stocktakeBlind(req, id) { // Gesamtinventur: der abgegebene Teil wird blind geprüft – keine Unterlagen mit Soll und Ist
		return fail(http.StatusConflict, "Der Teil der Gesamtinventur wird gerade geprüft. Die Unterlagen gibt es nach dem Buchen oder Zurückgeben.")
	}
	if err := h.InventoryStocktakeItems(req, items); err != nil {
		return readFail(err)
	}
	hidden = slices.ContainsFunc(items, func(it *inventory.StocktakeItem) bool { return it.PartHidden })
	return req, items, hidden, 0, ""
}

const stocktakeDocForeign = "Diese Unterlage nennt Ersatzteile einer anderen Abteilung – dafür fehlt dir das Recht."

func (h *Handler) stocktakeDocError(w http.ResponseWriter, r *http.Request, code int, msg string) {
	http.Error(w, tr(h.requestLang(r), msg), code)
}

func (h *Handler) stocktakeDocFail(w http.ResponseWriter, r *http.Request, id string, err error) {
	componentLog("inventurprotokoll").Error().Err(err).Str("inventur", id).Msg("unterlage nicht erzeugt oder gelesen")
	h.stocktakeDocError(w, r, http.StatusInternalServerError, "Die Unterlage konnte nicht erstellt werden. Bitte später erneut versuchen.")
}

// ── Ansehen und Hochladen ────────────────────────────────────

// stServe liefert die Datei aus; der Fehler sagt, dass sie nicht (ganz) hinausging.
func stServe(w http.ResponseWriter, filename, mimetype string, data []byte) error {
	w.Header().Set("Content-Type", mimetype)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": filename}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	if _, err := w.Write(data); err != nil {
		return err
	}
	if err := http.NewResponseController(w).Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

// stocktakeDocSnapshot: Daten in einem Stand lesen (nur lesend).
func (h *Handler) stocktakeDocSnapshot(ctx context.Context, id string) (*stDocument, stDocMeta, error) {
	tx, err := h.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, stDocMeta{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	d, meta, err := h.loadStocktakeDocument(ctx, tx, id)
	if err == nil {
		h.stocktakeHeader(ctx, d)
	}
	return d, meta, err
}

// StocktakeCountListPDF: GET /inventory/stocktake/{id}/countlist[?ohne_soll=1]
func (h *Handler) StocktakeCountListPDF(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	req, items, hidden, code, msg := h.stocktakeDocAccess(r, id)
	if code != 0 {
		h.stocktakeDocError(w, r, code, msg)
		return
	}
	d, _, err := h.stocktakeDocSnapshot(req.Context(), id)
	if err != nil {
		h.stocktakeDocFail(w, r, id, err)
		return
	}
	if hidden { // Teile fremder Abteilungen ohne Namen
		visible := map[string]bool{}
		for _, it := range items {
			if !it.PartHidden {
				visible[it.PartName+"\x00"+it.PartNumber] = true
			}
		}
		for i := range d.Rows {
			if row := &d.Rows[i]; row.HasPart && !visible[row.Name+"\x00"+row.Number] {
				row.Name, row.Number = "Ersatzteil einer anderen Abteilung", ""
			}
		}
	}
	data, err := renderStocktakeCountList(d, r.URL.Query().Get("ohne_soll") != "1")
	if err != nil {
		h.stocktakeDocFail(w, r, id, err)
		return
	}
	_ = stServe(w, "Zählliste "+d.Number+".pdf", "application/pdf", data)
}

// StocktakeProtocolPDF: GET /inventory/stocktake/{id}/protocol – offen: Entwurf (nicht
// gespeichert); abgeschlossen: die gespeicherte Datei, fehlt sie, wird sie jetzt erzeugt.
func (h *Handler) StocktakeProtocolPDF(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	req, _, hidden, code, msg := h.stocktakeDocAccess(r, id)
	if code == 0 && hidden {
		code, msg = http.StatusForbidden, stocktakeDocForeign
	}
	if code != 0 {
		h.stocktakeDocError(w, r, code, msg)
		return
	}
	ctx := req.Context()
	d, meta, err := h.stocktakeDocSnapshot(ctx, id)
	if err != nil {
		h.stocktakeDocFail(w, r, id, err)
		return
	}
	if d.Status == "open" {
		data, err := renderStocktakeProtocol(d)
		if err != nil {
			h.stocktakeDocFail(w, r, id, err)
			return
		}
		_ = stServe(w, "Entwurf Inventurprotokoll "+d.Number+".pdf", "application/pdf", data)
		return
	}
	att, err := h.stocktakeFileID(ctx, id, stocktakeDocProtocol)
	if err == nil && att == "" {
		switch {
		case meta.Legacy && printRunOf(r) != nil: // noch nicht abgelegt: zeigen, was „Protokoll ablegen“ ablegt
			run := printRunOf(r)
			run.note = "Dieses Protokoll ist noch nicht abgelegt. Bis dahin trägt jede Seite den Aufdruck „Entwurf“, danach „Kopie“."
			run.deposit = &printDeposit{Action: "/inventory/stocktake/" + id + "/protocol", Label: "Protokoll ablegen"}
			now := time.Now().UTC()
			d.Late = &now
			h.serveStocktakeUnstored(w, r, id, d, printDraftMark)
			return
		case meta.Legacy:
			h.stocktakeDocError(w, r, http.StatusNotFound, "Für eine Inventur von vor der Festschreibung wird das Protokoll nur auf Knopfdruck erstellt.")
			return
		case h.Mirror().On:
			h.stocktakeDocError(w, r, http.StatusConflict, "Das Protokoll ist noch nicht erstellt. Bitte am aktiven Server öffnen.")
			return
		case printPreviewing(r): // abgelegt wird es erst mit dem ersten Ausdruck
			run := printRunOf(r)
			run.note, run.single = stocktakeFirstPrint, true
			h.serveStocktakeUnstored(w, r, id, d, stCopyMark)
			return
		}
		if _, err = h.ensureStocktakeProtocol(ctx, id, stocktakeDocProtocol); err == nil {
			att, err = h.stocktakeFileID(ctx, id, stocktakeDocProtocol)
		}
	}
	if err != nil || att == "" {
		h.stocktakeDocFail(w, r, id, fmt.Errorf("protokoll fehlt: %w", err))
		return
	}
	h.serveStocktakeFile(w, r.WithContext(ctx), id, att)
}

const stocktakeFirstPrint = "Der erste Ausdruck ist das Original, jeder weitere eine Kopie. Diese Vorschau trägt deshalb den Vermerk „Kopie“."

// serveStocktakeUnstored: das Protokoll, wie es abgelegt würde, mit Aufdruck mark – ohne es zu speichern.
func (h *Handler) serveStocktakeUnstored(w http.ResponseWriter, r *http.Request, id string, d *stDocument, mark string) {
	data, err := renderStocktakeProtocol(d)
	if err == nil {
		data, err = stampPDF(r.Context(), data, mark)
	}
	if err != nil {
		h.stocktakeDocFail(w, r, id, err)
		return
	}
	_ = stServe(w, "Inventurprotokoll "+d.Number+" ("+mark+").pdf", "application/pdf", data)
}

// stocktakeFileID: der Anhang dieser Art ("" = keiner).
func (h *Handler) stocktakeFileID(ctx context.Context, sessionID, docKind string) (string, error) {
	var id string
	err := h.db.QueryRow(ctx, `SELECT id::text FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid AND doc_kind = $3 ORDER BY created_at, id LIMIT 1`,
		refStocktake, sessionID, docKind).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

const stocktakeBadScan = "Diese Datei ist verschlüsselt, mit einem Schutz versehen oder beschädigt und wurde nicht gespeichert. Bitte ohne Kennwort und Schutz neu speichern oder neu scannen."

const stocktakeNoCopy = "Diese Datei ist verschlüsselt oder beschädigt und lässt sich nicht als „Kopie“ kennzeichnen. Sie wird deshalb nicht ausgegeben."

// serveStocktakeFile liefert einen Anhang der Inventur, nur wenn er zu seiner Prüfsumme passt. Es ist
// der einzige Weg zu diesen Dateien und entscheidet über Original oder „Kopie“ (stocktake_stamp.go).
func (h *Handler) serveStocktakeFile(w http.ResponseWriter, r *http.Request, sessionID, attID string) {
	var filename, path, mimetype, want, docKind string
	var created time.Time
	var legacy bool
	err := h.db.QueryRow(r.Context(), `SELECT filename, filepath, mimetype, COALESCE(sha256, ''), doc_kind, created_at,
			EXISTS (SELECT 1 FROM inventory_session_events e WHERE e.session_id = a.ref_id AND e.kind IN ('booked', 'cancelled') AND e.details ? 'legacy')
		FROM attachments a
		WHERE id = $1::uuid AND ref_type = $2 AND ref_id = $3::uuid AND starts_with(COALESCE(doc_kind, ''), 'stocktake_')`,
		attID, refStocktake, sessionID).Scan(&filename, &path, &mimetype, &want, &docKind, &created, &legacy)
	if errors.Is(err, pgx.ErrNoRows) {
		h.stocktakeDocError(w, r, http.StatusNotFound, "Unterlage nicht gefunden.")
		return
	}
	if err != nil {
		h.stocktakeDocFail(w, r, sessionID, err)
		return
	}
	data, err := os.ReadFile(filepath.FromSlash(path))
	if err != nil {
		componentLog("inventurprotokoll").Error().Err(err).Str("inventur", sessionID).Msg("datei der unterlage fehlt")
		h.stocktakeDocError(w, r, http.StatusNotFound, "Die Datei zu dieser Unterlage fehlt auf dem Server.")
		return
	}
	if sum := sha256.Sum256(data); want == "" || !strings.EqualFold(hex.EncodeToString(sum[:]), want) {
		componentLog("inventurprotokoll").Error().Str("inventur", sessionID).Str("anhang", attID).Msg("prüfsumme der unterlage stimmt nicht")
		h.stocktakeDocError(w, r, http.StatusConflict, "Die gespeicherte Datei passt nicht mehr zu ihrer Prüfsumme und wird nicht angezeigt.")
		return
	}
	alwaysCopy := docKind == stocktakeDocSigned || (docKind == stocktakeDocProtocol && legacy) || h.Mirror().On
	isCopy := alwaysCopy || !stDelivers(r)
	if run := printRunOf(r); run != nil && !alwaysCopy {
		// Die Vorschau verbraucht das Original nicht; vom Original gibt es nur ein Exemplar
		var gone bool
		if err := h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM inventory_session_events
			WHERE session_id = $1::uuid AND kind = $2 AND details ->> 'doc' = $3)`, sessionID, stocktakePrinted, docKind).Scan(&gone); err != nil {
			h.stocktakeDocFail(w, r, sessionID, err)
			return
		}
		if !gone {
			run.single = true
			run.note = stocktakeFirstPrint
		}
		isCopy = isCopy || !run.confirmed
	}
	var original pgx.Tx // das Original ist vorgemerkt, bis die Datei hinausging
	if !isCopy {
		if original, err = h.takeStocktakeOriginal(r.Context(), sessionID, docKind, getUser(r).ID); err != nil {
			h.stocktakeDocFail(w, r, sessionID, err)
			return
		}
		isCopy = original == nil
	}
	if isCopy {
		if data, err = stampStocktakeCopy(r.Context(), data, mimetype, created); err != nil {
			componentLog("inventurprotokoll").Warn().Err(err).Str("inventur", sessionID).Str("anhang", attID).Msg("unterlage nicht als kopie zu kennzeichnen")
			h.stocktakeDocError(w, r, http.StatusConflict, stocktakeNoCopy)
			return
		}
		filename, mimetype = strings.TrimSuffix(filename, filepath.Ext(filename))+" ("+stCopyMark+").pdf", "application/pdf"
	}
	if original == nil {
		_ = stServe(w, filename, mimetype, data)
		return
	}
	ctx := context.WithoutCancel(r.Context())
	defer original.Rollback(ctx) //nolint:errcheck
	if err := stServe(w, filename, mimetype, data); err != nil {
		componentLog("inventurprotokoll").Warn().Err(err).Str("inventur", sessionID).Str("anhang", attID).Msg("original nicht ausgeliefert")
		return
	}
	if r.Context().Err() != nil {
		return
	}
	if err := original.Commit(ctx); err != nil {
		componentLog("inventurprotokoll").Error().Err(err).Str("inventur", sessionID).Str("anhang", attID).Msg("ausgabe des originals nicht festgehalten")
	}
}

// StocktakeDocumentFile: GET /inventory/stocktake/{id}/documents/{att}
func (h *Handler) StocktakeDocumentFile(w http.ResponseWriter, r *http.Request) {
	id, att := chi.URLParam(r, "id"), chi.URLParam(r, "att")
	req, _, hidden, code, msg := h.stocktakeDocAccess(r, id)
	if code == 0 && hidden {
		code, msg = http.StatusForbidden, stocktakeDocForeign
	}
	if code == 0 && !isUUIDString(att) {
		code, msg = http.StatusNotFound, "Unterlage nicht gefunden."
	}
	if code != 0 {
		h.stocktakeDocError(w, r, code, msg)
		return
	}
	h.serveStocktakeFile(w, req, id, att)
}

// StocktakeProtocolCreate: POST /inventory/stocktake/{id}/protocol – für Inventuren von vor der
// Festschreibung (FE-34). Erstellen darf, wer das Protokoll auch sehen darf; es trägt „Kopie“.
func (h *Handler) StocktakeProtocolCreate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	req, _, hidden, code, msg := h.stocktakeDocAccess(r, id)
	if code == 0 && hidden {
		code, msg = http.StatusForbidden, stocktakeDocForeign
	}
	if code != 0 {
		h.stocktakeDocError(w, r, code, msg)
		return
	}
	var closed bool
	err := h.db.QueryRow(req.Context(), `SELECT status::text <> 'open' FROM inventory_sessions WHERE id = $1::uuid`, id).Scan(&closed)
	if err == nil && closed && printJobOf(r) == "" { // erst ansehen, dann ablegen
		http.Redirect(w, r, "/inventory/stocktake/"+id+"/protocol", http.StatusSeeOther)
		return
	}
	if err == nil && !closed {
		h.stocktakeDocError(w, r, http.StatusConflict, "Eine offene Inventur hat noch kein Protokoll.")
		return
	}
	if err != nil {
		h.stocktakeDocFail(w, r, id, err)
		return
	}
	// je Kennung einmal; das Anlegen selbst ist ohnehin nur einmal möglich
	ctx, cancel := context.WithTimeout(req.Context(), depositLimit)
	defer cancel()
	job, target, state, err := h.printDepositClaim(ctx, req)
	if err != nil {
		h.stocktakeDocFail(w, r, id, err)
		return
	}
	if state != printStateNew {
		msg, ok := depositAnswer(state)
		key := "err"
		if ok {
			key = "msg"
		}
		stocktakeDocBack(w, r, id, key, tr(h.requestLang(r), msg))
		return
	}
	stored := printStateNew
	defer func() { h.printSettle(job, target, stored, "") }()
	if _, err = h.ensureStocktakeProtocol(ctx, id, stocktakeDocProtocol); err != nil {
		h.stocktakeDocFail(w, r, id, err)
		return
	}
	stored = printStateOK
	componentLog("inventurprotokoll").Info().Str("inventur", id).Str("von", getUser(req).ID).Msg("protokoll nachträglich erstellt")
	stocktakeDocBack(w, r, id, "msg", tr(h.requestLang(r), "Protokoll erstellt."))
}

func stocktakeDocBack(w http.ResponseWriter, r *http.Request, id, key, text string) {
	http.Redirect(w, r, "/inventory/stocktake/"+id+"?"+url.Values{key: {text}}.Encode(), http.StatusSeeOther)
}

// stScanTypes: erlaubte Dateiarten des Scans (am Inhalt erkannt, nicht am Namen).
var stScanTypes = map[string]string{"application/pdf": ".pdf", "image/jpeg": ".jpg", "image/png": ".png"}

// StocktakeScanUpload: POST /inventory/stocktake/{id}/scan – unterschriebenes Protokoll oder
// Zählblatt ablegen. Danach nicht mehr löschbar.
func (h *Handler) StocktakeScanUpload(w http.ResponseWriter, r *http.Request) {
	id, lang := chi.URLParam(r, "id"), h.requestLang(r)
	req, items, _, code, msg := h.stocktakeDocAccess(r, id)
	if code == 0 {
		nodes := make([]string, len(items))
		for i, it := range items {
			nodes[i] = it.StorageNodeID
		}
		code, msg = h.InventoryStocktakeAllowed(req, nodes)
	}
	if code != 0 {
		h.stocktakeDocError(w, r, code, msg)
		return
	}
	back := func(text string) { stocktakeDocBack(w, r, id, "err", tr(lang, text)) }
	r.Body = http.MaxBytesReader(w, r.Body, attachments.MaxFileBytes+1<<20)
	file, _, err := r.FormFile("file")
	if err != nil {
		back("Bitte eine Datei wählen (PDF, JPG oder PNG, höchstens 20 MB).")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, attachments.MaxFileBytes+1))
	if err != nil || len(data) == 0 || len(data) > attachments.MaxFileBytes {
		back("Bitte eine Datei wählen (PDF, JPG oder PNG, höchstens 20 MB).")
		return
	}
	mimetype := http.DetectContentType(data)
	ext, ok := stScanTypes[mimetype]
	if !ok {
		back("Nur PDF, JPG oder PNG sind als Scan möglich.")
		return
	}
	// ein Scan wird nur als Kopie ausgegeben und lässt sich nicht löschen: was sich nicht
	// kennzeichnen lässt, gar nicht erst ablegen
	if _, err := stampStocktakeCopy(req.Context(), data, mimetype, time.Now()); err != nil {
		componentLog("inventurprotokoll").Warn().Err(err).Str("inventur", id).Msg("scan abgelehnt, nicht zu kennzeichnen")
		back(stocktakeBadScan)
		return
	}
	err = pgx.BeginFunc(req.Context(), h.db, func(tx pgx.Tx) error {
		var number string
		var count int
		if err := tx.QueryRow(req.Context(), `SELECT COALESCE(s.number, ''),
				(SELECT count(*) FROM attachments a WHERE a.ref_type = $2 AND a.ref_id = s.id AND a.doc_kind = $3)
			FROM inventory_sessions s WHERE s.id = $1::uuid FOR UPDATE`, id, refStocktake, stocktakeDocSigned).Scan(&number, &count); err != nil {
			return err
		}
		return insertStocktakeFile(req.Context(), tx, id, stocktakeDocSigned, "scan", ext,
			fmt.Sprintf("Unterschrieben %s (%d)%s", number, count+1, ext), mimetype, "Unterschriebener Scan", getUser(req).ID, data)
	})
	if err != nil {
		componentLog("inventurprotokoll").Error().Err(err).Str("inventur", id).Msg("scan nicht gespeichert")
		back("Die Datei konnte nicht gespeichert werden.")
		return
	}
	stocktakeDocBack(w, r, id, "msg", tr(lang, "Scan gespeichert. Er lässt sich nicht mehr löschen."))
}

// ── Seite ────────────────────────────────────────────────────

type stDocLink struct {
	Label, URL, Name, When string
	Note                   string // Original oder Kopie
}

// stocktakeProofData: der Abschnitt „Nachweis“ auf der Seite der Zählliste.
type stocktakeProofData struct {
	Docs []stDocLink
	Late bool // Altinventur ohne Protokoll: Knopf zum Erstellen (FE-34)
	Open bool
	Make bool // abgeschlossen, noch ohne Protokoll: der Link erzeugt es
}

// stocktakeOriginals: wer die Originale gezogen hat, je Dokumentart.
func (h *Handler) stocktakeOriginals(ctx context.Context, sessionID string) (map[string]stPrint, error) {
	rows, err := h.db.Query(ctx, `SELECT COALESCE(e.details ->> 'doc', ''), `+stUser("u")+`, e.created_at
		FROM inventory_session_events e LEFT JOIN users u ON u.id = e.user_id
		WHERE e.session_id = $1::uuid AND e.kind = $2`, sessionID, stocktakePrinted)
	if err != nil {
		return nil, err
	}
	out := map[string]stPrint{}
	var kind string
	var p stPrint
	_, err = pgx.ForEachRow(rows, []any{&kind, &p.By, &p.At}, func() error {
		out[kind] = p
		return nil
	})
	return out, err
}

type stPrint struct {
	By string
	At time.Time
}

// stDocName: Dateiname ohne die Art davor – die Liste „Nachweis“ nennt sie schon als Überschrift.
func stDocName(kind, filename string) string {
	switch kind {
	case stocktakeDocProtocol:
		return strings.TrimPrefix(filename, "Inventurprotokoll ")
	case stocktakeDocReversal:
		return strings.TrimPrefix(filename, "Storno-Nachtrag ")
	}
	return strings.TrimPrefix(filename, "Unterschrieben ")
}

func (h *Handler) stocktakeProof(r *http.Request, sessionID string, open bool) (stocktakeProofData, error) {
	out, lang := stocktakeProofData{Open: open}, h.requestLang(r)
	var legacy bool
	if err := h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM inventory_session_events
		WHERE session_id = $1::uuid AND kind IN ('booked', 'cancelled') AND details ? 'legacy')`, sessionID).Scan(&legacy); err != nil {
		return out, err
	}
	printed, err := h.stocktakeOriginals(r.Context(), sessionID)
	if err != nil {
		return out, err
	}
	note := func(kind string) string {
		switch {
		case kind == stocktakeDocSigned:
			return tr(lang, "Wird immer als Kopie ausgegeben – das Original ist das Papier.")
		case kind == stocktakeDocProtocol && legacy:
			return tr(lang, "Wird immer als Kopie ausgegeben – die Inventur ist älter als die Festschreibung.")
		}
		if p, ok := printed[kind]; ok {
			return fmt.Sprintf(tr(lang, "Original gedruckt von %s am %s – jeder weitere Ausdruck ist eine Kopie."), p.By, stTime(p.At))
		}
		return tr(lang, "Der erste Ausdruck ist das Original, jeder weitere eine Kopie.")
	}
	rows, err := h.db.Query(r.Context(), `SELECT id::text, COALESCE(doc_kind, ''), filename, created_at FROM attachments
		WHERE ref_type = $1 AND ref_id = $2::uuid AND starts_with(COALESCE(doc_kind, ''), 'stocktake_') ORDER BY created_at, id`, refStocktake, sessionID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	hasProtocol := false
	for rows.Next() {
		var id, kind, name string
		var at time.Time
		if err := rows.Scan(&id, &kind, &name, &at); err != nil {
			return out, err
		}
		label := tr(lang, "Unterschriebener Scan")
		switch kind {
		case stocktakeDocProtocol:
			label, hasProtocol = tr(lang, "Inventurprotokoll"), true
		case stocktakeDocReversal:
			label = tr(lang, "Storno-Nachtrag")
		}
		out.Docs = append(out.Docs, stDocLink{Label: label, Name: stDocName(kind, name), When: stTime(at), Note: note(kind),
			URL: "/inventory/stocktake/" + sessionID + "/documents/" + id})
	}
	if err := rows.Err(); err != nil || open || hasProtocol {
		return out, err
	}
	if legacy {
		_, _, hidden, code, _ := h.stocktakeDocAccess(r, sessionID)
		out.Late = code == 0 && !hidden
	}
	out.Make = !legacy
	return out, nil
}
