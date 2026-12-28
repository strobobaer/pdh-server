package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

// Abschließen über den KI-Zugang – für work_finish und maint_finish derselbe Weg: der Assistent im
// Web (CompletionWeb). Reserviertes Material wird beim Abschluss zu einer bleibenden Buchung; die
// Person muss es vorher gehört haben (use_reserved, gebunden an den „stand“).

// mcpRecorder: nimmt die Antwort des Abschluss-Assistenten entgegen.
type mcpRecorder struct {
	code   int
	body   bytes.Buffer
	header http.Header
}

func (m *mcpRecorder) Header() http.Header         { return m.header }
func (m *mcpRecorder) WriteHeader(code int)        { m.code = code }
func (m *mcpRecorder) Write(b []byte) (int, error) { return m.body.Write(b) }

// mcpReservedPart: ein am Vorgang reserviertes oder vorgemerktes Teil.
type mcpReservedPart struct {
	ID     string  `json:"id"`
	PartID string  `json:"part_id"`
	Part   string  `json:"part"`
	Number string  `json:"number,omitempty"`
	Qty    float64 `json:"qty"`
	Unit   string  `json:"unit,omitempty"`
	Place  string  `json:"place,omitempty"`
}

func (p mcpReservedPart) String() string {
	s := strings.TrimSpace(formatQty(p.Qty)+" "+p.Unit) + " " + mcpPlain(p.Part)
	if p.Number != "" {
		s += " (" + mcpPlain(p.Number) + ")"
	}
	if p.Place != "" {
		s += " aus " + mcpPlain(p.Place)
	}
	return s
}

// mcpReservedParts: was beim Abschluss des Vorgangs verbraucht würde.
func (h *Handler) mcpReservedParts(ctx context.Context, kind, id string) ([]mcpReservedPart, error) {
	ref := mcpScopeRef(kind)
	rows, err := h.db.Query(ctx, `SELECT m.id::text, m.part_id::text, COALESCE(sp.name, ''), COALESCE(sp.part_number, ''), m.qty::float8,
			COALESCE(sp.unit, ''), COALESCE(sn.name, '')
		FROM `+mcpPendingTable(kind)+` m LEFT JOIN spare_parts sp ON sp.id = m.part_id LEFT JOIN storage_nodes sn ON sn.id = m.storage_node_id
		WHERE m.`+actionModules[ref].FK+` = $1::uuid ORDER BY sp.name, m.id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []mcpReservedPart
	for rows.Next() {
		var p mcpReservedPart
		if err := rows.Scan(&p.ID, &p.PartID, &p.Part, &p.Number, &p.Qty, &p.Unit, &p.Place); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func mcpReservedText(parts []mcpReservedPart) string {
	var l []string
	for _, p := range parts {
		l = append(l, p.String())
	}
	return strings.Join(l, "; ")
}

// mcpMaterialAnswer: Angaben zum Material gegen das Reservierte. Ein Fehler heißt: nichts geschrieben.
func mcpMaterialAnswer(parts []mcpReservedPart, noParts, useReserved bool) error {
	switch {
	case len(parts) == 0 && useReserved:
		return errors.New("Am Vorgang ist kein Material reserviert – use_reserved weglassen. Nichts geändert.")
	case len(parts) == 0:
		return nil // ob „kein Material“ fehlt, sagt der Assistent
	case noParts:
		return &mcpDetailError{msg: fmt.Sprintf("Am Vorgang ist noch Material reserviert (%d) – „kein Material“ passt nicht dazu. Nichts geändert.", len(parts)),
			detail: "Reserviert: " + mcpReservedText(parts) + ". Die Person fragen: verbraucht (use_reserved=true) oder im PDH am Vorgang zurückgeben."}
	case !useReserved:
		return &mcpDetailError{msg: fmt.Sprintf("Am Vorgang ist Material reserviert (%d). Beim Abschließen wird es als Verbrauch gebucht; das lässt sich nicht zurücknehmen. Nichts geändert.", len(parts)),
			detail: "Reserviert: " + mcpReservedText(parts) + ". Diese Teile der Person nennen und nur nach ihrer Zustimmung mit use_reserved=true abschließen."}
	}
	return nil
}

func (h *Handler) mcpWorkFinish(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	kind, id, p, err := h.mcpWorkOpen(r, a)
	if err != nil {
		return "", err
	}
	return h.mcpFinish(r, a, kind, id, p)
}

// mcpFinish: Vorgang ist geöffnet und geprüft (mcpWorkOpen bzw. mcpMaintOpen).
func (h *Handler) mcpFinish(r *http.Request, a mcpArgs, kind, id string, p appWorkPerms) (string, error) {
	mu := mcpWorkLock(kind, id)
	mu.Lock()
	defer mu.Unlock()
	ctx := r.Context()
	if p.Closed {
		return "", errors.New("Der Vorgang ist bereits abgeschlossen oder archiviert.")
	}
	if !p.Finish {
		return "", errors.New("Keine Berechtigung, diesen Vorgang abzuschließen.")
	}
	if err := h.mcpCheckStand(ctx, a, kind, id); err != nil {
		return "", err
	}
	comment, err := mcpWorkText(a.Str("comment"), appTextMax, "Kommentar")
	if err != nil {
		return "", err
	}
	cause, err := mcpWorkText(a.Str("root_cause"), appTextMax, "Ursache")
	if err != nil {
		return "", err
	}
	parts, err := h.mcpReservedParts(ctx, kind, id)
	if err != nil {
		componentLog("mcp").Error().Err(err).Str("id", id).Msg("reserviertes material lesen")
		return "", errors.New("Das reservierte Material konnte nicht gelesen werden – bitte später erneut versuchen. Nichts geändert.")
	}
	if err := mcpMaterialAnswer(parts, a.Bool("no_parts"), a.Bool("use_reserved")); err != nil {
		return "", err
	}
	if err := h.mcpWaitingStock(r, kind, id); err != nil {
		return "", err
	}
	plan, err := h.mcpFinishTime(r, a, kind, id)
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(completionRequest{Finish: true, Comment: comment, RootCause: cause, NoParts: a.Bool("no_parts"),
		DowntimeMin: a.Int("downtime_minutes", 0, 0, completionDowntimeMaxMin)})
	if err != nil {
		return "", err
	}
	// Derselbe Weg wie der Assistent im Web: Prüfungen und Abschluss. Zeit bucht er hier nicht – sie wird danach
	// vorgeschlagen und wartet auf die Bestätigung der Person.
	rc := chi.NewRouteContext()
	rc.URLParams.Add("type", kind)
	rc.URLParams.Add("id", id)
	req := r.Clone(context.WithValue(context.WithValue(ctx, chi.RouteCtxKey, rc), completionProposedKey{}, true))
	req.Method = http.MethodPost
	req.Body = io.NopCloser(bytes.NewReader(body))
	rec := &mcpRecorder{code: http.StatusOK, header: http.Header{}}
	h.CompletionWeb(rec, req)
	var res struct {
		Success bool   `json:"success"`
		Closed  bool   `json:"closed"`
		Error   string `json:"error"`
		Message string `json:"message"`
		Warning string `json:"warning"`
	}
	if err := json.Unmarshal(rec.body.Bytes(), &res); err != nil || rec.code >= 300 || !res.Success {
		if res.Error == "" {
			res.Error = "Abschließen fehlgeschlagen."
		}
		return "", errors.New(res.Error + " (Angaben: comment, root_cause, no_parts, minutes)")
	}
	text := strings.TrimSpace(res.Message + " " + res.Warning)
	extra := map[string]any{"closed": res.Closed}
	if res.Warning != "" {
		extra["warning"] = res.Warning
	}
	if !res.Closed {
		// „success“ heißt hier nur: Der Kommentar ist gespeichert, der Vorgang ist noch offen. Kein Fehler, damit
		// der neue Stand mitkommt. Zeit wird erst nach einem gelungenen Abschluss vorgeschlagen.
		mcpAddRef(r, kind+":"+id)
		extra["ok"] = false
		if text == "" {
			text = "Gespeichert, aber noch nicht abgeschlossen."
		}
		return h.mcpWorkResultWith(ctx, kind, id, text+" (Der Vorgang ist weiter offen. Der Kommentar ist gespeichert, Arbeitszeit ist weder gebucht noch vorgeschlagen – beim nächsten Versuch wieder angeben.)", extra)
	}
	h.mcpWorkHistory(r, kind, id, "Abgeschlossen")
	if text == "" {
		text = "Abgeschlossen."
	}
	if plan != nil {
		area := "" // eigene Zeit gehört zum Abschluss und braucht den Bereich „Zeiten“ nicht
		if kind == "maintenance" {
			area = mcpAreaMaint
		}
		extra["time_booked"] = false
		if pid, err := h.mcpTimeAdd(r, area, *plan); err != nil {
			// Der Abschluss steht schon – das muss die Person wissen, sonst fehlt ihre Zeit.
			extra["warning"] = strings.TrimSpace(res.Warning + " Die Arbeitszeit ist weder gebucht noch vorgeschlagen (" + err.Error() + ") – bitte im PDH unter Zeiterfassung selbst eintragen.")
		} else {
			extra["time_proposal"] = h.mcpBookingURL(r, pid)
			text += " Die Arbeitszeit ist noch NICHT gebucht: Sie wartet 24 Stunden im PDH auf die Bestätigung durch die Person."
		}
	}
	return h.mcpWorkResultWith(ctx, kind, id, text, extra)
}
