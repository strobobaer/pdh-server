package web

import "net/url"

// Standardtasten im Menüband des neuen Rahmens (Entwurf docs/superpowers/specs/
// 2026-12-09-menueband-standard-design.md, 0.82.145): acht feste Tasten in der ersten Gruppe
// des Bands der offenen Seite – Plus (Neu), Speichern, Kopieren, Einfügen, Sammelanlegen,
// Abbrechen, Ausschneiden, Zum Löschen vormerken. Jede Taste steht genau einmal im Band;
// was die Person nicht darf oder was auf der Seite nicht geht, ist grau mit Grund (Why).
// Bis 1180 px Breite zeigt der Rahmen dieselben Tasten als Leiste im Formular (form_bar.gohtml)
// und blendet die Gruppe im Band aus. Gerechnet wird einmal (stdBar), gezeichnet zweimal.
//
// Nie nach Start spiegeln: „Neu“ (Assistent) und „Zuweisen“ stehen nur in Start.

type stdKey string

const (
	stdNew    stdKey = "new"
	stdSave   stdKey = "save"
	stdCopy   stdKey = "copy"
	stdPaste  stdKey = "paste"
	stdBulk   stdKey = "bulk"
	stdCancel stdKey = "cancel"
	stdCut    stdKey = "cut"
	stdMark   stdKey = "mark"
)

// stdOrder: feste Reihenfolge der Tasten (Entwurf F3).
var stdOrder = []stdKey{stdNew, stdSave, stdCopy, stdPaste, stdBulk, stdCancel, stdCut, stdMark}

// stdKeyNames: Schlüssel und Aktionsname einer Taste („std-save“ …), auch in pdh-frame.js.
func stdKeyName(k stdKey) string { return "std-" + string(k) }

// stdItem: Zustand einer Taste. Why != "" = dauerhaft grau mit Grund; Idle = Grund, solange
// pdh-std.js die Taste (noch) nicht freigibt (nichts geändert, nichts gewählt, nichts in der
// Ablage); Absent = Taste weglassen (nur Cockpit und Aktion).
type stdItem struct {
	Label, Tip, Href, Arg, Why, Idle, Clip string
	NoRight                                string // Grund, wenn pdh-std.js die Taste wegen fehlenden Rechts am Eintrag bzw. Ziel sperrt
	Menu                                   []ribbonItem
	Absent                                 bool
}

// stdEdit: was eine Seite für die Standardgruppe meldet (pageActs.Std). Ohne Datenbank –
// die Rechte rechnet die Seite wie bisher (workAct, stockActs).
type stdEdit struct {
	Kind    string // Art für die Zwischenablage: "infrastructure", "storage", "part", "" = keine
	Sel     string // markierte Kennung, "" = keine
	SelName string // Anzeigename der Markierung
	// Into: wohin „Einfügen“ an der Auswahl des Servers (ohne Auswahl: ganz oben) darf – Wörter
	// „cut“ (verschieben) und „copy“ (kopieren), „-“ = nirgends, "" = unbeschränkt (der Server prüft immer)
	Into string
	Can  string // Rechte an der Auswahl des Servers (data-std-can, wie die Zeilen im Baum); "" = Attribut fehlt
	Item map[stdKey]stdItem
}

// stdDefaults: Beschriftung und Symbol je Taste.
var stdDefaults = map[stdKey]struct{ Label, Icon string }{
	stdNew:    {"Neu", "ti-plus"},
	stdSave:   {"Speichern", "ti-device-floppy"},
	stdCopy:   {"Kopieren", "ti-copy"},
	stdPaste:  {"Einfügen", "ti-clipboard"},
	stdBulk:   {"Sammelanlegen", "ti-stack-push"},
	stdCancel: {"Abbrechen", "ti-x"},
	stdCut:    {"Ausschneiden", "ti-cut"},
	stdMark:   {"Zum Löschen vormerken", "ti-trash"},
}

// standardEditGroup: die Gruppe „Bearbeiten“ – erste Gruppe im Band der Seite.
func standardEditGroup(b *BaseData, s *stdEdit) ribbonGroup {
	stdSaveActive(b, s)
	g := ribbonGroup{Label: tr(b.Lang, "Bearbeiten"), Std: true, Items: stdBar(b, s)}
	if s != nil {
		g.StdKind, g.StdSel, g.StdName, g.StdInto, g.StdCan = s.Kind, s.Sel, s.SelName, s.Into, s.Can
	}
	return g
}

// stdBar: dieselben Tasten für die Leiste im Formular (Smartphone und Tablet).
func stdBar(b *BaseData, s *stdEdit) []ribbonItem {
	if s == nil {
		return nil
	}
	var out []ribbonItem
	for _, k := range stdOrder {
		si := s.Item[k]
		if si.Absent {
			continue
		}
		d := stdDefaults[k]
		label := si.Label
		if label == "" {
			label = tr(b.Lang, d.Label)
		}
		it := ribbonItem{Key: stdKeyName(k), Label: label, Icon: d.Icon, Std: k, Clip: si.Clip, Idle: si.Idle, NoRight: si.NoRight,
			Href: si.Href, Arg: si.Arg, Tip: si.Tip, Menu: si.Menu, Primary: k == stdNew}
		if si.Why != "" {
			it.Why = si.Why // grau mit Grund, ohne Ziel
		} else if si.Href == "" && len(si.Menu) == 0 {
			it.Action = stdKeyName(k) // pdh-frame.js: window.pdhStd
		}
		out = append(out, it)
	}
	return out
}

// recSaveItems: Speichern und Abbrechen des Formulars im offenen Reiter einer Detailseite (Stammseiten,
// 0.82.368). Die Leiste bzw. der Knopf im Inhalt trägt .rec-actbar/.rec-actbtn und entfällt im neuen Rahmen
// (pdh.css); pdh-std.js sendet das Formular bzw. verwirft die Eingaben. Ohne Änderung meldet die Statusleiste
// „Keine Änderung …“. Seiten mit Standardgruppe (ribbon_std.go) melden stdSave/stdCancel statt dieser Tasten.
func recSaveItems(b *BaseData) []ribbonItem {
	l := func(s string) string { return tr(b.Lang, s) }
	return []ribbonItem{
		{Key: "rec-save", Label: l("Speichern"), Icon: "ti-device-floppy", Action: "std-save", Idle: l("Keine Änderung zu speichern."), Tip: l("Das Formular im geöffneten Reiter speichern")},
		{Key: "rec-cancel", Label: l("Abbrechen"), Icon: "ti-x", Action: "std-cancel", Idle: l("Keine Änderung zu verwerfen."), Tip: l("Änderungen im geöffneten Reiter verwerfen")},
	}
}

// defaultStd: Voreinstellung je Vorlage (Entwurf F2). Alle acht Tasten grau mit Grund; Cockpit
// nur Speichern und Abbrechen, Aktion nur Abbrechen; Dienst und Druck ohne Gruppe. Seiten
// überschreiben, was bei ihnen geht.
func defaultStd(b *BaseData, tpl pageTemplate) *stdEdit {
	switch tpl {
	case tplDienst, tplDruck, "":
		return nil
	}
	s := &stdEdit{Item: map[stdKey]stdItem{
		stdNew:    {Why: tr(b.Lang, "Hier kann nichts angelegt werden.")},
		stdSave:   {Idle: tr(b.Lang, "Keine Änderung zu speichern.")}, // pdh-std.js gibt die Taste frei, sobald ein Formular geändert ist
		stdCopy:   {Why: tr(b.Lang, "Hier gibt es nichts zu kopieren.")},
		stdPaste:  {Why: tr(b.Lang, "Hier gibt es nichts einzufügen.")},
		stdBulk:   {Why: tr(b.Lang, "Hier gibt es kein Sammelanlegen.")},
		stdCancel: {Why: tr(b.Lang, "Hier gibt es nichts abzubrechen.")},
		stdCut:    {Why: tr(b.Lang, "Hier gibt es nichts auszuschneiden.")},
		stdMark:   {Why: tr(b.Lang, "Hier kann nichts zum Löschen vorgemerkt werden.")},
	}}
	switch tpl {
	case tplCockpit:
		for _, k := range []stdKey{stdNew, stdCopy, stdPaste, stdBulk, stdCut, stdMark} {
			s.Item[k] = stdItem{Absent: true}
		}
		s.Item[stdSave] = stdItem{Idle: tr(b.Lang, "Keine Änderung zu speichern.")}
		s.Item[stdCancel] = stdItem{Idle: tr(b.Lang, "Keine Änderung zu verwerfen.")}
	case tplAktion:
		for _, k := range []stdKey{stdNew, stdSave, stdCopy, stdPaste, stdBulk, stdCut, stdMark} {
			s.Item[k] = stdItem{Absent: true}
		}
		s.Item[stdCancel] = stdItem{Idle: tr(b.Lang, "Keine Änderung zu verwerfen.")}
	}
	return s
}

// stdNoRight: Grund einer grauen Taste ohne Recht (ein Satz, mit dem Recht).
func stdNoRight(b *BaseData, perm string) string {
	return tr(b.Lang, "Dafür fehlt das Recht.") + " (" + perm + ")"
}

// stdWhyOf: Grund aus einer Seitenangabe (workAct).
func stdWhyOf(b *BaseData, a workAct) string {
	if a.OK {
		return ""
	}
	if a.Why != "" {
		return a.Why
	}
	return tr(b.Lang, "Dafür fehlt das Recht.")
}

// stdSaveElsewhere: Begründungen, mit denen Bäume „Speichern“ dauerhaft grau stellen wollen. Das Band speichert
// das geänderte Formular selbst (pdh-save.js), deshalb ist die Taste nur grau, bis etwas geändert ist.
var stdSaveElsewhere = []string{"Gespeichert wird im Formular.", "Gespeichert wird in der Zeile der Messstelle."}

func stdSaveActive(b *BaseData, std *stdEdit) {
	if std == nil {
		return
	}
	for _, why := range stdSaveElsewhere {
		if it, ok := std.Item[stdSave]; ok && it.Why == tr(b.Lang, why) {
			std.Item[stdSave] = stdItem{Idle: tr(b.Lang, "Keine Änderung zu speichern.")}
		}
	}
}

// withStd: das Band der offenen Seite = Standardgruppe zuerst, dann die Gruppen der Seite.
func withStd(b *BaseData, std *stdEdit, groups []ribbonGroup) []ribbonGroup {
	if std == nil {
		return groups
	}
	return append([]ribbonGroup{standardEditGroup(b, std)}, groups...)
}

// startAssign: die Taste „Zuweisen“ im Band Start (Entwurf F4) – die einzige im ganzen Band. Mit
// Auswahl: „Offene Vorgänge ohne Zuweisung“ (Seite /assignments, für Vermittler und Rollen-
// verwalter) und „Diesen Vorgang zuweisen“ (springt in das Feld Zuständig des gewählten
// Vorgangs). Ohne Vorgangsseite bleibt es der einfache Verweis.
func startAssign(b *BaseData) (ribbonItem, bool) {
	l := func(s string) string { return tr(b.Lang, s) }
	broker := b.IsBroker || b.CanManageRoles
	w := b.Work
	if w == nil || w.Kind.Key == "" {
		if !broker {
			return ribbonItem{}, false
		}
		return ribbonItem{Key: "assign", Label: l("Zuweisen"), Icon: "ti-inbox", Href: "/assignments", Tip: l("Offene Vorgänge ohne Zuweisung")}, true
	}
	this := ribbonItem{Key: "assign-this", Label: l("Diesen Vorgang zuweisen"), Icon: "ti-user-plus", Action: "rec-focus", Arg: "assign"}
	switch id := workSelID(w); {
	case id == "":
		this.Why = l("Erst einen Vorgang wählen …")
	case w.Rec != nil && !w.Rec.Assign.OK:
		this.Why = w.Rec.Assign.Why
		if this.Why == "" {
			this.Why = l("Dafür fehlt das Recht.")
		}
	case w.OpenID != "" && id == w.OpenID: // aufgeklappte Zeile der Liste: das Feld liegt auf der Detailseite
		this.Action, this.Arg = "", ""
		this.Href = workDetailURL(w.Kind, id, url.Values{"tab": {"edit"}})
		this.Tip = l("Auf der Detailseite im Reiter Bearbeiten")
	}
	it := ribbonItem{Key: "assign", Label: l("Zuweisen"), Icon: "ti-inbox", Tip: l("Zuweisen")}
	if broker {
		it.Menu = append(it.Menu, ribbonItem{Key: "assign-open", Label: l("Offene Vorgänge ohne Zuweisung"), Icon: "ti-inbox", Href: "/assignments"})
	}
	it.Menu = append(it.Menu, this)
	return it, true
}
