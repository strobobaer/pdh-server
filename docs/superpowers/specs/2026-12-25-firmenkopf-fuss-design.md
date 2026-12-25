# Firmenweite Kopf- und Fußzeile im Designer

Stand 25.12.2026 – **bestätigt 25.12.2026**, mit den Ergänzungen unten (Vorlagen umstellen, Export)

## Ziel

Kopf und Fuß werden **einmal für die ganze Firma** im Designer gestaltet. Alle Dokumente übernehmen sie
selbst. Wer das Logo verschiebt oder eine Pflichtangabe ergänzt, ändert das an einer Stelle.

Anwender 25.12.2026: „Es fehlen im Designer die firmenweiten globalen Kopf- und Fußzeilen“ – bestätigt und
gleich nach dem laufenden Merge anzugehen.

## Heute

- Kopf und Fuß gehören zum einzelnen Dokument. Die mitgelieferten Vorlagen bringen denselben fest eingebauten
  Firmenkopf mit (Logo, Titel, Firma, Anschrift, Nummer, Freigabe; Fuß mit Pflichtangaben).
- Nur der alte Editor hat den Knopf „Firmenkopf als Master“. Der neue Designer hat nichts davon.
- Gestaltbar ist der Firmenkopf nirgends.
- Fertige Protokolle speichern ihre Vorlage mit und ändern sich nachträglich nicht.

## Wege

| Weg | Dafür | Dagegen |
|---|---|---|
| **A – eigenes Firmendokument „Kopf und Fuß“** im Dokumentenmodul (empfohlen) | gleicher Designer, Stände mit Freigabe und Verlauf sind schon da | neue Dokumentart |
| B – Einstellung mit eigenem kleinen Editor | schnell | kein Verlauf, keine Freigabe, zweiter Editor |
| C – über Firmenvorlage je Art mit Sperren | gibt es teilweise | je Art einzeln, also nicht firmenweit |

Gewählt wird A, sofern der Anwender nichts anderes sagt.

## So funktioniert es

1. **Designer → „Firmenweiter Kopf und Fuß“.** Zwei Fassungen: **Hochformat** und **Querformat** (Schichtplan, A4 und A3 quer). Je Fassung
   Höhe von Kopf und Fuß und die Objekte (Logo, Text, Linie, Felder wie Titel, Firma, Anschrift, Nummer,
   Freigabe, Pflichtangaben, Seitenzahl). Änderungen gelten erst nach der Freigabe.
2. **Je Dokument** wählt man im Designer: **Firmenkopf** (Vorgabe), **eigener Kopf** oder **ohne** – für Kopf
   und Fuß getrennt. Bei „Firmenkopf“ ist er sichtbar, aber dort nicht veränderbar.
3. **Ausgangsstand** ist der heutige eingebaute Firmenkopf.
4. **Alle vorhandenen Vorlagen, auch freigegebene und angepasste,** stehen nach dem Update auf „Firmenkopf“ und
   drucken immer den **freigegebenen** Kopf und Fuß (Anwender 25.12.2026). Sie müssen dafür nicht neu
   freigegeben werden. Angepasste eigene Köpfe bleiben in der Vorlage gespeichert; wer einen braucht, stellt
   dort wieder auf „eigener Kopf“.
5. **Schon festgeschriebene Ausdrucke** (fertige Protokolle, ausgefüllte und unterschriebene Formulare)
   behalten ihren Stand.

## Export nach Word und Excel (Anwender 25.12.2026, eigene Version nach Kopf und Fuß)

- Überall, wo heute ein PDF aus einer Vorlage entsteht (Protokoll, Schein, Formular, Schichtplan), gibt es daneben
  **„Word“** und **„Excel“**, mit denselben Rechten und demselben Inhalt.
- **Word** (.docx): Firmenkopf und Fuß als echte Word-Kopf- und Fußzeile; Texte, Felder und Tabellen
  bearbeitbar. Das Layout ist ähnlich, aber nicht millimetergenau wie im PDF.
- **Excel** (.xlsx): Kopfangaben, Felder und jede Tabelle als echte Zellen mit Zahlen und Datumswerten zum
  Weiterrechnen; Kopf und Fuß in der Druck-Kopfzeile.
- Festlegung Claude: Maßgeblich bleibt das PDF. Der Export ist eine Kopie und verändert nichts am Datensatz.

## Umfang

- **Gilt für:** Protokolle, Scheine, Formulare, Ausfüllformulare (A4 hoch) und den **Schichtplan** (quer,
  Anwender 25.12.2026).
- **Gilt nicht für:** Etiketten, Folien, Mails (haben ihre eigene Fußzeile).
- **Nicht in diesem Paket:** eigene Köpfe je Abteilung, die Listen-Ausdrucke außerhalb des Designers
  (z. B. Inventur, Kanban), die übrigen Lücken des Designers aus der Prüfliste zu den alten Editoren.

## Rechte und Widget

Der Export braucht kein neues Recht: Wer das PDF sehen darf, darf exportieren.

- Neues Recht **„Firmenkopf gestalten“** (`forms.letterhead`), nur firmenweit, nicht je Abteilung. Es geht an
  die Rollen, die heute die Formulare verwalten (`forms.admin`). Freigabe wie bisher mit `forms.release`.
- Widget **„Dokumente mit eigenem Kopf oder Fuß“** (Anzahl und Liste; zeigt Vorlagen, die bewusst abweichen),
  nur für dieses Recht.
- Nur im neuen Rahmen. Handbuch und Änderungsprotokoll werden mitgeführt.
