# Aktualisierung der Vorschriften (Entwurf, 14.12.2026)

Wunsch des Anwenders: „Baue auch eine Aktualisierung der Vorschriften mit ein“.
Vom Anwender am 14.12.2026 bestätigt („Passt, so bauen“).

## Zweck
Niemand soll mit einem veralteten Stand einer Vorschrift arbeiten, ohne es zu merken.

## Baut auf
Wissen › Rechtsquellen (`legal_sources`, Migration 283, `internal/web/legal.go`, Rechte `legal.*`)
auf `feature/inventur-nachweis`, und auf der Quellensammlung
`docs/superpowers/notes/2026-12-14-rechtsquellen-betriebsmittel.md`.

## Ansätze
1. Nur mit PDH-Updates liefern – einfach, der Stand veraltet unbemerkt. Verworfen.
2. **Regelmäßig an der amtlichen Quelle nachsehen, melden, Mensch bestätigt; dazu Lieferung mit
   PDH-Updates. Gewählt.**
3. Selbsttätig übernehmen – Prüffristen dürfen sich nicht ohne Menschen ändern. Verworfen.

## Festlegungen
- Je Quelle: Ausgabe/Stand, Prüfadresse, Prüfart (automatisch oder von Hand), Abstand der Prüfung
  (Vorgabe 1 Monat automatisch, 12 Monate von Hand), verantwortliche Person aus dem Benutzerstamm,
  zuletzt geprüft, Ergebnis der letzten Prüfung.
- Eine gefundene Änderung wird nur vorgemerkt: alter Stand, neuer Stand, Link, gefunden am.
  Übernehmen oder Verwerfen mit `legal.edit`; beides steht im Verlauf. Prüffristen an Anlagen ändert
  das PDH nie.
- Meldung an die verantwortliche Person, ohne eine solche an `legal.admin`. Keine Wiederholung für
  denselben Fund.
- Automatisch abgerufen werden nur https-Adressen einer fest im Programm hinterlegten Liste
  herausgebender Stellen (kein Abruf beliebiger Adressen), mit Zeit- und Größengrenze, ohne
  Weiterleitung auf fremde Rechner, ohne Angaben zum Betrieb in Anfrage oder Kennung.
- Welche Stellen und wie der Stand erkannt wird, richtet sich nach der Quellensammlung (Abschnitt
  „Aktualisierung“). Was sich nicht verlässlich erkennen lässt oder dessen Nutzungsbedingungen den
  Abruf ausschließen, wird von Hand geprüft (Erinnerung).
- Schlägt der Abruf fehl, bleibt der Stand; die Seite zeigt „nicht prüfbar seit …“ statt „aktuell“.
- Abschaltbar; ohne Internet bleibt alles nutzbar. Am Spiegelserver läuft nichts.
- Mit PDH-Updates kommen neue und ersetzte Vorschriften ebenfalls nur als Vorschlag; von Hand
  geänderte oder gelöschte Einträge werden nicht überschrieben oder wiederbelebt.
- Kein neues Recht. Handbuch und Änderungsprotokoll nachziehen.

## Nicht-Ziele
Normtexte (DIN/VDE) speichern; Rechtsberatung; Änderungen am Inhalt automatisch zusammenfassen.

Ergebnis der Quellenpruefung 14.12.2026: automatisch nur gesetze-im-internet.de; DGUV, VdS, BGN, KomNet, BAuA nur verlinken und von Hand pruefen.
