# Merge origin/main (0.82.123) in Term 3 – Bericht

- Branch `feature/term3-tailnet` auf 4a797782 gesetzt (enthielt den alten Branch-Stand 98052163), origin/main 4264104f eingemergt.
- Konflikte: VERSION, CHANGELOG.md, AGENTS.md (zugunsten main, Term 3 darauf neu gesetzt: Version 0.82.124, Eintrag oben, Punkt 69 – 66 war auf main schon vergeben), `terminal.gohtml` und `widgets/frame_shared.gohtml` (Skripte von main und pdh-camera.js beide behalten).
- Migrationen: Term 3 hat keine eigenen; nichts umzunummerieren, checksums.txt von main unverändert.
- Dopplungen: keine (Route `/core/settings/terminal/tailnet`, Schlüssel `terminal.tailnet_*`, `pdh-camera.js` gibt es auf main nicht).
- go build, go vet ./..., go vet -tags integration ./...: grün.
- go test ./... (frische Labor-DB pdh_test_term3_124): nur bekannte Rote TestSetupAndCleanupLab, TestITCategoriesMigration. Der erste Lauf auf der unmigrierten DB scheiterte an gleichzeitigem Migrieren (Wettlauf), Wiederholung grün.
- go test -tags integration ./internal/web/... -run 'Tailnet|Terminal|Kiosk|Anlagenterminal|Card|Core': ok.
