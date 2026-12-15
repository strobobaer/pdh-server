package web

import (
	"context"

	"pdh/internal/modules/extsync"
)

// Rechte beim Löschen importierter Vorgänge (Entwurf „Importe verwalten“, Festlegung 12):
// Das Löschen läuft im Hintergrund ohne Anfrage – die Rechte der Person werden deshalb vor
// jedem Vorgang neu geprüft (Rolle und Abteilung des Vorgangs), nicht nur beim Start.

// purgeActor ist die Person hinter einem Löschauftrag.
type purgeActor struct{ UserID, Role, Name string }

// purgeRefType: Datensatz-Typ eines Imports für die Rechteprüfung (Rüstzeit und Ordnung &
// Sauberkeit liegen in derselben Tabelle).
func purgeRefType(kind string) string {
	switch kind {
	case extsync.RefSetup, extsync.RefClean:
		return setupRef
	case extsync.RefDowntime:
		return "downtime"
	}
	return kind
}

// permRecFor: wie hasPermRec, aber für eine Person ohne Anfrage.
func (h *Handler) permRecFor(ctx context.Context, a purgeActor, perm, refType, id string) bool {
	if perm == "" {
		return true
	}
	if h.rbac == nil || a.UserID == "" {
		return false
	}
	return h.recordPermFor(ctx, a.UserID, a.Role, perm, refType, id)
}

// permEverywhere: hat die Person das Recht in allen Abteilungen?
func (h *Handler) permEverywhere(a purgeActor, perm string) bool {
	if h.rbac == nil || a.UserID == "" {
		return false
	}
	all, _ := h.rbac.Scope(a.UserID, a.Role, perm)
	return all
}

// purgeViewPerm: Ansichtsrecht der Art – wer es nicht hat, sieht Titel, Anlage und Fremdschlüssel nicht.
func purgeViewPerm(kind string) string {
	switch kind {
	case extsync.RefTicket:
		return "tickets.view"
	case extsync.RefFault:
		return "faults.view"
	case extsync.RefSetup, extsync.RefClean:
		return permSetupView
	case extsync.RefDowntime:
		return permDowntimeView
	}
	return ""
}

// purgeVisible: welche der (noch vorhandenen) Vorgänge darf die Person sehen – Ansichtsrecht der Art
// in der Abteilung des Vorgangs und ohne Sperre durch eine Anlage im Bau (recordPermFor). Ohne Eintrag
// in der Antwort gilt: nicht sichtbar. Wenige Abfragen je Art (recordPermBatch).
func (h *Handler) purgeVisible(ctx context.Context, a purgeActor, items []extsync.PurgeItem) map[string]bool {
	out := map[string]bool{}
	byRef := map[string][]extsync.PurgeItem{}
	for _, it := range items {
		ref := purgeRefType(it.Kind)
		byRef[ref] = append(byRef[ref], it)
	}
	for ref, list := range byRef {
		if h.purgeVisibleHook != nil {
			for _, it := range list {
				if h.purgeVisibleHook(a, it) {
					out[it.ID] = true
				}
			}
			continue
		}
		if h.rbac == nil || a.UserID == "" {
			continue
		}
		ids := make([]string, 0, len(list))
		for _, it := range list {
			ids = append(ids, it.ID)
		}
		check, ok := h.recordPermBatch(ctx, a.UserID, a.Role, ref, ids)
		for _, it := range list {
			perm := purgeViewPerm(it.Kind)
			if perm == "" {
				continue
			}
			if ok {
				out[it.ID] = check(it.ID, perm)
			} else {
				out[it.ID] = h.recordPermFor(ctx, a.UserID, a.Role, perm, ref, it.ID)
			}
		}
	}
	return out
}

// purgeSeesKind: hat die Person das Ansichtsrecht der Art irgendwo? (für Zeilen gelöschter Vorgänge, bei denen
// es keine Abteilung mehr gibt)
func (h *Handler) purgeSeesKind(a purgeActor, kind string) bool {
	perm := purgeViewPerm(kind)
	if perm == "" || h.rbac == nil || a.UserID == "" {
		return false
	}
	all, depts := h.rbac.Scope(a.UserID, a.Role, perm)
	return all || len(depts) > 0
}

// purgeAllowed: sync.admin am Profil (bei einem gelöschten Profil überall) UND Bereichsadministrator
// der Art in der Abteilung des Vorgangs. Geprüft wird vor jedem Vorgang.
func (h *Handler) purgeAllowed(a purgeActor, profileID string, profileGone bool) func(context.Context, extsync.PurgeItem) bool {
	return func(ctx context.Context, it extsync.PurgeItem) bool {
		if h.purgeAllowedHook != nil {
			return h.purgeAllowedHook(a, profileID, profileGone, it)
		}
		if profileGone {
			if !h.permEverywhere(a, permSyncAdmin) {
				return false
			}
		} else if !h.permRecFor(ctx, a, permSyncAdmin, syncRef, profileID) {
			return false
		}
		ref := purgeRefType(it.Kind)
		perm := areaAdminPerm[ref]
		if perm == "" {
			return false
		}
		return h.permRecFor(ctx, a, perm, ref, it.ID)
	}
}
