# Bauplan: ESPPDH-Vorlagen, Etappe 4 (0.82.530)

Entwurf: `specs/2026-12-28-esppdh-vorlagen-design.md`, Etappe 4: eigene Vorlagen (Abschnitt 5 und 7) und Vorschläge des
Copiloten. Freigegeben vom Anwender am 31.12.2026.

## Grundsatz

**Eine eigene Vorlage baut immer auf einer mitgelieferten auf (Grundlage) und ergänzt sie nur.** Baustein, Pins, feste
Schutzwerte (z. B. Messwiderstand), Gefahrenhinweis, elektrischer Anschluss und Einkaufsliste kommen immer aus der Grundlage
und lassen sich nicht ändern oder entfernen. **Freie Texte kann das PDH nicht prüfen:** Eine Person oder der Copilot kann dort etwas
schreiben, das der Schutzschaltung widerspricht. Deshalb stehen alle freien Texte getrennt (`Template.Extra`) mit dem Hinweis „vom PDH
nicht geprüft, bei Widerspruch gilt die Grundlage“ und ersetzen nie etwas aus der Grundlage, auch nicht Bedarf und Probe. Einen freien Programmtext gibt es nicht, ebenso keine Kennwörter.

| Selbst wählbar | Geprüft durch |
|---|---|
| Name, was gemessen wird | Länge |
| zusätzlicher Bedarf, zusätzliche Probe | Länge, stehen getrennt und kommen zur Grundlage dazu |
| je Angabe der Grundlage: beim Anlegen fragen (mit Vorgabe) oder fest vorgeben | `ValidateBlocks` auf jeder Platine der Grundlage |
| Rechnung aus dem Hauptwert (`WERT`), eigene Größe und Einheit | `core/formula`, nur der Bezug `WERT`; eine wählbare Einheit muss dafür fest vorgegeben sein |
| Vorgaben für die Grenzen | Zahl, Mindestens < Höchstens |
| zusätzliche Hinweise, Teile und Schritte (Montage, Einbauort) | Länge, stehen immer getrennt von denen der Grundlage |

Eine Rechnung geht nicht bei Zählern und Stückzahl (Neustart, Zuwachs), nicht bei „Maschine läuft“ (Schwelle) und nicht bei der
Plattenstärke (rechnet schon selbst).

## Ablauf und Fassungen

- Entwurf → **Freigeben** (mit Bestätigung „geprüft“) → Fassung 1, 2, 3 … Erst freigegebene Vorlagen stehen im Assistenten.
- Freigegebene Fassungen sind unveränderlich. Ein Gerät merkt sich seine Fassung und behält sie; die Geräteseite sagt
  „neuere Fassung vorhanden“. Passt sie nach einem Update nicht mehr zur Grundlage, zeigen Ampel, Geräteseite und Vorlage das an.
- **Zurückziehen** nimmt die Vorlage aus dem Assistenten, vorhandene Geräte bleiben. Gelöscht werden nur Vorlagen, die nie
  freigegeben waren, und nur vom Bereichsadministrator.
- Gespeichert wird mit dem gesehenen Stand (`rev`); wer dazwischenkommt, wird nicht überschrieben.

## Rechte

Neu `esppdh.templates` („ESPPDH: Vorlagen anlegen und freigeben“), unter `esppdh.view`; die Migration gibt es, wer `esppdh.admin` hat,
in derselben Abteilung. Eigene Vorlagen gelten für alle Abteilungen: Anlegen und Freigeben geht deshalb nur, wenn das Recht
**überall** gilt (wie bei der Sammelaktion). Ansehen mit `esppdh.view`.

## Copilot

Auf der Seite „Eigene Vorlagen“ liest er die Grundlagen und eigenen Vorlagen (`esp_template_bases`) und legt mit
`propose_esp_template` **einen** Vorschlag ab. „Übernehmen“ macht daraus einen **Entwurf** – freigeben muss immer eine Person mit dem
Recht. Elektrische Anschlüsse schlägt er nicht vor. Hinaus gehen nur die Frage und die Vorlagen, keine Geräte, Anlagen, Messwerte
oder Namen von Personen.

## Schritte (Tests zuerst)

1. `esppdh/own.go`: `Own`, Zusammenbau und Prüfung; `Derived.Calc`.
2. Migrationen 701 (Tabellen, Recht) und 702 (Vorschlagsart), zweimal gegen eine frische postgres:18.
3. Web: Seite, Freigabe, Assistent, Geräteseite und Ampel mit der Fassung des Geräts.
4. Copilot.
5. Handbuch, Änderungsprotokoll, Übersetzungen, Entwurf, AGENTS.md; Prüfung im Browser.
