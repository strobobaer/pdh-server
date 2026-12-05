package web

// Baum und Detail Paket 3a – Verwaltung: Daten der Einstellungsseiten im neuen Rahmen
// (dritter Anbieter des Baums links, neben Vorgängen und Lager).

// settingsSel: gewählter Eintrag im Einstellungsbaum, z. B. Leaf "srv:mail", Group "g:mail".
type settingsSel struct{ Leaf, Group string }

// settingsFrame: Baum links und Angaben für Menüband und Mitte der Einstellungsseiten.
type settingsFrame struct {
	Tree    *treeView
	Sel     settingsSel
	Section string // Abschnitt der Core-Einstellungen ("" = Cockpit) – nur auf /core/settings
	Form    bool   // gezeigter Abschnitt/Reiter hat mindestens ein Einstellformular
	Cockpit bool   // Mitte zeigt das Cockpit (ab Aufgabe 12)
}
