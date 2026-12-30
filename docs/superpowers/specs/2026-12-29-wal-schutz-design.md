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
| anhalten (Notgrenze) | Zwischenspeicher ab 256 MB und frei unter 1 GB | Archivierung hält an |
| anhalten (harte Grenze) | frei unter 512 MB, egal warum | Archivierung hält an |

Reserve = 10 % des Datenträgers, mindestens 5 GB, höchstens 50 GB. Unter 1 GB im Zwischenspeicher brächte Anhalten
nichts und kostete nur die Lücke. Deshalb zählt als Rückstau nur, was direkt im Zwischenspeicher aufs Laufwerk wartet, nicht der Ordner
`quarantaene`; dessen Dateien löscht der Agent nach der Aufbewahrungsfrist (mindestens 14 Tage).

**Was „anhalten“ heißt:** Das Skript vermerkt zuerst dauerhaft (`luecke/angehalten`: erste fehlende Datei, Zeit, Grund),
erst danach meldet es PostgreSQL „erledigt“, ohne zu kopieren. PostgreSQL räumt sein WAL dann normal auf – würde das
Skript stattdessen einen Fehler melden, liefe `pg_wal` auf demselben Datenträger voll. Gelingt der Vermerk nicht, wird
nichts verworfen. Datenbank, Spiegelung (Replikations-Slots) und die schon abgelegten Dateien bleiben unberührt.
History-Dateien (winzig) werden auch angehalten noch abgelegt.

**Lücke ehrlich zeigen** (nach zwei Prüfungen am 29.12. neu gefasst; im Zweifel gilt sie als offen):

1. Wer unterbricht, vermerkt zuerst die Lücke. Solange sie offen ist: Fehler auf der Karte, `last_base_ok = false`.
2. Freigegeben wird erst, wenn die Lücke auf dem Laufwerk steht, und unter derselben Sperre (`flock` auf den Zwischenspeicher), die das
   Skript bis zu seinem Ende hält. Danach liest der Agent die Schreibposition der Datenbank (`ResumedWAL`), aber nur, wenn `archive_command`
   wirklich das Skript ist. Ist es das nicht (Abbruch beim Umschalten, von Hand geändert), stellt er es wieder her.
3. Geschlossen wird nur durch eine bestimmte Grundsicherung derselben Zeitlinie, die ab `ResumedWAL` beginnt. Fehlt sie später, ist die Lücke
   wieder offen. Uhrzeiten entscheiden nichts.
4. Unabhängig davon muss von der neuesten Grundsicherung an jede WAL-Datei im Archiv liegen. Fehlt eine, ist das eine Lücke – auch nach einem
   Absturz zwischen Vermerk und Veröffentlichung oder bei verlorenem Zustand.

Eine geschlossene Lücke fällt weg, sobald keine Grundsicherung mehr vor ihrem Ende liegt – auch wenn die schließende im selben Aufräumlauf
wegfiel. Lag die schließende auf einer verworfenen Zeitlinie, ist die Lücke wieder offen.

Jeder Server schreibt nur seine eigene `luecken-<Server>.json` und liest andere mit (meist hat jeder Server ohnehin seinen eigenen Ordner). Eine
fremde Datei, die sich einen Tag lang nicht geändert hat, übernimmt er und benennt sie um. Die eigene nennt auch die zuletzt übertragene
WAL-Datei (`letzte_wal`): Fehlt sie im Archiv, fällt das auf der Karte und beim Wiederaufbau auf. Ein Lesefehler ändert nichts und hält alles offen; eine beschädigte Datei wird umbenannt aufgehoben und zählt als offene Lücke.

**Wiederherstellen:** `pdh-restore.sh` prüft selbst die Kette der WAL-Dateien. Sicher ist nur, was das Archiv belegt: das Ende der Grundsicherung,
der Beginn einer späteren innerhalb der Kette und die Zeit des Inhalts im gzip-Kopf (letzter Schreibzugriff in `pg_wal`, nicht die Kopierzeit).
Dahinter lehnt es einen Zeitpunkt ab, sobald eine Lücke bekannt, sichtbar oder ihre Liste unlesbar ist. Grenze: Archive älterer Versionen haben
keine Zeit im Kopf, dort liegt die Grenze am Beginn der letzten Grundsicherung in der Kette – eher zu früh als zu spät.

**Von selbst weiter:** Ist das Laufwerk wieder da und sind mindestens 1,5 GB frei, überträgt der Agent den Rest, gibt frei und stößt sofort eine
Grundsicherung an.

**History-Dateien** gelten erst als erledigt, wenn sie wirklich liegen; dafür sind 1 MB vorgehalten. `.backup` und `.partial` lösen nie ein
Anhalten aus, bei Platzmangel entfallen sie.

**Ausschalten ohne Neustart:** `archive_mode` lässt sich nur mit Neustart ändern. Deshalb bleibt es an,
`archive_command` wird `/bin/true`, danach nur `pg_reload_conf()`. Wiedereinschalten braucht dann auch keinen Neustart.
Ausschalten beginnt ebenfalls eine Lücke, Einschalten verlangt die Grundsicherung. Bricht das Umschalten ab, gilt „eingeschaltet“, und der
nächste Takt gleicht die Datenbank an. Umschalten, Auffrischen und Anhalten laufen nie gleichzeitig. Die gemeinsame Sperre ist nie bei einem
Zugriff aufs Netzlaufwerk gehalten: Ausschalten geht auch, wenn es hängt.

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

**Zurück auf eine ältere Version:** Versionen vor 0.82.509 heben ein Anhalten nicht auf. Von Hand deshalb vorher aus- und danach wieder
einschalten. Das automatische Zurücksetzen (Einzelserver und Verbund) nimmt am Ende auch den Agenten zurück. Vorher ersetzt der neue Agent das
Skript durch eines, das nur ablegt und nie anhält, hebt ein bestehendes Anhalten auf und hinterlässt eine offene Lücke als Fehler der
Grundsicherung samt Auftrag für eine neue – beides versteht der alte Agent (`dr_rollback.go`). Kennt der Zielstand das Anhalten, bleibt alles.
Der Vermerk wird nach dem Tausch unter der Sperre des Skripts gelesen, die Lücke gespeichert und erst dann gelöscht; am Ende des Laufs noch
einmal, weil ein Aufruf des bisherigen Skripts schon unterwegs gewesen sein kann. Scheitert der Tausch zweimal oder das Speichern, hält das
Zurücksetzen vor dem ersten Schritt an: Am Einzelserver sind altes Programm und alte Datenbank da schon zurück, PDH läuft damit weiter, nur der
Agent bleibt neu. Im Verbund meldet `pdh-ha` den Fehler wie jedes gescheiterte Zurücksetzen; die Sperre endet spätestens nach ihrer Höchstdauer.
Der alte Stand hat dann wie früher keinen Schutz vor vollem Datenträger.

## Fragen an den Anwender

1. Schwellen so lassen oder auf der Karte einstellbar machen? (gebaut: fest)
2. Bleibt das Laufwerk für immer weg, liegen die schon abgelegten Dateien weiter auf dem Server. Soll es einen Knopf
   „Zwischenspeicher leeren“ mit Bestätigung geben? (gebaut: nur Anzeige, nichts wird gelöscht)
3. Soll das PDH kurz vor 0 Byte den Zwischenspeicher selbst opfern? (gebaut: nein)
