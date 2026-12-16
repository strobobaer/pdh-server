# Browserprüfung des Terminal-Assistenten

Prüft die Seiten des Assistenten (`/terminal/assistent/<Funktion>`) im Browser, **ohne Anmeldung und ohne
Datenbank**: Die Seiten werden vom Go-Test gerendert, alle Anfragen beantwortet das Prüfskript aus dem
Repository (Skripte aus `web/static`, Leseroute und Absenden aus den Vorschaudateien bzw. `{"ok":true}`).

Je Größe (800×480, 480×800, 1024×600, 600×1024, 1280×800, 1920×1080, 820×1180) und Variante (mit/ohne Karte,
hell/dunkel, Anlage ohne Unteranlagen) geht es alle Schritte durch und prüft je Schritt: nichts scrollt
(`html`, `.tw-mid`, Raster), der Fuß liegt ganz im Bild, keine Konsolenfehler. Je Schritt entsteht ein Bild.

## Aufruf

1. Vorschau schreiben (Git Bash, im Repository):

   ```
   PDH_TW_PREVIEW=/pfad/zur/vorschau go test ./internal/web -run TestTerminalWizardPreview -count=1
   ```

2. Prüfen (Edge über `playwright-core`; `PW_DIR` ist ein Ordner mit `node_modules/playwright-core`, z. B. im
   Scratchpad, sonst der aktuelle Ordner):

   ```
   PW_DIR=/pfad/mit/node_modules node deploy/lab/terminal-assistent/pruefung.js /pfad/zur/vorschau /pfad/zu/bildern [Funktion ...]
   ```

   `TW_ANLAGE=lauf` davor liest `<Funktion>-anlage-lauf.json` statt `<Funktion>-anlage.json` (Stillstand mit laufendem
   Stillstand), wenn es die Datei gibt.

   Ausgabe: `N Schritte geprüft, M Befunde`; Ende mit Status 1, wenn es Befunde gibt. Ohne Funktionsnamen werden alle
   Funktionen der Vorschau geprüft.

## Was die Vorschau enthält

`TestTerminalWizardPreview` schreibt je registrierter Funktion `<fn>-karte-dunkel.html`, `<fn>-karte-hell.html`,
`<fn>-ohne-hell.html`, `<fn>-ohne-dunkel.html`, `<fn>-einzeln-dunkel.html` (Terminal-Anlage ohne Unteranlagen, kein
Schritt „Wo?“) und `<fn>-anlage.json` (Antwort der Leseroute mit Meldetexten, Gründen und Tasten in Testmenge).
Der Baum hat drei Ebenen und 14 Unteranlagen, damit das Blättern vorkommt. Die Testfunktion `probe` (Schritte
`wo` → `pruefen`) meldet das Prüfskript selbst an (`TW_MANUAL`); die Funktionen der Aufgaben 3–7 stehen im
ausgelieferten Skript und kommen mit ihrem Eintrag in `terminalWizardDefs` und in der Liste der Vorschau dazu.

## Grenzen

Symbole (`ti-…`) sind leer (die Symbolschrift wird nicht geladen), die Bildschirmtastatur des Geräts wird nicht
nachgebildet (dafür gibt es `TestTerminalWizardScriptBehaviour`, Fall „Tastatur“), Karte und Kartenleser gibt es nicht
– die Variante „mit Karte“ zeigt nur die vorbelegte Person.
