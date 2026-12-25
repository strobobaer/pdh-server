package web

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/attachments"
)

// Aufgeklappte Listenzeile (0.82.332, Anwender 22.12.2026: „kein Button mehr Ansehen, sondern einfach ein Klick darauf
// klappt auf … je nach Berechtigung bleiben bei Nichtberechtigung Reiter ausgegraut“):
//   - Layout „row“ des Lesebereichs (?layout=row an /work/{art}/{id}/feed): Infos | Meldungen und darunter eine
//     Reiterleiste mit denselben Reitern wie die Detailseite (workDetailTabs). Reiter ohne Recht bleiben sichtbar,
//     sind aber ausgegraut und laden nichts (rowTabsFill, serverseitig je Datensatz).
//   - Die Flächen laden beim ersten Anklicken von den vorhandenen Fragmenten der Detailseite (Zeit, Feldsätze,
//     Verknüpfungen, Historie) bzw. von /work/{art}/{id}/pane/{docs|parts}; jedes Fragment prüft sein Recht selbst.
//   - Fertigstellen und Zuweisen stehen in der obersten Zeile der Listenzeile (workRowActs, work_row_acts.go).

// rowTab: ein Reiter der aufgeklappten Zeile. Src leer = ausgegraut (Why nennt den Grund).
type rowTab struct {
	Key, Label, Icon, Src string
	Off                   bool
	Why                   string
}

// rowTabKeys: Reiter je Art in der Reihenfolge der Detailseite – nur die, die als Fläche eines Fragments taugen
// (Übersicht, Bearbeiten, Meldungen, Copilot, Plan, Meilensteine bleiben der Detailseite und dem Menüband).
var rowTabKeys = map[string][]string{
	"fault":       {"parts", "time", "fields", "docs", "links", "history"},
	"ticket":      {"parts", "time", "fields", "docs", "links", "history"},
	"task":        {"parts", "time", "fields", "docs", "links", "history"},
	"maintenance": {"parts", "time", "fields", "docs", "links", "history"},
	setupRef:      {"fields", "docs", "links", "history"},
	"project":     {"fields", "docs", "links", "history"},
	"kvp":         {"fields", "docs", "links", "history"},
}

// rowTabInfo: Beschriftung und Symbol eines Reiters aus der Reiterliste der Detailseiten (nie eine zweite Liste).
func rowTabInfo(key string) (label, icon string) {
	for _, t := range workDetailTabs["ticket"] {
		if t.Key == key {
			return t.Label, t.Icon
		}
	}
	return key, "ti-point"
}

// rowTabSrc: Adresse des Fragments einer Fläche.
func rowTabSrc(k workKind, id, key string) string {
	mod, eid := k.Module, url.PathEscape(id)
	switch key {
	case "time":
		return "/time/ziel/" + url.PathEscape(k.Key) + "/" + eid
	case "fields", "links", "history":
		return "/records/" + key + "/" + url.PathEscape(mod) + "/" + eid
	case "docs", "parts":
		return "/work/" + url.PathEscape(k.Key) + "/" + eid + "/pane/" + key
	}
	return ""
}

// rowTabOK: darf die Person diese Fläche sehen? Dieselbe Regel wie das jeweilige Fragment (Zeit: timeTargetViewOK,
// Feldsätze und Verknüpfungen: canViewRecord, Historie: historyModules, Dokumente: apiAttachmentView), je Datensatz
// und damit mit Abteilung und Bau-Sperre. Die Fragmente prüfen beim Laden noch einmal.
func (h *Handler) rowTabOK(r *http.Request, k workKind, id, key string) bool {
	switch key {
	case "time":
		return h.timeTargetViewOK(r, timeTarget{Kind: k.Key, ID: id})
	case "fields", "links":
		m, ok := fieldModuleByKey(k.Module)
		return ok && h.canViewRecord(r, m, id)
	case "history":
		m, ok := historyModules[k.Module]
		return ok && m.Can(h, r, id)
	case "docs":
		return apiAttachmentKinds[k.Module] && h.apiAttachmentView(r, k.Module, id)
	case "parts":
		return h.hasPermRec(r, "inventory.view", k.Module, id)
	}
	return false
}

// rowLayout: ?layout=row – der Lesebereich als aufgeklappte Listenzeile (nicht in Kachel, Board und Leitstand).
func rowLayout(r *http.Request) bool { return r.URL.Query().Get("layout") == "row" }

// rowTabsFill setzt die Reiter der aufgeklappten Zeile (nur Layout „row“).
func (h *Handler) rowTabsFill(r *http.Request, d *workFeedData) {
	if d.Layout != "row" || d.ID == "" {
		return
	}
	why := tr(d.Lang, "Dafür fehlt dir das Recht")
	for _, key := range rowTabKeys[d.Kind.Key] {
		label, icon := rowTabInfo(key)
		t := rowTab{Key: key, Label: label, Icon: icon}
		if h.rowTabOK(r, d.Kind, d.ID, key) {
			t.Src = rowTabSrc(d.Kind, d.ID, key)
		} else {
			t.Off, t.Why = true, why
		}
		d.RowTabs = append(d.RowTabs, t)
	}
}

// rowDocsData: Daten der Fläche „Dokumente“ in der aufgeklappten Zeile.
type rowDocsData struct {
	Lang   string
	Docs   []feedDoc
	Detail string
}

func (d rowDocsData) Language() string { return d.Lang }

// rowPartsData: Daten der Fläche „Ersatzteile“.
type rowPartsData struct {
	Lang   string
	Detail string
}

func (d rowPartsData) Language() string { return d.Lang }

// WorkRowPane: GET /work/{kind}/{id}/pane/{tab} – die Flächen „Dokumente“ und „Ersatzteile“ der aufgeklappten
// Zeile. Sicht wie die Kurzansicht (Abteilung, Ansichtsrecht, Bau-Sperre), dann das Recht der Fläche; sonst 404
// bzw. 403, nie ein Inhalt.
func (h *Handler) WorkRowPane(w http.ResponseWriter, r *http.Request) {
	key, id, tab := chi.URLParam(r, "kind"), chi.URLParam(r, "id"), chi.URLParam(r, "tab")
	k, ok := workKinds[key]
	if !ok {
		k, ok = feedMoreKind(key)
	}
	if !ok || h.db == nil || !bareUUIDRe.MatchString(id) || (tab != "docs" && tab != "parts") || !rowHasTab(k.Key, tab) {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	if s := h.requestScope(r); s != nil && !h.recordInScope(ctx, s, k.Module, id) {
		http.NotFound(w, r)
		return
	}
	if !h.canViewRec(r, k.Module, id) || !h.workKindViewOK(r, k, id) {
		http.NotFound(w, r)
		return
	}
	if !h.rowTabOK(r, k, id, tab) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	lang := h.requestLang(r)
	detail := strings.TrimRight(k.Detail, "/")
	if detail != "" {
		detail += "/" + id
	}
	w.Header().Set("Cache-Control", "no-store")
	if tab == "parts" {
		h.renderFragment(w, "wa-row-parts", rowPartsData{Lang: lang, Detail: detail})
		return
	}
	d := rowDocsData{Lang: lang, Detail: detail}
	list, err := attachments.NewRepository(h.db).List(ctx, k.Module, id)
	if err != nil {
		http.Error(w, plainErr(err), http.StatusInternalServerError)
		return
	}
	hidden, err := h.hiddenProtocolFiles(ctx, h.constructionSight(r))
	if err != nil {
		http.Error(w, plainErr(err), http.StatusInternalServerError)
		return
	}
	for _, a := range list {
		if hidden[a.ID] {
			continue
		}
		d.Docs = append(d.Docs, feedDoc{Name: strings.TrimSpace(a.Filename), URL: a.URL, Image: a.IsImage, When: a.CreatedAt.Local().Format("02.01.2006")})
	}
	h.renderFragment(w, "wa-row-docs", d)
}

// rowHasTab: gibt es diese Fläche bei der Art?
func rowHasTab(kind, tab string) bool {
	for _, t := range rowTabKeys[kind] {
		if t == tab {
			return true
		}
	}
	return false
}
