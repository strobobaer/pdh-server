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

// labelShippedRev: Stand der Gestaltung. Bei einer neuen Gestaltung hochzählen und die Prüfsummen der bisherigen in labelShippedOld
// ergänzen – unveränderte Vorlagen ziehen dann beim Update nach (document.EnsureShipped).
const labelShippedRev = 4

// labelShippedOld: Prüfsummen (document.Fingerprint) früherer Auslieferungen je Art, hoch (0.82.467–487 und 488–496, Teile auch 499–506) und quer.
var labelShippedOld = map[string][]string{
	"part": {
		"84c18907ed9f351655025554198c2b4cc31893a4727eec821399b09cbdbb9950",
		"5808b7d141009a0da239cae353374bc9084316d9b86ad7b230ba6ac4849e52ae",
		"d7e0aac599d9da961d38657305f416cfbf82c57db9fda79bc126865f8e57be85",
		"855655b3e55b94f0edbf0c92a954e9d73585408f520de7e049b321b73ae89526",
	},
	"asset": {
		"c81c456f8f140ce6011feea03f49188814f8f30a526894499437708e63e30e4f",
		"72a31de148800b124a3bc465323e13492091f63ab9f08e07cb3dfeea2d6cd650",
		"1d15f974580eae01b16db4e8d5a054d0e931ebaf01fb45bd8c99990b6e861862",
		"aa08e86c96dfdad248e5e35440f8e743ceab95a55c4a7419a52650ed2c2c5174", // 0.82.499–522 hoch
		"1b7c5b050e338a6f25e19bb4300a1280b9dfb93228eb97be140fd037ddac36af", // 0.82.499–522 quer
	},
	"it": {
		"0b2afd95c0537ec6aa8eacc18108ae5f8f6790ef63b09ddd6dbe7365b7deee7e",
		"47fc39be5c04f5a71b8688ae2ed029f949eba3482ceeef008d6ef1d363b8ad62",
		"0002395ccb13cd099da57aa6d427be040fa4eeaac55dda6b1eac578360f840cc",
	},
	"kanban": {
		"f49b9254608fc5b42222bc0e3e8cd813c448c623de4262708d19347065330df4",
		"c608ea945546692630093ab798dddead9b0c6e0c677a65ad5ba401209ecbc35d",
	},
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
			out = append(out, document.Shipped{Kind: labelDocKind(k.Key), Landscape: s.W > s.H, Name: name, Def: labelDocDefinition(s, l.Elements), SizeKey: s.Key,
				Rev: labelShippedRev, Old: labelShippedOld[k.Key]})
		}
	}
	// Der Aushang steht hinten; er wird in A4 geliefert und beim Drucken auf A5 oder A3 umgerechnet.
	a4 := labelSizeByKey("a4")
	l := defaultKindLayout("asset", a4)
	l.sanitizeFor("asset", a4)
	return append(out, document.Shipped{Kind: labelDocKind("asset"), Variant: "aushang", Name: "Aushang A4 mit Bild", Def: labelDocDefinition(a4, l.Elements), SizeKey: a4.Key, Rev: labelShippedRev})
}
