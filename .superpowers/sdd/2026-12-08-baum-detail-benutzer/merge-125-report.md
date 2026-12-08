# Merge-Bericht 0.82.125 (Paket 3b mit origin/main b65691df, 0.82.124)

- origin/main eingemergt. Konflikte: AGENTS.md, CHANGELOG.md, VERSION, ribbon.go.
  - ribbon.go: zugunsten des Pakets (Gruppe „Oberfläche“ unter Ansicht entfällt).
  - VERSION 0.82.125; CHANGELOG-Eintrag 0.82.125 oberhalb von 0.82.124 (vorher als 0.82.126 geführt).
  - AGENTS.md: Paket-Punkt jetzt Nummer 70 (hinter 69), Satz in Punkt 68 zur Schoner-Zuordnung angepasst.
- Bildschirmschoner: Eintrag „Bildschirmschoner dieses Geräts“ lag in der Gruppe „Oberfläche“. Er bleibt erreichbar
  über das Blatt `nav:saver-device` im Einstellbaum (Stammdaten & Gestaltung, Recht `screensaver.assign`; im Baum
  schon vorhanden). Angepasst: Handbuch (Schoner-Schritte, Seitenaufbau-Schritt), Karte `screensaver_card.gohtml` samt
  Übersetzungen (en, mk, ro, tr), Test `TestSaverDeviceRibbonAndNav` (verlangt jetzt: keine Gruppe „Oberfläche“),
  CHANGELOG. Handbuch-Skizze: kein Bezug zur Gruppe, nichts zu ändern.
- Keine Migration im Paket (main bis 262, unverändert).
- Dopplungen: keine gefunden (Einstellbaum-Blatt war nur einmal vorhanden).
- Goldens `classic_people_roles_full.golden` an main angepasst (Attribut `data-saver-ignore` und eine
  `defaultSelected`-Zeile aus main, nicht aus dem Paket; `PDH_GOLDEN_UPDATE=1`).
- go build, go vet ./..., go vet -tags integration ./...: sauber.
- go test ./... (frische Labor-DB pdh_test_benutzer125): rot nur TestSetupAndCleanupLab (bekannt),
  TestWatchClearedAssetGraceFallsBackAndKeepsAlarm (Last, einzeln grün), TestClassicPeopleContentUnchanged (oben behoben).
  pkg/database: TestUUIDv7Policy bekannt rot.
- Integration (People|Roles|User|Settings|Ribbon|Area|Verwaltung|Saver|Screensaver): ok.
