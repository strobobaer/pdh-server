package web

import (
	"net/http"

	"pdh/internal/modules/it"
)

// Projektmodus B1, Aufgabe 8: IT-Geräte und Messstellen folgen nur ihren eigenen Rechten
// (constructionExempt, Entscheidung des Anwenders 05.12.2026: „Sichtbar mit Fachrecht“). Ihre
// Anlage nennen sie Nicht-Mitgliedern ohne Sonderrecht aber nur als Pfad bis zum obersten Knoten
// im Bau mit „– Im Bau“ (Festlegung 13): Der oberste Knoten steht ohnehin ausgegraut im Baum,
// Unteranlagen bleiben verborgen – weder Name noch Pfad noch Verweis.

// constructionLabelText: Schild hinter dem Pfad bzw. allein, wenn kein Pfad bekannt ist.
const constructionLabelText = "Im Bau"

// constructionLabelOf: Anzeige einer gesperrten Anlage aus dem Pfad ihres obersten Knotens im Bau.
func constructionLabelOf(rootPath string) string {
	if rootPath == "" {
		return constructionLabelText
	}
	return rootPath + " – " + constructionLabelText
}

// constructionLabelFor (rein): Anzeige der Anlage infraID für die Sicht cs. Nicht gesperrt:
// fullPath unverändert, false. Gesperrt: Pfad bis einschließlich des obersten Knotens im Bau
// (rootPath) mit „– Im Bau“, true; ohne Stand, ohne bekannten obersten Knoten oder bei einem
// Lesefehler nur „Im Bau“ (gesperrt, nie offen).
func constructionLabelFor(cs constructionSight, infraID, fullPath string, rootPath func(rootID string) (string, error)) (string, bool) {
	id := constructionUUID(infraID)
	if id == "" || !cs.Locked(id) {
		return fullPath, false
	}
	root := cs.Root[id]
	if cs.Broken || root == "" || rootPath == nil {
		return constructionLabelOf(""), true
	}
	p, err := rootPath(root)
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("anlage im bau: pfad des obersten knotens laden")
		return constructionLabelOf(""), true
	}
	return constructionLabelOf(p), true
}

// constructionLabeler: Anzeige von Anlagen an IT-Geräten und Messstellen für die angemeldete
// Person – eine Sicht und je oberstem Knoten eine Abfrage je Anfrage (für Listen).
func (h *Handler) constructionLabeler(r *http.Request) func(infraID, fullPath string) (string, bool) {
	cs := h.constructionSight(r)
	paths := map[string]string{}
	rootPath := func(root string) (string, error) {
		if p, ok := paths[root]; ok {
			return p, nil
		}
		var p string
		if err := h.db.QueryRow(r.Context(), `SELECT COALESCE(`+assetPathExpr("$1::uuid")+`, '')`, root).Scan(&p); err != nil {
			return "", err
		}
		paths[root] = p
		return p, nil
	}
	return func(infraID, fullPath string) (string, bool) {
		if !cs.Active() {
			return fullPath, false
		}
		return constructionLabelFor(cs, infraID, fullPath, rootPath)
	}
}

// constructionInfraLabel: Anzeige der Anlage infraID (Text, title, data-*, JSON, CSV) an einem
// IT-Gerät oder einer Messstelle. locked: Die Person sieht die Anlage nicht – ein Verweis geht
// dann nur auf die Hinweisseite des obersten Knotens (constructionInfraLink).
func (h *Handler) constructionInfraLabel(r *http.Request, infraID, fullPath string) (label string, locked bool) {
	return h.constructionLabeler(r)(infraID, fullPath)
}

// constructionInfraLink: Verweis auf die Anlage infraID für die angemeldete Person. Nicht gesperrt:
// normal ("/a/<id>" bzw. wie übergeben); gesperrt: Hinweisseite des obersten Knotens im Bau, ohne
// bekannten obersten Knoten kein Verweis ("").
func constructionInfraLink(cs constructionSight, infraID, normal string) string {
	id := constructionUUID(infraID)
	if id == "" || !cs.Locked(id) {
		return normal
	}
	if root := cs.Root[id]; root != "" && !cs.Broken {
		return "/infrastructure/" + root
	}
	return ""
}

// itInfraLabel: Anzeige der Anlage eines IT-Geräts über einen Labeler (constructionLabeler).
func itInfraLabel(label func(infraID, fullPath string) (string, bool), a *it.Asset) string {
	if a == nil || a.InfrastructureID == nil {
		return ""
	}
	s, _ := label(*a.InfrastructureID, a.InfraName)
	return s
}
