package web

import (
	"context"
	"errors"
	"strings"
)

// Projektmodus B1 (Aufgabe 11): Hinweise, Erinnerungen und Push-Alarme zu Anlagen im Bau gehen
// nur an Projektmitglieder. Sonst erführe ein Nichtmitglied über den Chat-Text oder die Push-
// Nachricht Namen und Titel, die ihm die Sperre in allen Listen vorenthält.

// constructionRecipients filtert die vorgesehenen Empfänger (uids) für einen Datensatz.
//   - Datensatz-Typen aus constructionExempt, Datensätze ohne Anlage und Anlagen außerhalb eines
//     Baus: unverändert.
//   - Anlage im Bau: nur Personen, die den Bau sehen dürfen (constructionSees: Projektmitglied oder
//     Sonderrecht in der Abteilung der Anlage). Bleibt
//     niemand übrig, obwohl jemand vorgesehen war, geht der Hinweis an die Projektleitung.
//   - Ist der Stand der Anlagen im Bau oder die Anlage des Datensatzes nicht lesbar, ist das
//     Projekt unbekannt: niemand.
//
// Der Stand kommt aus dem Zwischenspeicher (constructionSnap), je Aufruf höchstens eine weitere
// Abfrage für die Anlage des Datensatzes – nie eine je Empfänger. refType "infrastructure":
// refID ist die Anlage selbst.
func (h *Handler) constructionRecipients(ctx context.Context, refType, refID string, uids []string) []string {
	out, err := h.constructionRecipientsErr(ctx, refType, refID, uids)
	if err != nil {
		// Projekt unbekannt, also auch keine Leitung: niemand (Chat-Hinweise sind flüchtig)
		componentLog("benachrichtigung").Warn().Err(err).Str("typ", refType).Msg("empfänger bei anlagen im bau nicht ermittelbar - kein hinweis")
		return nil
	}
	return out
}

// constructionRecipientsErr wie constructionRecipients, meldet aber einen Ladefehler (Stand der
// Anlagen im Bau oder Anlage des Datensatzes nicht lesbar) als Fehler. Wege, bei denen ein
// verlorener Hinweis nicht nachgeholt wird (Push-Alarm, Prüfpflicht-Erinnerung), überspringen dann
// die Runde, statt „keine Empfänger“ einzutragen.
func (h *Handler) constructionRecipientsErr(ctx context.Context, refType, refID string, uids []string) ([]string, error) {
	return h.constructionFilterErr(ctx, refType, refID, uids, true)
}

// constructionSeers: nur die Personen aus uids, die den Datensatz sehen dürfen – ohne Ersatz durch die
// Projektleitung (für Hinweise, die gerade an diese Personen gerichtet sind: „du wurdest eingetragen“).
// Ein Ladefehler heißt: niemand.
func (h *Handler) constructionSeers(ctx context.Context, refType, refID string, uids []string) []string {
	out, err := h.constructionFilterErr(ctx, refType, refID, uids, false)
	if err != nil {
		componentLog("benachrichtigung").Warn().Err(err).Str("typ", refType).Msg("empfänger bei anlagen im bau nicht ermittelbar - kein hinweis")
		return nil
	}
	return out
}

// constructionFilterErr: constructionRecipientsErr; leadFallback = bleibt niemand übrig, geht der
// Hinweis an die Projektleitung.
func (h *Handler) constructionFilterErr(ctx context.Context, refType, refID string, uids []string, leadFallback bool) ([]string, error) {
	if len(uids) == 0 {
		return uids, nil
	}
	rt := refAlias(refType)
	if _, exempt := constructionExempt[rt]; exempt {
		return uids, nil
	}
	infraID := strings.ToLower(strings.TrimSpace(refID))
	if rt != "infrastructure" {
		_, id, err := h.recordScopeErr(ctx, rt, refID)
		if err != nil {
			return nil, err // Anlage nicht lesbar: nie offen
		}
		infraID = id
	}
	if infraID == "" {
		return uids, nil
	}
	snap, err := h.constructionSnap(ctx)
	if err != nil || snap == nil {
		if err == nil {
			err = errors.New("leerer Stand")
		}
		return nil, err // Stand nicht ladbar, Projekt unbekannt
	}
	in, building := snap.Infra[infraID]
	if !building {
		return uids, nil
	}
	// Rollen der Nichtmitglieder mit einer Abfrage für alle zusammen (das Sonderrecht hängt an der Rolle)
	var others []string
	for _, u := range uids {
		if !snap.People[in.ProjectID][u] {
			others = append(others, u)
		}
	}
	roles := map[string]string{}
	if len(others) > 0 && h.rbac != nil {
		if h.db == nil {
			return nil, errRecordDeptNoDB
		}
		rows, err := h.db.Query(ctx, `SELECT id::text, role::text FROM users WHERE id::text = ANY($1::text[])`, others)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, role string
			if err := rows.Scan(&id, &role); err != nil {
				rows.Close()
				return nil, err
			}
			roles[id] = role
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	var out []string
	for _, u := range uids {
		role := roles[u]
		may := constructionMayFor(u, func(perm string, depts []string) bool {
			return h.rbac != nil && h.rbac.HasPermissionInDepartment(u, role, perm, depts)
		})
		if constructionSees(snap, in, u, may) {
			out = append(out, u)
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	if !leadFallback {
		return nil, nil
	}
	if lead := snap.Lead[in.ProjectID]; lead != "" {
		return []string{lead}, nil
	}
	return nil, nil
}
