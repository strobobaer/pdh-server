package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/namerange"
	"pdh/internal/core/storage"
)

// Lagerverwaltung → „Sammelanlegen“ (Ziel + Ebene 1 von–bis + optional Ebene 2
// von–bis) und Kopieren eines Knotens samt Unterknoten (storage/bulk.go).

// storageTarget: Auswahl „Ziel“ in den Dialogen (alles außer Plätzen).
type storageTarget struct {
	ID, Path, Type string
	Depth          int
}

var storageDepth = map[string]int{"lagerort": 0, "regal": 1, "fach": 2, "platz": 3}

func storageTargets(tree []StorageNodeView) []storageTarget {
	var out []storageTarget
	var walk func(ns []StorageNodeView, prefix string)
	walk = func(ns []StorageNodeView, prefix string) {
		for _, n := range ns {
			p := n.Name
			if prefix != "" {
				p = prefix + " › " + n.Name
			}
			if n.Type != "platz" {
				out = append(out, storageTarget{ID: n.ID, Path: p, Type: n.Type, Depth: storageDepth[n.Type]})
			}
			walk(n.Children, p)
		}
	}
	walk(tree, "")
	return out
}

func (h *Handler) canEditStorage(r *http.Request) bool { return h.hasPerm(r, "inventory.edit") }

func storageBack(w http.ResponseWriter, r *http.Request, msg string, err error) {
	q := url.Values{}
	if err != nil {
		q.Set("err", upperFirst(err.Error()))
	} else {
		q.Set("msg", msg)
	}
	http.Redirect(w, r, "/storage?"+q.Encode(), http.StatusSeeOther)
}

func rangeFromForm(r *http.Request, key string) namerange.Spec {
	return namerange.Spec{Prefix: r.FormValue(key + "_prefix"), From: r.FormValue(key + "_from"), To: r.FormValue(key + "_to"), Suffix: r.FormValue(key + "_suffix")}
}

// namesFromForm: Reihe aus Präfix/von/bis; ohne „von“ ist das Präfix der Name.
func namesFromForm(r *http.Request, key string) ([]string, error) {
	s := rangeFromForm(r, key)
	if s.Empty() {
		if name := strings.TrimSpace(s.Prefix + s.Suffix); name != "" {
			return []string{name}, nil
		}
		return nil, nil
	}
	return s.Expand()
}

func bulkMsg(what string, res storage.BulkResult) string {
	msg := fmt.Sprintf("%s: %d angelegt", what, res.Created)
	if res.Skipped > 0 {
		msg += fmt.Sprintf(", %d gab es schon", res.Skipped)
	}
	return msg
}

// StorageBulkWeb: POST /storage/bulk
// Recht inventory.edit in der Abteilung des Ziels (die neuen Orte erben sie).
func (h *Handler) StorageBulkWeb(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	if !h.hasPermRec(r, "inventory.edit", "storage", r.FormValue("parent_id")) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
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
	parent := r.FormValue("parent_id")
	if err != nil {
		storageBulkBack(w, r, parent, "", err)
		return
	}
	treeMoveMu.Lock() // das Ziel nicht zugleich verschieben (tree_move.go)
	defer treeMoveMu.Unlock()
	if ok, why := h.storageNewDeptOK(r, parent); !ok {
		storageBulkBack(w, r, parent, "", errors.New(why))
		return
	}
	res, err := h.storage.BulkCreate(r.Context(), r.FormValue("parent_id"),
		storage.BulkLevel{Type: storage.NodeType(r.FormValue("l1_type")), Names: n1},
		storage.BulkLevel{Type: storage.NodeType(r.FormValue("l2_type")), Names: n2},
		r.FormValue("l2_join"), r.FormValue("l2_sep"), getUser(r).ID)
	if err == nil {
		h.addHistory(r.Context(), "storage", r.FormValue("parent_id"), "update", "", "", "", bulkMsg("Sammelanlegen", res), getUser(r).ID)
	}
	storageBulkBack(w, r, parent, bulkMsg("Sammelanlegen", res), err)
}

// storageBulkBack: zurück zur Lagerverwaltung mit offenem Dialog „Sammelanlegen“ –
// Ergebnis bzw. Fehler stehen im Dialog („Weitere anlegen“ oder „Fertig“), der
// Zielknoten wird im Baum angesprungen und hervorgehoben.
func storageBulkBack(w http.ResponseWriter, r *http.Request, parent, msg string, err error) {
	q := url.Values{"bulk": {"1"}}
	if parent != "" {
		q.Set("open", parent)
	}
	if err != nil {
		q.Set("bulkerr", upperFirst(err.Error()))
	} else {
		q.Set("bulkdone", msg)
	}
	frag := ""
	if parent != "" {
		frag = "#storage-bulk"
	}
	http.Redirect(w, r, "/storage?"+q.Encode()+frag, http.StatusSeeOther)
}

// StorageCopyWeb: POST /storage/{id}/copy – Recht inventory.edit in der Abteilung der Quelle;
// die Kopie (ohne eigene Abteilung) erbt die des Ziels, das storageDeptChangeOK prüft.
func (h *Handler) StorageCopyWeb(w http.ResponseWriter, r *http.Request) {
	src := chi.URLParam(r, "id")
	if !h.hasPermRec(r, "inventory.edit", "storage", src) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	names, err := namesFromForm(r, "c")
	if err == nil && len(names) == 0 {
		err = errors.New("Name oder „von–bis“ für die Kopie angeben")
	}
	if err != nil {
		storageBack(w, r, "", err)
		return
	}
	var target *string
	if t := r.FormValue("target_id"); t != "" {
		target = &t
	} else if !h.stockPermAll(r, "inventory.create") {
		// ganz oben entsteht die Kopie ohne Abteilung (für alle sichtbar) – wie ein neuer oberster
		// Lagerort ohne Abteilung nur mit inventory.create überall (Entscheidung 5)
		storageBack(w, r, "", errors.New(tr(h.requestLang(r), "Eine Kopie ganz oben hat keine Abteilung (für alle sichtbar) – das darf nur, wer überall Lagerorte anlegen darf. Bitte ein Ziel wählen.")))
		return
	}
	treeMoveMu.Lock() // Quelle und Ziel nicht zugleich verschieben (tree_move.go)
	defer treeMoveMu.Unlock()
	_, srcEff, err := h.storageDeptOf(r.Context(), src)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilung des lagerorts laden")
		storageBack(w, r, "", errors.New(tr(h.requestLang(r), "Die Abteilung des Lagerorts konnte nicht gelesen werden.")))
		return
	}
	targetID := ""
	if target != nil {
		targetID = *target
	}
	// die Kopie wie ein Ort mit der Abteilung der Quelle, der unter das Ziel verschoben wird
	if ok, why := h.storageDeptChange(r, srcEff, "", "", targetID); !ok {
		storageBack(w, r, "", errors.New(why))
		return
	}
	res, err := h.storage.Copy(r.Context(), src, target, names, r.FormValue("children") == "1", getUser(r).ID)
	storageBack(w, r, bulkMsg("Kopiert", res), err)
}

// storageNewDeptOK: dürfen unter parent neue Orte entstehen (sie erben dessen Abteilung)?
// Nur mit inventory.edit in der wirksamen Abteilung des Ziels (storageDeptChangeOK, Regel 3).
func (h *Handler) storageNewDeptOK(r *http.Request, parent string) (bool, string) {
	if parent == "" {
		return true, "" // BulkCreate verlangt ein Ziel und meldet den Fehler selbst
	}
	return h.storageDeptChange(r, "", "", "", parent)
}
