# Schutz vor vollem Datenträger ohne Netzlaufwerk (AGENTS.md, Punkt 33)

Stand 29.12.2026, Zweig `wal-schutz`, vorläufig 0.82.509, keine Migration.

## Anlass

Fehlt das Netzlaufwerk, legt PostgreSQL jede fertige WAL-Datei in `pdh-wal-spool` ab, und niemand holt sie ab
(13 GB in drei Tagen). Ist der Datenträger voll, steht die Datenbank.

## Heute

- `archive_command` kopiert in den Zwischenspeicher, der Update-Agent (`dr_files.go`) verschiebt jede Minute aufs Laufwerk.
- Gewarnt wird nach 1 Stunde oder ab 2 GB („WAL-Dateien stauen sich“) – mit der Zahl der Dateien im Text, also alle
  5 Minuten neu. Angehalten wird nie.
- Ausschalten entfernt die Einstellung und startet PostgreSQL neu.
- Zwei stille Lücken: Aus- und wieder Einschalten verlangt keine neue Grundsicherung. Im Verbund bleibt der Agent des
  zweiten Servers eingeschaltet und archiviert nach einem Rollentausch weiter, obwohl die Sicherung aus ist.

## Entscheidungen

**Wer anhält:** das `archive_command` selbst, nicht der Agent. Es ruft das Skript
`/usr/local/lib/pdh/pdh-wal-spool.sh` auf (gehört root, läuft als `postgres`). So wirkt der Schutz auch, wenn der
Agent steht oder das WAL schneller wächst als sein Minutentakt.

**Schwellen** (freier Platz des Datenträgers, auf dem der Zwischenspeicher liegt):

| Stufe | Bedingung | Folge |
|---|---|---|
| staut sich | älteste Datei über 1 h oder über 2 GB | Meldung (wie bisher, nur noch einmal) |
| knapp | Zwischenspeicher ab 1 GB und frei unter 2 × Reserve | Meldung mit freiem Platz und Schwelle |
| anhalten | Zwischenspeicher ab 1 GB und frei unter Reserve | Archivierung hält an |
| anhalten (Notgrenze) | frei unter 1 GB, egal warum | Archivierung hält an |

Reserve = 10 % des Datenträgers, mindestens 5 GB, höchstens 50 GB. Unter 1 GB im Zwischenspeicher brächte Anhalten
nichts und kostete nur die Lücke.

**Was „anhalten“ heißt:** Das Skript vermerkt zuerst dauerhaft (`luecke/angehalten`: erste fehlende Datei, Zeit, Grund),
erst danach meldet es PostgreSQL „erledigt“, ohne zu kopieren. PostgreSQL räumt sein WAL dann normal auf – würde das
Skript stattdessen einen Fehler melden, liefe `pg_wal` auf demselben Datenträger voll. Gelingt der Vermerk nicht, wird
nichts verworfen. Datenbank, Spiegelung (Replikations-Slots) und die schon abgelegten Dateien bleiben unberührt.
History-Dateien (winzig) werden auch angehalten noch abgelegt.

**Lücke ehrlich zeigen:** Eine Lücke hat Beginn (letzte gesicherte Datei), Grund und Ende X. Solange sie offen ist:
Fehler auf der Karte, `last_base_ok = false`. Die Liste steht in `state.json` und als `luecken.json` im Sicherungsordner;
beide Server führen dieselbe Liste zusammen. `pdh-restore.sh` lehnt einen Zeitpunkt in einer Lücke ab und nennt die
Grundsicherung für den letzten Stand davor; endet die Wiederherstellung vorher, bricht es sofort mit Erklärung ab (bisher 30 Minuten Warten).

**Von selbst weiter:** Ist das Laufwerk wieder da, verschiebt der Agent den Rest, schreibt `luecken.json`, entfernt den
Vermerk (ab dann wird wieder archiviert) und stößt sofort eine Grundsicherung an. Erst sie schließt die Lücke. Bedingung:
Zwischenspeicher leer und mindestens 1,5 GB frei, sonst hin und her.

**Ausschalten ohne Neustart:** `archive_mode` lässt sich nur mit Neustart ändern. Deshalb bleibt es an,
`archive_command` wird `/bin/true`, danach nur `pg_reload_conf()`. Wiedereinschalten braucht dann auch keinen Neustart.
Ausschalten beginnt ebenfalls eine Lücke, Einschalten verlangt die Grundsicherung.

**Im Verbund:** Ist im PDH ausdrücklich ausgeschaltet (Eintrag vorhanden und leer), der Agent dieses Servers aber an,
schaltet `drWatch` ihn aus (Gegenstück zu `drHeal`).

**Bestehende Server:** Der Agent tauscht nach dem Update die Einstellung selbst aus, nur mit Neuladen, nie mit Neustart.

**Sicherheit:** Das Skript gehört root in einem root-Ordner. Im Zwischenspeicher (gehört `postgres`) liest und löscht
der Agent nur über `os.Root`, nur normale Dateien, mit Größengrenze und strenger Prüfung des Inhalts. Gelöscht wird nur
dort: übertragene WAL-Dateien wie bisher und der Vermerk.

**Meldung und Rechte:** Karte „Ausfallschutz“ (nur Administratoren, wie die Seite), Meldung über `drWatch` einmal je
Zustand – reine Zahlenänderungen melden nicht neu. Kein eigenes Widget.

**Grenze:** Füllt etwas anderes den Datenträger auf 0 Byte, kann PostgreSQL kein neues WAL anlegen und bricht ab (im Labor
nachgestellt; danach lief sie wieder an, Haupt- und Spiegeldatenbank hatten gleich viele Zeilen). Das verhindert nur mehr Platz.

## Plan

1. Agent: Skript, Einschalten, Ausschalten ohne Neustart, Auffrischen (`dr_guard.go`, `dr_postgres.go`), Tests.
2. Agent: Lücken führen, weiterlaufen, `luecken.json`, Status (`dr_gap.go`), Tests.
3. `pdh-restore.sh`: Lücken beachten, sofort abbrechen.
4. PDH: Karte, Meldungen, Ausschalten am zweiten Server, i18n, Handbuch, CHANGELOG, VERSION.
5. Labor: PostgreSQL 18 in Docker auf kleinem ext4, voll laufen lassen, weiterlaufen, wiederherstellen.

## Fragen an den Anwender

1. Schwellen so lassen oder auf der Karte einstellbar machen? (gebaut: fest)
2. Bleibt das Laufwerk für immer weg, liegen die schon abgelegten Dateien weiter auf dem Server. Soll es einen Knopf
   „Zwischenspeicher leeren“ mit Bestätigung geben? (gebaut: nur Anzeige, nichts wird gelöscht)
