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
