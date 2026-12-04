# 0.82.105 – KI-Vorschlag für Unteranlagen und Zuordnungsliste

Auftrag des Anwenders (04.12.2026, Wahl „B“): Der KI-Zugang schlägt fehlende Unteranlagen vor und ersetzt
Einträge der Zuordnungsliste eines Abgleichs; der Anwender bestätigt beides zusammen mit einem Klick.
Anlass: Am Abgleich „Instandhaltung“ müssten sonst 8 Anlagen angelegt und rund 25 Nummern von Hand umgestellt werden.

## Ablauf
1. Die KI ruft das neue Werkzeug `sync_map_propose` auf. Es schreibt nichts am Abgleich und an den Anlagen, sondern
   speichert einen Vorschlag (`mcp_proposals`, neue Art `sync_map`) und nennt den Link `/ki-vorschlag/{id}` (7 Tage gültig).
2. Die Seite „KI-Vorschlag“ zeigt: Profil, **neue Anlagen** (Pfad, Typ) und **geänderte Nummern**
   (Nummer, Liste, bisher → neu), dazu die Zahl der unveränderten. Jede Zeile hat ein angehaktes Kästchen;
   Abgewähltes wird nicht ausgeführt. Braucht eine Nummer eine abgewählte neue Anlage, entfällt sie ebenfalls (Hinweis).
3. „Übernehmen“ legt die Anlagen an und ändert die Liste in **einer** Transaktion: alles oder nichts, genau einmal.

## Eingabe von `sync_map_propose`
`profile_id`, `request_id`, `reason` (kurzer Text), `entries[]` mit
- `kind`: `asset`, `asset_part`, `category`, `downtime_reason`, `setup_reason`
- `foreign_key`: Nummer im Fremdsystem
- `target`: Pfad der Anlage bzw. Name des Katalogeintrags
- `create_type` (nur `asset`/`asset_part`): Typ, falls es die Anlage noch nicht gibt. Der Elternpfad muss vorhanden sein
  oder selbst im Vorschlag neu angelegt werden (höchstens drei neue Ebenen).
Höchstens 500 Einträge und 100 neue Anlagen. Doppelte Nummern, mehrdeutige Pfade, unbekannte Ziele: Fehler mit Nennung
aller betroffenen Zeilen, nichts wird gespeichert. Einträge ohne Änderung zählen nur. Zusätzlich `template_id` statt
`entries`: Die Liste kommt aus der Vorlage (fehlende Anlagen darin sind Fehler).

## Rechte (kein neues Recht)
- Vorschlagen: `mcp.write` und `sync.edit` am Profil – Sichtbarkeit wie `sync_profile_draft`.
- Ansehen: wer vorgeschlagen hat oder `sync.edit` am Profil hat. Anlagenpfade, die die Person nicht sehen darf, stehen neutral da.
- Übernehmen: `sync.edit` am Profil, je Zeile dieselbe Prüfung wie beim Speichern der Liste (`syncMayChangeAssetEntry`, altes
  und neues Ziel), für neue Anlagen `infrastructure.edit` am Elternknoten (`infraParentAllowed`). Geprüft beim Übernehmen, nicht
  beim Vorschlagen. Fehlt ein Recht, ist die Zeile nicht wählbar und nennt den Grund.

## Regeln beim Übernehmen
- Zustand des Profils wie beim Speichern der Liste in der Oberfläche (gleiche Sperren, gleiche Folge für den Zustand, Historie).
- Hat jemand eine Nummer seit dem Vorschlag geändert, wird sie nicht überschrieben: Die Seite zeigt den jetzigen Stand, und die
  Person bestätigt noch einmal.
- Gibt es die neue Anlage inzwischen (gleicher Name unter demselben Elternknoten, ohne Groß/Klein), wird sie verwendet statt doppelt angelegt.
- Neue Anlagen erben Standort, Kostenstelle und Abteilung wie „Sammelanlegen“; Verlaufseintrag an der Anlage und am Elternknoten.
  Sperre `treeMoveMu` wie beim Anlegen/Verschieben.
- Zuständigkeiten (Gruppe/Person) an Kategorie-Einträgen bleiben erhalten.
- Nichts davon wendet den Abgleich an oder schaltet ihn scharf. Nicht in Wartung, nicht am Spiegel.

## Anzeige
Baustein-Seite wie der Feldsatz-Vorschlag (Fiori/Fluent, hell/dunkel, 320–1366 px, am Handy Zeilen untereinander). Handbuch
(Kapitel KI-Zugang und Abgleich), Änderungsprotokoll, Übersetzungen.

## Nicht in diesem Paket
Rückmeldung und Kommentare ins Fremdsystem, zweistufiges Nachschlagen, Nummern aus Feldsätzen (folgen als nächstes Paket).
