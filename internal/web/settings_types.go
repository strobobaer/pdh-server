package web

// Baum und Detail Paket 3a – Verwaltung: Daten der Einstellungsseiten im neuen Rahmen
// (dritter Anbieter des Baums links, neben Vorgängen und Lager).

// settingsSel: gewählter Eintrag im Einstellungsbaum, z. B. Leaf "srv:mail", Group "g:mail".
// Group wird nicht ausgewertet (buildSettingsTree markiert nur das Blatt, alle Gruppen
// sind ohnehin aufgeklappt) – nur zur Auskunft für Menüband und Mitte.
type settingsSel struct{ Leaf, Group string }

// settingsFrame: Baum links und Angaben für Menüband und Mitte der Einstellungsseiten.
type settingsFrame struct {
	Tree    *treeView
	Sel     settingsSel
	Section string // Abschnitt der Core-Einstellungen ("" = Cockpit) – nur auf /core/settings
	Form    bool   // gezeigter Abschnitt/Reiter hat mindestens ein Einstellformular
	Cockpit bool   // Mitte zeigt das Cockpit (cockpit.go, nur ohne gültigen Abschnitt)
	// CockpitFirm: „Als Standard für alle“ im Cockpit – Oberflächen-Vorgaben überall (coreMay)
	CockpitFirm bool
	// First: /core/settings ohne Abschnitt und ohne Cockpit-Widget – Adresse des ersten sichtbaren
	// Blatts (Reihenfolge des Baums); CoreSettingsPage leitet dorthin statt auf „/“ (Ruling W1).
	First string
	// Seitenweite Aktionen im Menüband (settings_ribbon.go, Gruppe „Seite“)
	CanRestart bool        // Server-Einstellungen: Neustart eingerichtet
	CanLogs    bool        // Protokoll ansehen erlaubt
	CanCode    bool        // Core-Einstellungen: Quellcode-Editor (nur Administratoren)
	AdminTools []adminTool // n8n, pgAdmin
}
