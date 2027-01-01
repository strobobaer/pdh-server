package web

import (
	"context"
	"strings"
)

// loadListQRPhones: Kachel „Meine verknüpften Handys“ – nur die eigenen (qrPhones). Ohne Handy ein Link zum Einrichten,
// bei ausgeschalteter QR-Anmeldung der Hinweis der Kachel.
func loadListQRPhones(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	if uid == "" || !h.qrLoginOn(ctx) {
		return []listItem(nil), nil
	}
	phones, err := h.qrPhones(ctx, uid)
	if err != nil {
		return nil, err
	}
	lang := ctxLang(ctx)
	if len(phones) == 0 {
		active, err := h.totpActive(ctx, uid)
		if err != nil {
			return nil, err
		}
		if !active { // den Abschnitt „handy“ gibt es erst mit eingerichtetem zweitem Faktor
			return []listItem{{Icon: "ti-link", Title: tr(lang, "Noch kein Handy verknüpft"), Sub: tr(lang, "Zuerst die Zwei-Faktor-Anmeldung einrichten"), URL: "/zwei-faktor"}}, nil
		}
		return []listItem{{Icon: "ti-link", Title: tr(lang, "Noch kein Handy verknüpft"), Sub: tr(lang, "Hier einrichten"), URL: "/zwei-faktor#handy"}}, nil
	}
	out := make([]listItem, 0, len(phones))
	for _, p := range phones {
		sub := []string{tr(lang, "Installierte Webseite")}
		if p.App {
			sub[0] = tr(lang, "PDH-App")
		}
		sub = append(sub, tr(lang, "Verknüpft")+": "+p.Created.In(workLocation).Format("02.01.2006"))
		if p.LastUsed != nil {
			sub = append(sub, tr(lang, "Zuletzt benutzt")+": "+p.LastUsed.In(workLocation).Format("02.01.2006 15:04"))
		}
		out = append(out, listItem{Icon: "ti-device-mobile-check", Title: p.Name, Sub: strings.Join(sub, " · "), URL: "/zwei-faktor#handy"})
	}
	return out, nil
}
