package web

import (
	"context"
	"strings"
)

// Projektmodus B1 (Aufgabe 11): Hinweise, Erinnerungen und Push-Alarme zu Anlagen im Bau gehen
// nur an Projektmitglieder. Sonst erführe ein Nichtmitglied über den Chat-Text oder die Push-
// Nachricht Namen und Titel, die ihm die Sperre in allen Listen vorenthält.

// constructionRecipients filtert die vorgesehenen Empfänger (uids) für einen Datensatz.
//   - Datensatz-Typen aus constructionExempt, Datensätze ohne Anlage und Anlagen außerhalb eines
//     Baus: unverändert.
//   - Anlage im Bau: nur Personen, die am Projekt beteiligt sind (Sicht project_people). Bleibt
//     niemand übrig, obwohl jemand vorgesehen war, geht der Hinweis an die Projektleitung.
//   - Ist der Stand der Anlagen im Bau oder die Anlage des Datensatzes nicht lesbar, ist das
//     Projekt unbekannt: niemand.
//
// Der Stand kommt aus dem Zwischenspeicher (constructionSnap), je Aufruf höchstens eine weitere
// Abfrage für die Anlage des Datensatzes – nie eine je Empfänger. refType "infrastructure":
// refID ist die Anlage selbst.
func (h *Handler) constructionRecipients(ctx context.Context, refType, refID string, uids []string) []string {
	if len(uids) == 0 {
		return uids
	}
	rt := refAlias(refType)
	if _, exempt := constructionExempt[rt]; exempt {
		return uids
	}
	infraID := strings.ToLower(strings.TrimSpace(refID))
	if rt != "infrastructure" {
		_, id, err := h.recordScopeErr(ctx, rt, refID)
		if err != nil {
			return nil // Anlage nicht lesbar: nie offen
		}
		infraID = id
	}
	if infraID == "" {
		return uids
	}
	snap, err := h.constructionSnap(ctx)
	if err != nil || snap == nil {
		return nil // Stand nicht ladbar, Projekt unbekannt
	}
	in, building := snap.Infra[infraID]
	if !building {
		return uids
	}
	var out []string
	for _, u := range uids {
		if snap.People[in.ProjectID][u] {
			out = append(out, u)
		}
	}
	if len(out) > 0 {
		return out
	}
	if lead := snap.Lead[in.ProjectID]; lead != "" {
		return []string{lead}
	}
	return nil
}

// Platzhalter (Test zuerst)
func (h *Handler) constructionRecipientsErr(ctx context.Context, refType, refID string, uids []string) ([]string, error) {
	return h.constructionRecipients(ctx, refType, refID, uids), nil
}
