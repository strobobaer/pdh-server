package web

import (
	"context"
	"net/http"

	"pdh/internal/core/listsort"
)

// Anzeige des Reiters „Prüfungen & Nachweise“ einer Anlage: Karten je Art mit den
// Einträgen, die die Person sehen darf, und die Auswahllisten der Angaben je Art.

// obligationKindView: eine Karte des Reiters. Arten ohne Sicht gibt es nicht.
type obligationKindView struct {
	Def    obligationKindDef
	Rights obligationRights
	Items  []obligationView
}

// obligationOption: Wert und Anzeigetext einer Auswahl.
type obligationOption struct{ Value, Label string }

// Anzeigetexte der Angaben je Art – die einzige Stelle dafür; die Werte prüft readObligationDetails.
var (
	obligationProtectionOptions = []obligationOption{{"normal", "normal"}, {"high", "hoch"}, {"very_high", "sehr hoch"}}
	obligationRemoteOptions     = []obligationOption{{"none", "keiner"}, {"vpn", "VPN"}, {"vendor", "Hersteller"}, {"other", "anderer"}}
	obligationDocTypeOptions    = []obligationOption{{"lastenheft", "Lastenheft"}, {"pflichtenheft", "Pflichtenheft"}}
)

// obligationOptionSets bündelt die Auswahllisten für die Vorlage (Funktion obOptions).
type obligationOptionSets struct{ Protection, Remote, DocType []obligationOption }

func obligationOptions() obligationOptionSets {
	return obligationOptionSets{Protection: obligationProtectionOptions, Remote: obligationRemoteOptions, DocType: obligationDocTypeOptions}
}

// obligationOptionLabel: Anzeigetext zu einem Wert; ein unbekannter Wert bleibt, wie er ist.
func obligationOptionLabel(opts []obligationOption, v string) string {
	for _, o := range opts {
		if o.Value == v {
			return o.Label
		}
	}
	return v
}

// obligationDetailItem: eine Angabe der Art zur Anzeige. Free = Freitext (wird nicht übersetzt).
type obligationDetailItem struct {
	Label, Value string
	Free         bool
}

// DetailItems: die ausgefüllten Angaben der Cybersecurity-Einträge in fester Reihenfolge.
// Leere Angaben fehlen.
func (o obligationView) DetailItems() []obligationDetailItem {
	if o.Kind != "cybersecurity" {
		return nil
	}
	var out []obligationDetailItem
	add := func(label, value string, free bool) {
		if value != "" {
			out = append(out, obligationDetailItem{Label: label, Value: value, Free: free})
		}
	}
	add("Schutzbedarf", obligationOptionLabel(obligationProtectionOptions, o.Details["protection"]), false)
	add("Fernzugang", obligationOptionLabel(obligationRemoteOptions, o.Details["remote"]), false)
	add("Hinweis zum Fernzugang", o.Details["remote_note"], true)
	add("Netz", o.Details["network"], true)
	add("Firmware-/Patchstand", o.Details["firmware"], true)
	return out
}

// DocType: Lastenheft oder Pflichtenheft (leer bei anderen Arten).
func (o obligationView) DocType() string {
	if o.Kind != "specification" {
		return ""
	}
	return obligationOptionLabel(obligationDocTypeOptions, o.Details["doc_type"])
}

// StatusClass: Farbe des Status-Abzeichens (Entwurf und ersetzt grau, freigegeben und abgenommen grün).
func (o obligationView) StatusClass() string {
	if o.Status == "released" || o.Status == "accepted" {
		return "b-green"
	}
	return "b-gray"
}

// ShowState: Fälligkeits-Abzeichen zeigen? Ein Pflichtenheft ohne Termin und jede ersetzte Fassung
// haben keins.
func (o obligationView) ShowState() bool {
	if o.Kind == "specification" {
		return o.State != "none" && o.Status != "superseded"
	}
	return true
}

// buildObligationKinds ordnet die Einträge den Karten zu. Arten ohne Sicht fehlen ganz –
// samt ihren Einträgen.
func buildObligationKinds(list []obligationView, rights func(kind string) obligationRights) []obligationKindView {
	var out []obligationKindView
	for _, def := range obligationKindDefs {
		rt := rights(def.Key)
		if !rt.View {
			continue
		}
		k := obligationKindView{Def: def, Rights: rt}
		for _, o := range list {
			if o.Kind == def.Key {
				k.Items = append(k.Items, o)
			}
		}
		out = append(out, k)
	}
	return out
}

// obligationSummary: Zähler für Reiter und Leiste – nur sichtbare, nicht ersetzte Einträge.
// due = überfällig oder im Vorlauf, count = alle, hasLog = mindestens ein Nachweis.
func obligationSummary(kinds []obligationKindView) (due, count int, hasLog bool) {
	for _, k := range kinds {
		for _, o := range k.Items {
			if o.Status == "superseded" {
				continue
			}
			count++
			if o.State == "overdue" || o.State == "soon" {
				due++
			}
			if len(o.Log) > 0 {
				hasLog = true
			}
		}
	}
	return
}

// obligationEditKinds: die Arten, die die Person anlegen und ändern darf.
func obligationEditKinds(kinds []obligationKindView) []obligationKindDef {
	var out []obligationKindDef
	for _, k := range kinds {
		if k.Rights.Edit {
			out = append(out, k.Def)
		}
	}
	return out
}

// obligationKindsOf liest die Einträge der Anlage und behält nur die Arten, die die Person sehen darf.
// Nachweise werden erst danach nachgeladen – für unsichtbare Einträge gar nicht.
func (h *Handler) obligationKindsOf(ctx context.Context, r *http.Request, infraID string, mode listsort.Mode) []obligationKindView {
	list := h.scanObligations(ctx, `o.infrastructure_id = $1::uuid`, infraID)
	rightsFn := h.obligationRightsFn(r, infraID)
	kinds := buildObligationKinds(list, rightsFn)
	// Die Folgeabfragen prüfen die Art selbst (zum Zeitpunkt ihrer Abfrage): wechselt ein Eintrag zwischen
	// dem Lesen der Liste und dem Nachladen auf Cybersecurity, kommen seine Nachweise und Dateinamen ohne
	// das Recht nicht mit.
	cyberOK := rightsFn("cybersecurity").View
	for i := range kinds {
		h.loadObligationLogs(ctx, kinds[i].Items, mode, cyberOK)
		h.loadObligationFiles(ctx, kinds[i].Items, cyberOK)
	}
	return kinds
}

// obligationPartnerOptions: aktive Firmen für die Auswahl „Lieferant“ beim Pflichtenheft.
func (h *Handler) obligationPartnerOptions(ctx context.Context) []partnerOption {
	return h.partnerSimpleOptions(ctx, `
		SELECT id::text, name || CASE WHEN approval_status = 'blocked' THEN ' (gesperrt)' ELSE '' END
		FROM business_partners WHERE active ORDER BY name`)
}
