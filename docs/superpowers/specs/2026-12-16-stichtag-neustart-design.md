# Stichtag für das neue Produktivsystem (10.12.2026)

Stand: Entwurf, noch nicht bestätigt, nichts gebaut.

## Ziel

Das neue Produktivsystem (Umzug von 10.10.0.202 auf die Hyper-V-VM) beginnt
ab dem 10.12.2026. Ältere Vorgänge kommen nicht mit, weder aus der Sicherung
von 202 noch aus dem Fremdsystem. 202 bleibt unverändert zum Nachsehen.

## Festlegungen des Anwenders (16.12.2026)

- Vorgänge vor dem Stichtag nicht übernehmen, auch aus dem Fremdsystem.
- Zeitbuchungen vor dem Stichtag ebenfalls löschen.

## Annahmen, noch zu bestätigen

1. Noch offene Vorgänge von vor dem Stichtag bleiben.
2. Erledigte Wartungen und Prüfnachweise bleiben (Aufbewahrung).
3. Abgeschlossene Störungen, Tickets, Aufgaben, Rüstzeiten und Stillstände vor
   dem Stichtag werden gelöscht.

## Teil 1: Abgleich

Am Profil ein Feld „Nur Meldungen ab diesem Datum übernehmen“. Zeilen mit
älterem Anlagedatum werden nicht angelegt und zählen als bearbeitet. Braucht
die Anlagedatum-Spalte; ohne Anlagedatum wird die Zeile übernommen. Bereits
verknüpfte Vorgänge werden weiter abgeglichen.

## Teil 2: Einmalige Bereinigung nach der Wiederherstellung

Seite mit Stichtag, Vorschau (Anzahl je Art, was stehen bleibt und warum),
Pflicht-Datensicherung, Nachfrage mit Zahl und Grund, Protokoll. Recht: nur
Administrator überall.

- Gelöscht: abgeschlossene Vorgänge (Punkt 3) mit Kommentaren, Maßnahmen,
  Anhängen und Verknüpfungen.
- Gelöscht: alle Zeitbuchungen und Terminal-Arbeitszeiten mit Beginn vor dem
  Stichtag, auch ohne Vorgang und an Vorgängen, die bleiben.
- Bleibt: Vorgänge mit Materialbuchungen, weil Lagerbuchungen festgeschrieben
  sind. Sie werden archiviert.
- Bleibt: Stammdaten, Lagerbestände, Lagerbewegungen, Wartungspläne, Dokumente
  der Anlagen, Einstellungen.
- Gelöschte Fremdverknüpfungen bleiben gesperrt, damit nichts neu eingelesen
  wird.

## Vor dem Bau am Code zu prüfen

- Welche Wege Zeitbuchungen löschen dürfen (`timecheck.Writer`).
- Ob „Importe verwalten“ (`extsync/purge*.go`, `recmove.DeleteRecord`) als
  Löschkern auch für von Hand angelegte Vorgänge trägt.
- Weitere Verweise auf Vorgänge (Projekte, KVP, Verknüpfungen, Protokolle).
