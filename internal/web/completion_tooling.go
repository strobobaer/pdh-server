package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
)

// Fertigstellen der Aufgabe eines Schärfauftrags: Der Assistent fragt je Werkzeug nach dem Ergebnis. Geprüft wird vor dem ersten
// Schreiben, gebucht nach dem Abschluss in einer eigenen Transaktion. Scheitert sie (jemand hat inzwischen gebucht), bleibt die Aufgabe
// abgeschlossen und der Auftrag steht unter „Ergebnis fehlt“. Wer ohne diesen Schritt abschließt (App, KI-Zugang, Terminal), landet dort ebenso.

type completionToolItem struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Kind   string `json:"kind"`
	Last   string `json:"last"`
	Retire bool   `json:"retire"`  // false: nur vorschlagen
	NoHome bool   `json:"no_home"` // ohne Stammplatz: geschärft nur mit Lagerort
}

type completionTooling struct {
	Number  string               `json:"number"`
	URL     string               `json:"url"`
	Items   []completionToolItem `json:"items"`
	Choices []map[string]string  `json:"reasons"`
	Storage []map[string]string  `json:"storages"` // nur, wenn ein Werkzeug keinen Stammplatz hat
	order   toolingOrderRow
}

// completionToolResult: Ergebnis eines Werkzeugs aus dem Assistenten.
type completionToolResult struct {
	ID     string `json:"id"`
	Last   string `json:"last"`
	Result string `json:"result"`
	Reason string `json:"reason"`
	Size   string `json:"size"`
	Cost   string `json:"cost"`
	Note   string `json:"note"`
}

// completionToolingOf: offene Werkzeuge des Schärfauftrags zu dieser Aufgabe, für die die Person das Ergebnis buchen darf; nil = keine.
func (h *Handler) completionToolingOf(r *http.Request, k completionKind, id string) (*completionTooling, error) {
	ctx := r.Context()
	if k.Type != "task" || h.db == nil || h.rbac == nil || boardCompleteFrom(ctx) || !h.toolingMay(r, permToolingSharpen) {
		return nil, nil
	}
	var order string
	err := h.db.QueryRow(ctx, `SELECT o.id::text FROM tooling_orders o WHERE o.task_id = $1::uuid AND o.cancelled_at IS NULL
		AND EXISTS (SELECT 1 FROM tooling_order_items x WHERE x.order_id = o.id AND x.result = 'open')`, id).Scan(&order)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	o, places, err := h.toolingOrderFor(r, order)
	if err != nil || o == nil {
		return nil, err
	}
	var list []toolingItem
	for _, x := range o.Items {
		list = append(list, toolingItem{ID: x.ID})
	}
	last, err := h.toolingLastSteps(ctx, list)
	if err != nil {
		return nil, err
	}
	noHome := false
	out := &completionTooling{Number: o.Number, URL: o.URL(), order: *o}
	for _, x := range o.Items {
		if x.Open() && h.toolingCan(r, permToolingSharpen, x.ID) {
			noHome = noHome || x.StorageID == ""
			out.Items = append(out.Items, completionToolItem{NoHome: x.StorageID == "", ID: x.ID, Label: joinSub(x.Number, x.Name), Kind: x.Kind, Last: last[x.ID], Retire: h.toolingCan(r, permToolingRetire, x.ID)})
		}
	}
	if len(out.Items) == 0 {
		return nil, nil
	}
	for _, o := range toolingReasonOptions(h, ctx, "retire") {
		out.Choices = append(out.Choices, map[string]string{"id": o.Value, "name": o.Label})
	}
	if noHome {
		for _, o := range h.toolingSharpenStorages(r, places.storages) {
			out.Storage = append(out.Storage, map[string]string{"id": o.Value, "name": o.Label})
		}
	}
	return out, nil
}

// completionToolingCheck prüft die Ergebnisse, bevor etwas geschrieben wird. nil ohne Fehler = nichts zu buchen.
func (h *Handler) completionToolingCheck(r *http.Request, k completionKind, id string, in *completionRequest) ([]tooling.ResultInput, error) {
	if in.Tooling == nil || !in.Finish {
		return nil, nil
	}
	t, err := h.completionToolingOf(r, k, id)
	if err != nil {
		return nil, err
	}
	if t == nil {
		if len(*in.Tooling) > 0 { // inzwischen hat jemand anderes gebucht oder das Recht fehlt
			return nil, tooling.ErrStale
		}
		return nil, nil
	}
	f := url.Values{}
	for _, x := range *in.Tooling {
		i := slices.IndexFunc(t.Items, func(y completionToolItem) bool { return y.ID == x.ID })
		if i < 0 || t.Items[i].Last != x.Last {
			return nil, tooling.ErrStale
		}
		for key, v := range map[string]string{"erg": x.Result, "letzter": x.Last, "grund": x.Reason, "size": x.Size, "cost": x.Cost, "note": x.Note} {
			f.Set(key+"_"+x.ID, v)
		}
	}
	for _, x := range t.Items {
		if f.Get("erg_"+x.ID) == "" {
			return nil, uiError("Bitte für jedes Werkzeug ein Ergebnis wählen.")
		}
	}
	list, err := toolingResultForm(t.order, f)
	if err != nil {
		return nil, err
	}
	// Die Buchung folgt erst nach dem Abschluss: Ein fehlender Lagerort muss jetzt auffallen.
	for i, x := range list {
		if j := slices.IndexFunc(t.Items, func(y completionToolItem) bool { return y.ID == x.ItemID }); x.Result != tooling.ResSharpened || !t.Items[j].NoHome {
			continue
		}
		if !slices.ContainsFunc(t.Storage, func(o map[string]string) bool { return o["id"] == in.ToolingStorage }) {
			return nil, uiError("Bitte einen Lagerort wählen.")
		}
		list[i].StorageID = in.ToolingStorage
	}
	// Alles Übrige (Maß, Grund, Rechte, Zeitpunkt) prüft ein Probelauf der Buchung selbst
	if err := h.toolingTryResults(r, list); err != nil {
		return nil, err
	}
	return list, nil
}

// completionBodyLimit: Obergrenze der Anfrage. Nur der Schärfauftrag braucht mehr: je Werkzeug eine Bemerkung (2000 Zeichen).
func (h *Handler) completionBodyLimit(ctx context.Context, k completionKind, id string) int64 {
	const base = 64 << 10
	if k.Type != "task" || h.db == nil {
		return base
	}
	var n int64
	if err := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM tooling_order_items x JOIN tooling_orders o ON o.id = x.order_id WHERE o.task_id = $1::uuid AND x.result = 'open'`, id).Scan(&n); err != nil {
		return base
	}
	return base + n*(2000*6+1024) // 6: ein Zeichen als \uXXXX
}

// completionToolingBook bucht nach dem Abschluss; der Text ist der Hinweis, wenn es nicht ging.
func (h *Handler) completionToolingBook(r *http.Request, lang string, list []tooling.ResultInput) string {
	if len(list) == 0 {
		return ""
	}
	r = r.WithContext(context.WithoutCancel(r.Context())) // die Aufgabe ist schon abgeschlossen
	if err := h.toolingBookResults(r, nil, list, nil); err != nil {
		return tr(lang, "Abgeschlossen, aber die Ergebnisse der Werkzeuge wurden nicht gebucht: %s Bitte im Schärfauftrag nachtragen.", toolingErr(lang, err))
	}
	return ""
}
