# Bauplan: Seite „Tailnet“ (Teil B) – 0.82.128

Entwurf: `docs/superpowers/specs/2026-12-08-verwaltung-reiter-tailnet-design.md`, Abschnitt „Teil B“
(vom Anwender festgelegt; Rückfragen: „Bündeln, Datennetz bleibt“, „Ja, nur lesen“). Bestand:
`docs/superpowers/notes/2026-12-08-tailnet-seite-bestand.md` (gegen den Code geprüft).
Branch `feature/tailnet-seite` ab `main` 0.82.126. Keine Migration, kein neues Recht.

## Festlegungen (Claude)

1. **Tailscale lesen: direkter Aufruf im Web, kein Weg über den Update-Agenten.** Am Testverbund
   (10.10.0.14, nur lesend geprüft) ist der Socket `/run/tailscale/tailscaled.sock` für alle
   beschreibbar (`srw-rw-rw-`); `sudo -u pdh tailscale status --json` und `… serve status --json`
   liefern dort ohne root. Darum `exec` mit Frist 4 s je Aufruf, `LC_ALL=C`, Ausgabe höchstens 8 MB
   (`tailnet_status.go`). Nur die Aufrufe `status --json` und `serve status --json` (Test
   `TestTailnetOnlyReadingCalls`). Ist `tailscale` nicht installiert, zeigt die Seite einen Hinweis;
   ist es nicht lesbar (Dienst aus, Rechte), steht ein zweiter Hinweis. Angezeigt werden nie die
   ganze Ausgabe, sondern nur Zustand (feste Auswahl), Name, bis zu vier Adressen und „serve https
   ja/nein“. Bei einer Installation mit eingeschränktem Socket ist die Anzeige „nicht lesbar“ –
   der Agent-Weg (`/v1/net/…`) wäre dann ein eigener Schritt.
2. **Terminal-Liste nur mit `hmi.manage`** (`canManageKiosk`); sonst steht ein Hinweis ohne Daten.
   Die Seite selbst verlangt `system.network`. Die Liste „Herkunft“ im Kartenschalter bleibt wie
   bisher an `system.server_config` + Administrator gebunden (`cardModeFor`).
3. **Routen bleiben, nur die Formulare ziehen um.** `POST /admin/network/card-mode` (Gate
   `system.server_config`) und `POST /core/settings/terminal/tailnet` (`coreMay(permManageUsers)`)
   bleiben mit allen Prüfungen. Das Formular der Seite Tailnet sendet das verdeckte Feld
   `back=tailnet`; nur dieser eine feste Wert führt zur Seite Tailnet zurück, jeder andere Wert
   ergibt die alte Rückleitung (kein offener Redirect, Test `TestTailnetBackIsFixed`). Fehler der
   Namen kommen als fester Schlüssel `m=…` in die Adresse, nie als Text.
4. **Alte Orte:** Seite Netzwerk – die Karte „Anmeldung mit Karte“ zeigt den Zustandssatz und einen
   Verweis; Core-Einstellungen › Terminal – die Karte mit den Feldern wird ein Verweis (nur mit
   Recht `system.network`, sonst kein Verweis). Die Kiosk-Liste behält ihre Zeilen.
5. **Namensvorschlag:** der von Tailscale gemeldete Name (`Self.DNSName` ohne Punkt) als
   `https://…`, nur wenn `validTailnetURL` ihn annimmt; Knopf „übernehmen“ füllt nur das Feld, gespeichert
   wird erst mit „Speichern“. Ein eingetragener Wert gewinnt immer.
6. **Verbund:** live gelesen wird nur der Server, der die Seite ausliefert. Der andere Server
   erscheint mit seinem eingetragenen Namen (pdh-ha meldet keinen Tailnet-Zustand).
7. **Menü:** Blatt `nav:tailnet` direkt nach Netzwerk in „Netzwerk & Fernzugang“, Verwaltungsbereich,
   Vorlage `tplEinst`, Symbol `ti-world-share`; im klassischen Rahmen erscheint der Eintrag über
   `navDefs` im Verwaltungsmenü und als Verweis auf der Seite Netzwerk.

## Aufgaben

1. `tailnet_status.go` (Lesen, Auswertung, Vorschlag) + Test.
2. `tailnet_page.go`, Vorlage `tailnet.gohtml`, Route `GET /admin/network/tailnet`.
3. Menü: `navDefs`, `settingsGroups`, `nav_areas`, `pageTemplateOf`.
4. Rückleitung `back=tailnet` an den zwei alten Routen; alte Karten werden Verweise.
5. Handbuch-Kapitel „Tailnet“ (`helpChapterIDs`, Skizze `hb-fig-tailnet`), Kapitel Netzwerk, Terminal,
   Datennetz bereinigt/verweisen.
6. i18n in `en`, `ro`, `tr`, `mk`; CHANGELOG und VERSION 0.82.128.
7. Tests, Browserprüfung (beide Rahmen, Fiori/Fluent, hell/dunkel, 390/1366 px), Schlussprüfung
   (Claude-Prüfer, Codex).
