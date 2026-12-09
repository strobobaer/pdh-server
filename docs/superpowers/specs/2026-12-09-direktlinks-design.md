# Direktlinks für Geräte-Seiten (Startseite im Browser)

Stand: 09.12.2026. Version: nächste freie Korrekturversion beim Merge (geplant
nach 0.82.138).

## Wunsch des Anwenders (09.12.2026, wörtlich)

„Erstelle für Seiten wie Betriebsmittel Ausgabe, leitstand, einen directlink zur
Benutzung. Als Startseite im Browser auffindbar unter Verwaltung, Einstellungen“

## Ziel

Ein Rechner an der Ausgabe, ein Wandbildschirm oder ein Tablet soll beim Start
des Browsers direkt die richtige PDH-Seite zeigen – ohne Menü, ohne Suchen. Der
Administrator findet die fertigen Adressen an einer Stelle, kopiert sie (oder
scannt den QR-Code am Tablet) und trägt sie im Browser als Startseite ein.

## 1. Seite „Direktlinks“

- Ort: Bereich Verwaltung, Band „Einstellungen“ (im neuen Rahmen als Eintrag im
  Menüband und in Strg+K; im klassischen Rahmen bei den Einstellungen bzw. in der
  Verwaltung). Adresse `/admin/direktlinks`.
- Recht: vorhandenes `system.ui_defaults` – kein neues Recht, keine Migration.
  Ohne Recht: 403 und Eintrag unsichtbar.
- Je Eintrag eine Karte: Name, kurze Beschreibung („für den Rechner an der
  Ausgabe“), die fertige volle Adresse (Grundadresse aus der eingestellten
  Adresse des PDH, sonst aus dem `Host` der eigenen Anfrage), Knopf „Kopieren“,
  Knopf „Öffnen“ (neuer Reiter), QR-Code (vorhandener QR-Baustein), Hinweis, ob
  die Seite Anmeldung, Karte oder Terminal-Kopplung braucht.
- Oben ein aufklappbarer Kasten „So als Startseite einrichten“ mit kurzen
  Schritten für Edge, Chrome und Firefox, dazu der Kiosk-Start
  (`msedge --kiosk <Adresse> --edge-kiosk-type=fullscreen`).

## 2. Einträge (Register, erweiterbar)

Ein Register `directLinkDefs` in Go (wie `pageTemplateDefs`), damit neue
Geräte-Seiten nur eine Zeile brauchen. Startbestand – nur Einträge, deren Seite
bzw. Modul vorhanden und eingeschaltet ist:

| Eintrag | Adresse | Zugang |
|---|---|---|
| Leitstand (Wandbildschirm) | `/leitstand` im Vollbild | ohne Anmeldung (Gastansicht) |
| Leitstand – je gespeicherter Tafel | dieselbe Adresse mit Tafel | ohne Anmeldung |
| Betriebsmittelausgabe | `/bm` | Anmeldung oder Karte |
| Anlagenterminal | `/terminal` | Terminal-Kopplung |
| Infobildschirm (Folien) | vorhandene Bildschirm-Adresse der Folien | wie heute |
| Dokumente am Bildschirm | `/display/docs` | wie heute |
| Material buchen | `/inventory/book` | Anmeldung oder Karte |
| Inventur | `/inventory/stocktake` | Anmeldung |

Genaue Adressen und Parameter (Vollbild, Tafel-Kennung) nimmt der Bau aus dem
vorhandenen Code; ein Eintrag, dessen Seite es nicht gibt, fehlt. Test
`TestDirectLinksRoutesRegistered`: jede Adresse im Register ist als Route
registriert.

## 3. Optionen je Eintrag (nur wo der Code sie schon kennt)

- Leitstand: Auswahl der Tafel, „Vollbild ohne Rahmen“ (Vorgabe an).
- Anlagenterminal: Hinweis auf die Kopplung, Verweis auf die Seite der
  Terminal-Geräte.
- Nie Anmeldedaten oder ein Token im Link.

## 4. Sicherheit

Die Seite listet nur Adressen, keine Geheimnisse. Ob jemand die Zielseite
benutzen darf, entscheidet weiterhin die Zielseite. Die Grundadresse kommt nur
aus der Einstellung oder dem `Host` der eigenen Anfrage (kein ungeprüftes
`X-Forwarded-Host`).

## Mitpflegen

Handbuch (Kapitel Administration, „So geht's: Startseite am Gerät einrichten“),
Kontexthilfe `data-pages`, Seitenvorlage im Register (`pageTemplateOf`, Vorlage
„Einstellungen“), CHANGELOG, AGENTS-Punkt, Übersetzungen en/ro/tr/mk. Prüfen in
Fiori/Fluent, hell/dunkel, 320–1366 px, beide Rahmen.
