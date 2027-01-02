# Update-Rückweg am Einzelserver: Programm und Datenbank passen immer zusammen

Stand: 02.01.2027 · Entwurf · betrifft nur den Einzelserver (`cmd/update-agent`, Installationsskripte)

## Wozu

Läuft ein Update nach dem Einsetzen nicht, setzt der Update-Agent zurück: altes Programm und Datenbank aus der
Sicherung. Heute kann dabei Altes und Neues gemischt werden:

1. Das PDH lässt sich nicht stoppen: Die Datenbank bleibt neu, das alte Programm kommt trotzdem.
2. Die Sicherung lässt sich nicht einspielen: Das alte Programm ist schon drin, die Datenbank noch neu.
3. Stromausfall zwischen beiden Tauschen: systemd startet das PDH, bevor der Agent fertig ist.

**Ziel:** Das PDH startet nie mit einem Programm und einer Datenbank, die nicht zusammengehören. Ein gesundes PDH
wird dabei nie ausgesperrt.

**Nicht Ziel:** Verbund (`pdh-ha`), Rückweg nach einem erfolgreich abgeschlossenen Update, Schutz vor Eingriffen von
Hand an Datenbank oder Programm.

## Wege

| Weg | Inhalt | Dafür/dagegen |
|---|---|---|
| A | Erst alles vorbereiten, dann kurz tauschen, ohne Sperre | Wenig Code, Rest-Risiko bei Stromausfall in Sekunden |
| **B (gewählt, 02.01.2027)** | Startsperre | Schließt auch das Rest-Risiko |
| C | Nur deutlicher warnen | Mischung bleibt möglich |

B baut hier auf der Reihenfolge von A auf. Dadurch lebt die Sperre nur während des Tauschs.

Der erste Versuch zu B (Zweig `feat/kleinrest`, nie veröffentlicht, rund 1.800 Zeilen) wird **nicht** übernommen.
Seine Sperre enthielt eine Kopie des Auftragsstands und entschied danach. Fehlte, veraltete oder unterschied sich
diese Kopie, wurde falsch gesperrt oder falsch freigegeben.

## Ablauf des Zurücksetzens

1. PDH stoppen. Geht das nicht: **nichts ändern**, die neue Version bleibt, Meldung mit nächstem Schritt. Ende.
2. Sicherung in eine zweite Datenbank (`…_rueckweg`) einspielen. Scheitert das: nichts geändert, neue Version
   wieder starten, Meldung. Ende.
3. Prüfen, ob der Dienst `pdh` die Sperre wirklich beachtet (die wirksamen Bedingungen bei systemd abfragen, nicht
   den Text der Dienstdatei durchsuchen). Fehlt die Zusatzdatei, nachziehen. Wirkt sie nicht: nicht tauschen, neue
   Version starten. Ende.
4. **Sperre setzen** (auf den Datenträger geschrieben, samt Ordner; sonst nicht weiter).
5. Altes Programm einsetzen; das neue bleibt daneben aufgehoben.
6. Datenbanken tauschen (beide Umbenennungen in einer Transaktion), bei Fehlern mehrmals.
   Klappt es nicht: neues Programm zurück.
7. **Freigabeprüfung**, Sperre entfernen, PDH starten.
8. Wie bisher: Quelltext und Hilfsprogramme auf den alten Stand, Funktionsprüfung.

## Die Sperre

Datei `/var/lib/pdh-dr/pdh-startsperre.json`; `pdh.service` hat dafür `AssertPathExists=!…`.

Sie enthält nur die **zwei gültigen Paare**, einmal geschrieben vor dem Tausch und nie geändert:

- altes Programm (Prüfsumme) + zurückgespielte Datenbank (Kennung bei PostgreSQL)
- neues Programm (Prüfsumme) + Datenbank der neuen Version (Kennung)

**Freigabeprüfung** (eine Funktion, der einzige Weg, die Sperre zu entfernen): Prüfsumme von `bin/pdh` und Kennung
der Datenbank unter dem produktiven Namen werden gemessen. Passen sie zu einem der beiden Paare, fällt die Sperre.
Sonst bleibt sie.

Daraus folgt:

- Auftragsdatei weg oder beschädigt: ohne Bedeutung, die Sperre genügt sich selbst.
- Datenbankdienst nicht erreichbar: Sperre bleibt, der Agent versucht es weiter.
- Programm oder Datenbank ist etwas Drittes: Sperre bleibt.
- Sperre taucht nach einem Stromausfall wieder auf, obwohl alles passt: Die Prüfung entfernt sie.
- Sperre unlesbar: bleibt. Meldung mit dem Befehl, sie nach Sichtprüfung von Hand zu entfernen.

Nach einem Neustart prüft der Agent zuerst die Freigabe. Passt kein Paar, setzt er das Zurücksetzen fort, wenn der
Auftrag lesbar ist; sonst versucht er nur, das zur vorhandenen Datenbank passende aufgehobene Programm einzusetzen.
Die Datenbank ändert er ohne lesbaren Auftrag nie.

## Skripte

- `install_update.sh` und `install-update-agent.sh` lehnen bei vorhandener Sperre ab.
- `pdh-restore.sh` und `pdh-ha-join.sh --voll` ersetzen die Datenbank selbst. Sie stoppen zuerst den Agenten
  (geht das nicht: Abbruch, nichts geändert) und entfernen Sperre und Auftrag **erst am Ende**, wenn Datenbank und
  Programm eingerichtet sind. Bricht das Skript ab, bleibt die Sperre; ein neuer Lauf räumt sie ab.
- Im Verbund entsteht keine Sperre.

## Meldungen

Jeder Abbruch nennt: was jetzt läuft (neu oder alt), was unverändert ist, und den nächsten Befehl. Bei stehender
Sperre läuft das PDH nicht, also kann seine Oberfläche nichts anzeigen. Der Weg heraus steht deshalb im Handbuch,
im Protokoll des Update-Agenten und in der Sperrdatei selbst.

## Prüfung

- Tests für die Freigabeprüfung mit allen Kombinationen (Programm alt/neu/anderes × Datenbank alt/neu/andere/nicht
  erreichbar) und für einen Abbruch nach jedem der acht Schritte.
- Skripttests für die Ablehnungen.
- **Wegwerf-VM** (frisches Ubuntu als Einzelserver, danach gelöscht): absichtlich misslungenes Update; PDH nicht
  stoppbar; Platte voll beim Einspielen; Stromausfall zwischen Programm- und Datenbanktausch; Datenbankdienst beim
  Hochfahren nicht verfügbar; Zusatzdatei durch eine spätere überschrieben; Wiederherstellen bei stehender Sperre.

## Dem Bau überlassen

Wortlaut der Meldungen, Aufteilung der Dateien, Form der Kennung (OID der Datenbank oder gleichwertig), Zahl und
Abstand der Wiederholungen.

## Nachtrag nach der Prüfung (02.01.2027)

- `pdh-restore.sh` und `pdh-ha-join.sh --voll` legen vor dem ersten zerstörenden Schritt immer eine Wartungssperre ohne Paare ab. Eine
  Grundsicherung hat dieselbe Datenbank-Kennung wie vorher; ein Paar bewiese dann nichts.
- „Die neue Version bleibt“ wird zuerst gespeichert (`rbKeep`), dann fällt die Sperre. War das PDH vor dem Tausch ohne Sperre, bleibt die
  neue Version ebenfalls.
- Gemessen und freigegeben wird unter der Sperre der Installationsskripte. Der Start danach wird wiederholt, bis das PDH läuft.
- Ob ein Verbund besteht, sagt notfalls die gespeicherte Knotenliste. Nicht feststellbar: keine Freigabe.
- Aufträge eines älteren Agenten mit altem Programm und neuer Datenbank werden unter derselben Sperre zu Ende gebracht.
- **Die Sperre kommt vor das Einspielen** (ersetzt die Reihenfolge der Schritte 2 bis 4): PDH stoppen, zweite Datenbank leer anlegen
  (damit steht ihre Kennung fest), Bedingung prüfen, Sperre mit beiden Paaren setzen, noch einmal stoppen, einspielen, tauschen. Sonst
  könnte jemand das PDH während des langen Einspielens starten, und seine Buchungen verschwänden mit dem Tausch. Scheitert das
  Einspielen, gibt die Messung (neu/neu) frei, und die neue Version startet. Ob der Server inzwischen zu
  einem Verbund gehört, wird vor dem Anlegen und nach dem Einspielen geprüft.
- Strom weg beim Einspielen: Die Sperre bleibt, das Einspielen beginnt mit einer frischen zweiten Datenbank. Deren neue Kennung ersetzt
  die Sperrdatei in einem Zug. Hat jemand von Hand entsperrt, bleibt die neue Version.
- Füllt das Einspielen den Datenträger: Nach der gespeicherten Entscheidung geht zuerst die zweite Datenbank fort, dann fällt die
  Sperre. Lässt sich der ausstehende Start nicht speichern, wird trotzdem freigegeben und gestartet; er ist dann nur im Speicher gemerkt.
  Läuft das PDH, ist der Vermerk sofort erledigt.
- Trägt beim Wiederanlauf eine andere Datenbank den produktiven Namen als in der Sperre steht, wird nichts eingespielt und nichts
  freigegeben.
