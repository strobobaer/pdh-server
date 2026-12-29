# Programm läuft immer mit den eigenen Dateien (Plan, 29.12.2026)

**Fehler:** Das PDH liest Seitenvorlagen, Übersetzungen und Migrationen zur Laufzeit aus dem Quellordner. Das Update
stellt den Quellordner um, bevor das neue Programm gebaut und getauscht ist. Startet das alte Programm in dieser Zeit
neu, bricht es mit `function "railLabel" not defined` ab (Testverbund, 0.82.487 → 0.82.492). Zusätzlich würde es am
aktiven Server die **neuen** Migrationen ausführen.

**Lösung:** Alles, was zum Programmstand gehört, wird mit `go:embed` eingebettet und nur noch über `pdh.Files()`
gelesen. Von der Platte liest es nur mit dem Entwicklungsschalter `PDH_DEV_FILES=<Ordner>` (Warnung beim Start).
`install_update.sh`, Update-Agent und `pdh-ha` bleiben unverändert.

Verworfen: Bauen vor dem Umstellen des Quellordners (großer Umbau an Rücksetzen und `--finish`, schützt nicht beim
Zurückdrehen); Dateien je Version in eigene Ordner legen (zweiter Stand, der zum Programm passen muss).

1. Einbetten: `programfiles.go`, Migrationen aus einem `fs.FS`, Einrichtung, Wiederherstellung einer Sicherung.
2. Vorlagen und Übersetzungen in `internal/web` über einen Helfer; `cmd/server` lädt nur noch damit. Der Hinweis
   „wird gerade aktualisiert“ bei Vorlagenfehlern entfällt: Er verdeckte sonst echte Fehler.
3. Tests: Programmstart mit fremdem Arbeitsordner (Vorlage mit unbekannter Funktion, neue Migration), Wächter gegen
   neue Lesezugriffe auf den Quellordner.
4. Labor, Docker-Abbild, README, Handbuch, Änderungsprotokoll, Version; Größe, Startzeit und Speicher messen.
