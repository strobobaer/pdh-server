# D9d Ausfüllformulare: Terminal und App – Entwurf

Stand 24.12.2026, zur Bestätigung. Baut auf `2026-12-19-d9-ausfuellformulare-design.md` (D9a–c sind gebaut).

## Entschieden (Anwender 24.12.2026)

- Geplant wird alles samt App; **die App selbst wird erst nach dem OK des Anwenders erstellt**.
- Einstieg am Terminal: Kachel „Formular“; ist eine Anlage gewählt, stehen ihre Formulare oben, Bezug vorausgefüllt.
- Ausfüllen am Terminal **nur mit Person** (Karte oder Anmeldung), nie mit dem Gerätekonto allein.

## Teil 1 – Terminal (0.82.387)

Neue Funktion `formular` im Terminal-Assistenten (`terminalWizardDefs`, Skript `terminal-wizard.js`), ein- und
ausschaltbar wie die anderen Funktionen (`fn_*`).

**Ablauf:** Karte/Anmeldung → Formular wählen → je Schritt **eine Frage** mit großen Tasten → Prüfen → Unterschrift →
Abgeben.

- Die Liste zeigt freigegebene Vorlagen, die diese Person ausfüllen darf, darunter „Meine Entwürfe“.
- Nach jedem Schritt wird der Entwurf auf dem Server gespeichert. Läuft die Anmeldung ab, geht nichts verloren.
- Felder: Text, Zahl, Datum (heute als Vorgabe), Auswahl, Haken, Bezug, Foto (nur mit Kamera, sonst Hinweis),
  Unterschrift (Zeichenfläche). Bedingungen „sichtbar wenn“ und Pflichtfelder wie am PC.
- Ein Pflicht-Foto an einem Gerät ohne Kamera: Entwurf bleibt, Hinweis „am PC oder Handy fertigstellen“.
- **Rechte:** keine neuen. Es zählt das Recht der **angemeldeten Person** (`forms.view` an der Abteilung des Bezugs),
  nicht das des Terminal-Benutzers.
- **Speichern und Abgeben** nutzen dieselben Funktionen wie die Seite (`formInstStore`, Unterschrift wie
  `FormInstSign`, Fingerabdruck, PDF, Regeln D4). Kein zweiter Schreibweg. Doppeltes Senden zählt einmal.

## Teil 2 – Server-Schnittstelle für die App (0.82.388)

Unter `/api/app/v1`, mit Gerätesignatur wie die übrigen App-Wege:

| Weg | Zweck |
|---|---|
| `GET /forms` | Vorlagen, die die Person ausfüllen darf, mit Feldern der freigegebenen Revision (für den Offline-Speicher) |
| `PUT /forms/instances/{id}` | Entwurf anlegen oder ändern; die Kennung vergibt das Gerät; Versionszähler, bei Konflikt 409 mit Stand |
| `PUT /forms/instances/{id}/files/{fileID}` | Foto oder Unterschrift; wiederholbar ohne Doppel |
| `POST /forms/instances/{id}/submit` | Abgeben, genau einmal |

- Ein Offline-Entwurf bleibt an der **Revision**, die das Gerät geladen hat. Wurde inzwischen eine neuere freigegeben,
  darf er mit der alten abgegeben werden. Wurde die Vorlage zurückgezogen, bleibt er Entwurf mit Meldung.
- Rechte und Sicht werden beim Senden geprüft, nicht beim Laden: entzogenes Recht → Entwurf wird abgewiesen.
- Ablauf, Prüfungen und Grenzen (Größen, Anzahl) wie am PC.

## Teil 3 – App (erst nach OK)

Im Projekt `pdh-app` (Flutter): Liste, Ausfüllen, lokaler Entwurf, Senden bei Verbindung. Nicht Teil dieses Auftrags.

## Noch offen

1. **Schalter am Terminal nach dem Update:** Empfehlung **aus** (jedes Terminal bekommt die Kachel erst, wenn du sie
   einschaltest).
2. **App-Recht:** Empfehlung: eigenes Recht „Formulare in der App ausfüllen“, an alle Rollen, die heute die App nutzen
   und Formulare sehen dürfen.
3. **Zeit der Unterschrift offline:** Empfehlung: es gilt die Serverzeit beim Empfang; die Gerätezeit steht zusätzlich
   als „laut Gerät“ dabei.
