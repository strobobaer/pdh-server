# Rechtskataster, Etappe 3: betriebliche Pflichten ohne Anlage

Entwurf: `specs/2026-12-28-rechtskataster-design.md` (bestätigt). Baut auf Etappe 1 und 2 auf (Migration 561).
Version vorläufig 0.82.494, Migration 562, nur neuer Rahmen, kein neues Recht.

## Was entsteht

- Betriebliche Pflicht = Zeile in `legal_duties` mit `scope = 'company'`: eigene Frist, Zuständige, Abteilung (freiwillig).
- Nachweise in `legal_duty_log`: Datum, Ergebnis, Bemerkung, Person (auch als Namensabzug), Dateien als Anhang
  (`legal_duty_log`). Nichts davon ist löschbar; eine Pflicht mit Nachweis lässt sich nur **beenden**.
- Seiten unter `/rechtsquellen/betrieb` (Liste, Anlegen, Pflicht mit Verlauf), Karte an der Vorschrift, Widget.

## Regeln

| Aktion | wer |
|---|---|
| Lesen | `legal.view` oder `legal.edit` in der Abteilung der Pflicht; wer zuständig ist |
| Anlegen, ändern, beenden | `legal.edit` überall (wie das übrige Kataster), Abteilung in der Grenze des Administrators |
| Erledigen, Datei nachreichen | `legal.edit` in der Abteilung (ohne Abteilung: überall); wer zuständig ist |
| Endgültig löschen | `legal.admin` überall, nur ohne Nachweis |

- Die Stammabteilung eines Administrators schneidet alles, auch „zuständig“.
- Sperrreihenfolge: Vorschrift → Pflicht (auch betriebliche) → Nachweis und Anhang bzw. Anlage → Prüfpflicht. Mehrere Pflichten
  nach Kennung sortiert.
- Jede Änderung zählt `rev` hoch; Ändern, Erledigen und Beenden verlangen den gezeigten Stand.
- „Erledigt“ hat eine Formular-Kennung (`token`, eindeutig): Der zweite Klick meldet Erfolg und bucht nichts.
- Ergebnis „vollständig erledigt“ setzt die nächste Frist, „teilweise erledigt“ lässt sie stehen. Ein nachgetragener älterer
  Nachweis ändert die Frist nicht. Ohne Turnus gibt es danach keine Frist: Das steht deutlich an der Pflicht.
- Datei und Nachweis entstehen zusammen oder gar nicht.
- Fälligkeit über `duedate.LegalDuty` (abgeleitet: Frist bleibt, Arbeitstag in `due_shifts`), Zuständige über `assignees.LegalDuty`.
- Erinnerung wie bei Prüfpflichten, an alle Zuständigen, sonst an die Administratoren; gemerkt wird die Frist, für die erinnert wurde.

## Schritte (je Test zuerst, je ein Commit)

1. Migration 562, `core/assignees`, `core/duedate`, Prüfungen der Datenbank.
2. Rechte und Sicht (`legal_company.go`), Stammabteilung, Abgrenzung zu den Wegen der Etappe 2.
3. Anlegen, Ändern, Beenden, Löschen; Vorschrift mit Nachweisen nicht löschbar.
4. Erledigen, Dateien, Nachreichen, Abruf; Aufräumen lässt sie stehen.
5. Erinnerungen, „Verschobene Fälligkeiten“, Widget.
6. Seiten, Menüband, Karte an der Vorschrift, CSV und Druck, Vorschläge im Katalog.
7. Handbuch, Übersetzungen, Änderungsprotokoll, AGENTS; Browserprüfung.
