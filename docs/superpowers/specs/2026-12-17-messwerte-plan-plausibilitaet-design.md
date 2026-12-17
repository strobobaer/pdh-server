# Entwurf: Messwerte am Gerät – Zuordnung zum Wartungsplan und Plausibilität

Stand 17.12.2026 · Entwurf, noch nicht bestätigt · baut auf 0.82.231/0.82.232 auf
(Messwerte direkt am Gerät, Zeitabstand und Pflicht beim Anlegen).

Wünsche des Anwenders (17.12.2026, sinngemäß):
1. Gibt es für das Gerät keinen Wartungsplan, wird der Messwert erst einmal zurückgestellt.
   Wird ein wöchentlicher Wartungsplan angelegt, kommt alles „täglich“ einmal dazu, die
   14-tägigen alle 2 Wochen usw.
2. Bei „Pflicht“ wird ein Messwert verlangt. Ab dem 2. Wert wird auf Plausibilität zum
   letzten Wert geprüft. Ist der Wert unplausibel, wird er rot hinterlegt. Die Prüfung ist
   aktivierbar. Maßstab: vorhergehender Wert und/oder Min/Max-Toleranz.
3. Gibt es mehrere Wartungspläne für das Gerät, gibt es ab dem 2. Plan ein Auswahlfeld
   „Stamm-Checkpunkte aufnehmen“. Dort wählt man, welche Messwerte dieser Plan abfragt.
   Jeder Messwert wird nur bei **einem** Plan abgefragt.

## 1. Was schon da ist (nicht neu bauen)

- Zyklus je Messwert (`cycle_type`: each, time, counter, event; Einheit und Anzahl),
  `readings.Due` rechnet „fällig“ aus dem Abstand zum letzten Wert. Bei einem wöchentlichen
  Plan ist „täglich“ bei jedem Lauf fällig, „14 Tage“ bei jedem zweiten, „monatlich“ etwa bei
  jedem vierten. Das stimmt mit Wunsch 1 überein.
- Pflicht (`required`), Min/Max (`InRange`), „höchster Anstieg pro Tag“ bei Zählern mit
  Bestätigung (`RiseError`), Eigener Auftrag bei Fälligkeit (`auto_task`, Vorgabe aus).
- Die Messwerte stehen als Schritte im Wartungsauftrag (`steps_measure.go`,
  `wantedMeasures`), je Anlage über `readings.Configs`.

## 2. Zurückgestellt ohne Plan (Wunsch 1)

- Hat die Anlage keinen aktiven Wartungsplan und ist „Eigener Auftrag, wenn fällig“ aus,
  erscheint am Messwert im Reiter „Messwerte“ der Hinweis **„Zurückgestellt – wartet auf
  einen Wartungsplan“** (statt stillen Nichts). Fälligkeit wird nicht gemeldet, kein Ticket.
- Sobald ein Plan für die Anlage aktiv ist, übernimmt er die Messwerte nach den Zyklen.
  Der erste Lauf fragt alle ab (kein Vorwert, `Due` = ja).
- Mit „Eigener Auftrag, wenn fällig“ an bleibt das Verhalten wie heute (eigener Auftrag).

## 3. Ein Messwert gehört zu genau einem Plan (Wunsch 3)

- Neue Tabelle `infra_measure_plans (infrastructure_id, field_id, plan_id, PRIMARY KEY
  (infrastructure_id, field_id))`, `plan_id` → `maintenance_plans ON DELETE CASCADE`.
- Regel in `wantedMeasures`: Ein Messwert wird für einen Auftrag nur abgefragt, wenn
  - die Anlage nur einen aktiven Plan hat (dann fragt dieser alle ab), **oder**
  - der Messwert diesem Plan zugeordnet ist, **oder**
  - er keiner Zuordnung hat und der Plan der **älteste aktive Plan** der Anlage ist
    (Vorgabe, damit nach dem Anlegen eines zweiten Plans nichts doppelt oder gar nicht
    abgefragt wird).
- Wartungsplan-Editor: Hat die Anlage mehr als einen aktiven Plan, zeigt jeder Plan (der
  erste nur lesend als Übersicht, ab dem zweiten bearbeitbar) ein Feld **„Stamm-Checkpunkte
  aufnehmen“** mit Haken je Messwert der Anlage (Name, Einheit, Zyklus) und dem Hinweis, bei
  welchem Plan der Messwert jetzt liegt. Ein Haken nimmt den Messwert aus dem anderen Plan
  heraus (nie bei zwei Plänen gleichzeitig).
- **Anwender 17.12.2026:** Ein neuer oder aufgenommener Messwert wird sofort vom vorhandenen
  aktiven Plan mitgenommen (bei mehreren der älteste), auch in offenen Aufträgen, solange er
  dort noch ohne Wert ist. „Zurückgestellt – wartet auf einen Wartungsplan“ gilt nur, wenn die
  Anlage gar keinen Plan hat.
- **Ruht** ein Plan (deaktiviert), pausiert die Abfrage seiner Messwerte: sie gehen **nicht**
  an einen anderen Plan und werden nirgends abgefragt; am Messwert steht „Pausiert – Plan
  ruht“. Beim Fortsetzen laufen sie weiter (Zyklen rechnen ab dem letzten Wert). Ruhen alle
  Pläne, gilt ebenfalls „Pausiert“. Nur beim **endgültigen Löschen** eines Plans entfällt die
  Zuordnung (ON DELETE CASCADE) und die Vorgabe greift: ältester verbleibender Plan. Nie
  gehen Messwerte oder Werte verloren.
- Recht: wer den Plan bearbeiten darf (`maintenance.edit` am Plan, Abteilung der Anlage per
  `hasPermRec`).

## 4. Plausibilität (Wunsch 2)

Zuschaltbar je Messwert (Feldsatz, „Angaben an dieser Anlage“, Formular „Messwert
hinzufügen“). Neue Spalten an `field_measures` und `infra_measures` (an der Anlage NULL =
Vorgabe): `plausible boolean`, `plausible_pct double precision (>0)`,
`plausible_abs double precision (>0)`.

- Nur für **Zahlen**, ab dem **zweiten** gültigen Wert (kein Vorwert → keine Prüfung).
- Maßstäbe, jeweils nur geprüft, wenn angegeben: Abweichung zum Vorwert in Prozent
  `|neu − alt| / |alt| · 100 > pct` (bei Vorwert 0 nur absolute Abweichung), absolute
  Abweichung `|neu − alt| > abs`, sowie Min/Max des Messwerts. Unplausibel, sobald eine
  Bedingung verletzt ist.
- Unplausibel: Das Eingabefeld und der gespeicherte Wert werden **rot hinterlegt** (Token
  `--err-soft`, Rand `--err`), daneben steht „Vorwert 4,1 bar (17.12.), erlaubt ±20 %“ bzw.
  „außerhalb 1–4 bar“. In der Checkliste, im Reiter „Messwerte“ (Karte, Verlauf, Diagramm
  als roter Punkt) und im Verlauf des Wartungsauftrags.
- **Speichern:** Vorgabe (siehe Frage 1): Der Wert lässt sich nur nach Bestätigung „Wert
  stimmt“ mit kurzem Grund speichern (wie die Anstiegsbestätigung `ConfirmRise`). Der Grund
  steht am Wert. „Pflicht“ verlangt weiterhin einen Wert, ersetzt aber die Bestätigung nicht.
- **Wer nachfragt (festgelegt):** Nachgefragt wird bei Eingabe von Hand – Checkliste/Assistent,
  Reiter „Messwerte“, Feldsatz-Formular und REST (409 mit `ask: "implausible"`; Bestätigen mit
  `confirm_plausible` und `note`). Eigenes Feld `ConfirmPlausible` (nicht `ConfirmRise`). Nur
  **gekennzeichnet, nie nachgefragt** werden: Quellen, Dateiimport, Tankung, KI-Zugang und die
  PDH-App (sie kann die Rückfrage noch nicht; Quelle `app` setzt `PlausMarkOnly`).
- Vorwert 0 mit nur Prozent: „Vorwert 0 – Prozentprüfung nicht möglich“ (ungeprüft). Ein
  gekennzeichneter, nicht bestätigter Ausreißer gilt nicht als Vorwert. Grund über 450 Zeichen wird abgelehnt.
- Ticket: bei „außerhalb“ (Einstellung „Ticket erzeugen“) und bei bestätigten oder von Hand gespeicherten
  Ausreißern, nie bei Importwerten; mit Vorwert im Text.
- Fehler beim Lesen des Vorwerts: Prüfung entfällt nicht still, sondern der Wert wird als
  „nicht prüfbar“ gespeichert und am Wert vermerkt.

## 5. Oberfläche

- Formular „Messwert hinzufügen“ und „Angaben an dieser Anlage“: Haken „Plausibilität
  prüfen“, Felder „Abweichung zum Vorwert in %“ und „absolut“ (nur sichtbar bei Haken).
- Feldsatz-Editor (Messangaben): dieselben Felder als Vorgabe.
- Plan-Editor: Feld „Stamm-Checkpunkte aufnehmen“ (Abschnitt 3).
- Rot nur über Token, beide Stile, hell/dunkel, mit Text neben der Farbe (Barrierefreiheit,
  Farbe allein genügt nicht).
- Handbuch: Kapitel „Messwerte“ und „Wartung“ (So geht’s), Skizze anpassen;
  Änderungsprotokoll `### Neu`.

## 6. Migration und Tests

- Migration (nächste freie Nummer): Tabelle `infra_measure_plans`, sechs neue Spalten,
  Index; `migrations/checksums.txt` mit `PDH_MIGRATIONS_APPEND=1`.
- Tests: Zuordnung (ein Plan, zwei Pläne, Vorgabe auf ältesten, Umhängen, Plan
  deaktiviert), „nur bei einem Plan abgefragt“ (nie doppelt), Zurückgestellt (kein Plan →
  Hinweis, Plan angelegt → Lauf), Plausibilität (erster Wert nicht, zweiter innerhalb/außerhalb
  nach %, absolut, Min/Max, Vorwert 0, Ja/Nein ausgenommen, Bestätigung mit Grund), Rechte
  (Plan bearbeiten in fremder Abteilung 403), Wächter für `wantedMeasures` und
  Plan-Editor-Vorlage. Browser: Fiori/Fluent, hell/dunkel, 320–1366 px, rote Darstellung.

## 7. Zuschnitt

Zwei kurze Pakete, je eigene Version:
1. **Plausibilität** (Abschnitt 4 und 5, Migration mit den sechs Spalten).
2. **Plan-Zuordnung und Zurückgestellt** (Abschnitt 2 und 3, Tabelle).

## 8. Offene Fragen

1. Soll ein unplausibler Wert nur rot und mit Bestätigung gespeichert werden (Vorschlag),
   oder nur rot ohne Bestätigung?
2. Plausibilität auch für Ja/Nein? Vorschlag: nein, nur Zahlen.
3. Beim Anlegen des zweiten Plans: Sollen die vorhandenen Messwerte beim ersten Plan
   bleiben (Vorschlag) oder hälftig verteilt werden? Beim ersten Plan bleiben ist am
   sichersten, nichts ändert sich ohne Zutun.
