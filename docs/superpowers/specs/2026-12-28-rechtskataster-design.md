# Rechtskataster (Kurzentwurf, 28.12.2026)

**Status: bestätigt 28.12.2026**, noch nichts gebaut. Stand: `main` 0.82.482. Versions- und
Migrationsnummern werden beim Bau vergeben. **Keine Rechtsberatung:** Das PDH ordnet und erinnert.
Ob eine Vorschrift gilt und welche Frist richtig ist, entscheidet der Betrieb.

## 1. Was schon da ist

Der Grundstock ist gebaut. Das Kataster **erweitert** ihn, es entsteht keine zweite Liste.

| Vorhanden | Wo im Code |
|---|---|
| Seite Wissen → Rechtsquellen: Titel, Fundstelle, Link, Ausgabe/Stand, Abrufdatum, Kennzeichen (gelesen/unsicher), verantwortliche Person | `internal/web/legal.go`, `web/templates/legal.gohtml`, Migration 283 |
| Prüfung des Stands: automatisch nur bei gesetze-im-internet.de, sonst Erinnerung von Hand; Änderungen nur als Vorschlag, mit Verlauf | `legal_updates.go`, Migration 310 |
| Mitgelieferte Vorschriften für Betriebsmittel als Vorschlag (BetrSichV, AwSV, StVZO, DGUV, ASR, TRBS, VDE nur als Verweis) | `legal_catalog.go` |
| Prüfpflichten je Anlage: Turnus, zuständige Person, Erinnerung, Nachweis mit Datei, Wartungsauftrag | `infra_obligations.go`, `infra_obligation_files.go`, Migrationen 109, 254, 300, 503 |
| Fristenliste über alle Anlagen; Prüftermin an einem Arbeitstag vor der Frist | `equipment_deadlines.go`, `internal/core/duedate/kinds.go` |

**Es fehlt:** Was verlangt die Vorschrift von uns? Gilt sie überhaupt? Wo ist die Pflicht erfüllt, wo
nicht? Das Feld „Grundlage“ einer Prüfpflicht ist freier Text ohne Verbindung zur Rechtsquelle.
Pflichten ohne Anlage (z. B. eine jährliche Unterweisung) haben keinen Platz, denn eine Prüfpflicht
braucht immer eine Anlage.

## 2. Ziel und Umfang

Je Vorschrift ist auf einen Blick zu sehen: gilt für uns ja/nein (mit Begründung), welche Pflichten
folgen daraus, wer ist zuständig, wann ist die nächste Prüfung, wo liegt der Nachweis.

**Nicht dabei:** Normtexte (DIN/VDE) speichern, Pflichten selbsttätig aus Gesetzestexten ableiten,
Fristen selbsttätig ändern, Rechtsbewertung durch die KI, automatischer Abruf von DGUV, VdS, BG, BAuA
und ähnlichen Seiten (dort untersagt, daher nur Verweise).

## 3. Bedienung (neuer Rahmen)

Die Seite „Rechtsquellen“ heißt künftig **„Rechtskataster“** (Adresse und Rechte bleiben).

- **Links** der Baum nach Art: EU-Recht, Gesetz, Verordnung, Unfallverhütung (DGUV), Technische Regel,
  Norm (Verweis), Verwaltung/Praxis, eigene Auflagen (z. B. Genehmigungsbescheid).
- **Mitte** die Vorschrift: „Gilt für uns“, Kurzfassung in eigenen Worten, gültig von/bis,
  **Quelle mit Gesetz, §, Link und Stand (Pflichtangaben)**, darunter die Karte „Pflichten“.
- **Pflicht anlegen** mit Assistent: Was ist zu tun? → Paragraf → an Anlagen oder betrieblich →
  Turnus → zuständig → Art des Nachweises.
- **An Anlagen:** „Auf Anlagen anwenden“ zeigt eine Liste zum Ankreuzen und legt nach Bestätigung
  gewöhnliche Prüfpflichten an. Frist, Erinnerung, Auftrag und Nachweis laufen wie heute. Vorhandene
  Prüfpflichten lassen sich zuordnen; der alte Text „Grundlage“ bleibt stehen.
- **Mitgelieferte Pflichten** kommen als Vorschlag mit Quelle (Gesetz, §, Link, Stand), nur zu den schon
  gelieferten Vorschriften. Jeder wird einzeln übernommen oder verworfen; ein „Alle übernehmen“ gibt es
  nicht. Verworfenes kommt nicht wieder. Ohne Bestätigung entsteht keine Pflicht und keine Frist.
- **Betrieblich** (Etappe 3): Pflicht mit eigener Frist und „Erledigt“ samt Datei, ohne Umweg über eine Anlage.
- **Menüband:** Neue Vorschrift, Neue Pflicht, Anwenden, Geprüft, Drucken/CSV (Kataster mit Stand).
- **An der Anlage** wird aus „Grundlage“ eine Auswahl mit „+“; Freitext bleibt möglich.

Ändert sich eine Vorschrift, steht an ihren Pflichten „Vorschrift geändert – bitte prüfen“, bis eine
Person das bestätigt. Fristen ändert das PDH nie selbst.

**Beispiel mit Quelle:** BetrSichV § 3 Abs. 6 (Art, Umfang und Fristen der Prüfungen festlegen) und § 14
Abs. 7 (Ergebnis aufzeichnen, mindestens bis zur nächsten Prüfung aufbewahren).
Links: https://www.gesetze-im-internet.de/betrsichv_2015/__3.html und `…/__14.html`; Stand: zuletzt
geändert durch Art. 27 G v. 18.12.2025 I Nr. 347; abgerufen am 28.12.2026.

## 4. Rechte und Sicht

- Es bleiben `legal.view`, `legal.edit`, `legal.admin`; **kein neues Recht**. Die Vorschriften gelten für
  das ganze Unternehmen, geändert wird nur mit dem Recht „überall“.
- **Bestätigen genügt durch eine Person** mit `legal.edit`: „Gilt für uns“, Vorschläge und Änderungen. Wer
  bestätigt hat und wann, steht im Verlauf. Kein Vier-Augen-Prinzip.
- Festlegung vom 14.12.2026: Bearbeiten soll, wer Prüfpflichten pflegt. Heute folgt `legal.edit` dem
  Recht für Dokumente (`ms.edit`, Migration 283). Eine Migration gibt es zusätzlich allen, die
  `infrastructure.obligations` **überall** haben; niemand verliert etwas.
- Eine betriebliche Pflicht kann eine Abteilung haben. Dann sehen und erledigen sie nur Personen mit
  Recht in dieser Abteilung (`hasPermRec`) und die zuständige Person.
- Prüfpflichten an Anlagen erscheinen nur mit Sicht auf die Anlage (`obligationSight`). Zahlen zählen
  nur Sichtbares; daneben steht „weitere in anderen Abteilungen“. „Anwenden“ prüft das Recht je Anlage.

## 5. Widget

„Rechtskataster“: überfällige und bald fällige Pflichten, Vorschriften mit offener Änderung, noch nicht
bewertete Vorschriften; dieselbe Sicht wie die Seite. „Fällige Prüfpflichten“ gibt es schon und bleibt.

## 6. Datenmodell (grob)

- `legal_sources` erweitert: Gruppe, gilt (ja/nein/offen) mit Begründung, Kurzfassung, gültig von/bis.
- `legal_duties` neu: Vorschrift, Titel, Paragraf, Turnus, Zuständige (über `core/assignees`), Abteilung,
  nächste Frist, bestätigter Stand der Vorschrift.
- `legal_duty_log` neu: Nachweise betrieblicher Pflichten mit Ergebnis und Datei.
- `infra_obligations.legal_duty_id` neu, freiwillig; Löschen der Pflicht löst nur die Verknüpfung.
- `duedate`: eine weitere Art für betriebliche Pflichten. Die Frist bleibt stehen, der Arbeitstag davor
  steht wie bei Prüfpflichten nur in `due_shifts`.

## 7. Etappen

0. **Vorab: Startbestand Maschinen** als kleines Paket in der heutigen Seite „Rechtsquellen“, unabhängig vom
   Rest und vor dem 20.01.2027: Maschinenrichtlinie 2006/42/EG und Maschinenverordnung (EU) 2023/1230 mit
   deutschem Durchführungsgesetz. Bauplan mit Quellen: `../plans/2026-12-28-maschinenverordnung.md`.
1. Vorschriften: Baum, Gruppen, „Gilt für uns“, Kurzfassung, gültig von/bis, Druck und CSV.
2. Pflichten an Anlagen: Verknüpfung, „Auf Anlagen anwenden“, mitgelieferte Vorschläge mit Quelle, Hinweis
   bei Änderung, Widget.
3. Betriebliche Pflichten (ohne Anlage, z. B. Unterweisung) mit Frist, Nachweis und Erinnerung.

Handbuch-Kapitel „Rechtsquellen“ und Änderungsprotokoll je Etappe.

## 8. Risiken

- **Falsche Sicherheit:** „Alles grün“ heißt nur, dass eingetragene Pflichten erledigt sind. Die Seite sagt
  das und zeigt unbewertete Vorschriften immer mit.
- **Pflicht oder Richtwert:** DGUV Regeln und TRBS enthalten oft Richtwerte. Jede Pflicht trägt das
  Kennzeichen „vorgeschrieben“ oder „Richtwert, vom Betrieb festgelegt“.
- **Doppelte Prüfpflichten** beim Anwenden: gleiche Titel an der Anlage werden vorher angezeigt.
- **Veraltete Links:** Die Erinnerung zur Prüfung von Hand ist dafür schon da.

## 9. Antworten des Anwenders (28.12.2026)

1. **Pflichten ohne Anlage:** ja, als eigene Etappe nach den Anlagen (1a → Etappe 3).
2. **Mitgelieferte Pflichten:** Vorschläge mit Quelle für die schon gelieferten Vorschriften, jede einzeln zu
   bestätigen (2a → Abschnitt 3, Etappe 2).
3. **Bestätigen:** eine Person mit Bearbeitungsrecht genügt (3a → Abschnitt 4).
4. **Startbestand Maschinen:** wird wegen des 20.01.2027 vorgezogen (4a → Etappe 0).
