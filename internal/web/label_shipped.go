package web

// Mitgelieferte Etikettenvorlagen: je Art eine quer und eine hochkant (Designer-Umzug Paket 4). Hochkant ist eine eigene Größe mit
// vertauschten Seiten, nichts wird gedreht.

import (
	"context"

	"pdh/internal/modules/document"
)

// shippedLabelSizes: quer und hochkant je Art; die Kanban-Karte ist von Haus aus hochkant.
func shippedLabelSizes(kind string) (quer, hoch labelSize) {
	if kind == "kanban" {
		quer, _ = labelSizeFor("", kanbanCardH, kanbanCardW)
		return quer, kanbanLabelSize()
	}
	return labelSizeByKey(labelStdSize), labelSizeByKey("29x62")
}

// shippedLabels: leer im Rückfall auf die alte Tabelle und solange deren Übernahme aussteht – sonst zählten die eigenen Vorlagen
// noch nicht als vorhanden.
func (h *Handler) shippedLabels(ctx context.Context) []document.Shipped {
	if h.labelsLegacy(ctx) || h.appSetting(ctx, settingLabelsMigrated, "0") != "1" {
		return nil
	}
	return labelShippedList()
}

func labelShippedList() []document.Shipped {
	var out []document.Shipped
	for _, k := range labelKinds {
		quer, hoch := shippedLabelSizes(k.Key)
		for _, s := range []labelSize{hoch, quer} {
			mm, _ := labelSizeFor("", s.W, s.H)
			name := "Hochformat " + mm.Label
			if s.W > s.H {
				name = "Querformat " + mm.Label
			}
			l := defaultKindLayout(k.Key, s)
			l.sanitizeFor(k.Key, s)
			out = append(out, document.Shipped{Kind: labelDocKind(k.Key), Landscape: s.W > s.H, Name: name, Def: labelDocDefinition(s, l.Elements), SizeKey: s.Key})
		}
	}
	return out
}
