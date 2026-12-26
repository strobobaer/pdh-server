# Fälligkeiten nur an Arbeitstagen

Stand 26.12.2026, Basis `main` 0.82.440. **Entwurf, bestätigt 26.12.2026.** Stellen am Code gesucht (nur gelesen); dynamisch
zusammengesetztes SQL und die Ausfüllformulare sind beim Bau noch einmal durchzugehen.

## Ziel

Jede Fälligkeit fällt auf einen Arbeitstag: nicht auf Wochenende, Feiertag, Betriebsruhe oder Abwesenheit der zuständigen
Person. Ein freier Tag ist nur möglich, wenn ihn jemand von Hand setzt und die Rückfrage bestätigt.

## Vom Anwender entschieden (26.12.2026)

1. Es wird immer **vorverlegt**: auf den letzten Arbeitstag davor.
2. Bei Abwesenheit ebenso: auf den letzten Arbeitstag vor der Abwesenheit.
3. Vorhandene Termine: gerade fällige und alle in der Zukunft werden umgestellt.
4. **Störungen und Maschinenstillstand sind ausgenommen** (Nachtrag 26.12.2026):
   - Störungen: kein Verschieben der Vorgabefrist, keine Rückfrage, kein Nachlauf, keine Umstellung, nicht in Liste/Widget.
   - Tickets mit „Anlage steht“ sowie Tickets, Aufgaben und Wartungsaufträge, zu denen gerade ein Stillstand läuft.
   - Aufgaben und Wartungsaufträge mit geplantem Stillstand (Beginn/Ende eingetragen).
   - Wird das Kennzeichen gesetzt, geht ein verlegter Termin auf den gerechneten Tag zurück (nie in die Vergangenheit,
     Bestätigtes bleibt). Fällt es weg, gilt wieder die Regel.
   - Umwandeln: Störung → Ticket gilt die Regel ab dem neuen Vorgang; Ticket → Störung: Merker entfällt, Datum bleibt.

## Was es heute gibt

- `internal/core/workdays` kennt Wochenenden, Feiertage (ein Bundesland für alles) und Betriebsruhen. Genutzt wird das nur für
  „anstehend ab“ der Wartung, **nicht für die Fälligkeit selbst**.
- Genehmigte Abwesenheiten stehen in `absences`; keine Fälligkeit beachtet sie.
- Es gibt keine gemeinsame Stelle, die Fälligkeiten schreibt, und kein gemeinsames Eingabefeld.
- „Von Hand geändert“ wird nur bei Wartungsaufträgen gemerkt (`due_manual`).
- Fristen nach Stunden wurden nicht gefunden, auch nicht bei Störungen: die Vorgabe zählt in Tagen (Rückfall 14).

## Ansätze

| | Weg | Bewertung |
|---|---|---|
| **A** | Ein Baustein `internal/core/duedate`, durch den alle Schreibwege gehen, dazu ein nächtlicher Nachlauf | **Empfohlen.** Eine Regel, Rückfrage möglich, folgt neuen Abwesenheiten |
| B | Trigger in der Datenbank | Erfasst jeden Weg, kann aber nicht nachfragen und verschiebt auch Importe still |
| C | Nur nächtlicher Nachlauf | Wenig Umbau, aber tagsüber falsche Termine und keine Rückfrage |

## Regel

- **Arbeitstag:** Montag bis Freitag, kein Feiertag, keine Betriebsruhe, unabhängig vom Schichtplan (auch wer samstags Schicht
  hat, bekommt samstags nichts fällig).
- **Abwesenheit:** nur genehmigte, ganztägige. Ein halber Tag zählt als Arbeitstag. Sind mehrere Personen zuständig, zählt der
  Tag nur dann als frei, wenn alle fehlen. Ohne Person (nur Gruppe oder niemand) gelten nur Wochenende, Feiertag, Betriebsruhe.
- **Vorverlegen:** letzter Tag vor oder gleich dem gerechneten Tag, an dem beides passt. Die Uhrzeit bleibt.
- **Nicht in die Vergangenheit:** Läge dieser Tag vor heute, gilt der nächste mögliche Arbeitstag ab heute. Ist die Person noch
  länger als fünf Arbeitstage weg, gilt der nächste allgemeine Arbeitstag, und Vorgesetzter oder Verteiler bekommt einmal den
  Hinweis zum Umverteilen (ohne den Grund der Abwesenheit).
- **Gerechneter Tag bleibt erhalten.** Folgetermine rechnen davon aus, sonst wandert ein Monatsplan immer weiter nach vorn
  (Muster `planned_for` der Wartung). Fällt der Grund weg, z. B. Urlaub storniert oder andere Person zuständig, geht die
  Fälligkeit zurück.

## Wo sie gilt

| Bereich | Gerechnet | Von Hand (Rückfrage) |
|---|---|---|
| Tickets, Aufgaben (keine Störungen) | Vorgabefrist, auch aus E-Mail, App, KI-Zugang, Alarmen, nOK | Anlegen, Detailseite, Kalender, Zeitstrahl |
| Wartung | Intervall, Jahresplan, Folgetermin, Zähler- und Messaufträge, Überholung | Auftrag, Plan, Planer, Kalender |
| Prüfpflichten, Schläuche, Messmittel | nächste Prüfung und ihr Auftrag; die Frist laut Vorschrift bleibt daneben sichtbar | Stammseite |
| Betriebsmittel | Rückgabedatum | Leihe verlängern |
| Meilensteine, KVP, Dokumentenprüfung, Wiedervorlage | soweit gerechnet | ja |

**Nicht verschoben:**
- Störungen und Maschinenstillstand (siehe Entscheidung 4).
- Gültigkeiten (Vertragsende, Zugang gültig bis, Schulungsnachweis, Angebot): Das ist kein Arbeitstermin, sondern ein Ablauf.
- Termine aus dem Abgleich mit Fremdsystemen: Sonst weichen beide Systeme ab und überschreiben sich.
- Liefertermine, erledigte Vorgänge und bereits überfällige Vorgänge.

## Rückfrage

Der Server prüft und antwortet mit dem Grund und einem Vorschlag: „Der 01.01.2027 ist Neujahr. Letzter Arbeitstag davor:
31.12.2026.“ Knöpfe: „31.12. nehmen“, „Trotzdem setzen“, „Abbrechen“. Bei Abwesenheit steht dort nur „Die zuständige Person ist
nicht da“, nie die Art. Beim Ziehen im Kalender erscheint dieselbe Rückfrage. Der KI-Zugang meldet den Grund und verlangt eine
ausdrückliche Bestätigung. Bestätigte Termine werden mit Person und Zeit gemerkt und nie automatisch verschoben.

## Vorhandene Termine

Der Lauf nach dem Update stellt offene Vorgänge mit Fälligkeit ab heute um und schreibt je Änderung einen Eintrag in den Verlauf.
Von Hand gesetzt ist bisher nur bei Wartungsaufträgen sicher erkennbar, teilweise auch aus dem Verlauf (Kalender). Erkannte
kommen unverändert in eine Liste „Bitte bestätigen“. Alle übrigen werden umgestellt; die Liste zeigt alten und neuen Tag und
kann einzelne Termine zurücksetzen.

## Technik

- `duedate.Resolve` (rechnet) und `duedate.Check` (Rückfrage, typisierter Fehler → 409); gemeinsames Skript in `web/static/ui/`.
- Tabelle `due_shifts` (Art, Datensatz, gerechneter Tag, gesetzter Tag, Grund, bestätigt von/am). Passt der gesetzte Tag nicht
  mehr zum Datensatz, gilt der Eintrag als überholt. Migration ab 495 (488/489 sind vergeben), zweimal gegen eine frische
  Datenbank.
- Nachlauf nachts sowie nach Änderungen an Abwesenheit, Zuständigen, Feiertagen und Betriebsruhen. „Anstehend ab“ der Wartung
  wird dabei neu gerechnet.
- Rechte: kein neues Recht zum Setzen (wer die Fälligkeit ändern darf, darf bestätigen). Liste und Widget „Verschobene
  Fälligkeiten“ bekommen ein eigenes Leserecht mit Sicht und Abteilungsgrenze wie die Vorgänge.
- Wächtertest auf die Fälligkeitsspalten, damit kein neuer Schreibweg an der Regel vorbeigeht.
- Nur neuer Rahmen; Handbuch, Änderungsprotokoll, Übersetzungen.

## Bau in zwei Paketen

1. Baustein, Tickets, Aufgaben, Wartung, Rückfrage, Umstellung dieser Termine, Liste und Widget.
2. Prüfpflichten, Schläuche, Messmittel, Betriebsmittel, Meilensteine, KVP, Dokumentenprüfung, Wiedervorlage.
