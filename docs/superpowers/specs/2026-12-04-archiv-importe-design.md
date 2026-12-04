# Archivfrist bei importierten Vorgängen (0.82.104) – kurzer Entwurf, 04.12.2026

Anlass (Anwender, 04.12.2026): „Es werden alle geschlossen und archiviert obwohl wir 10 Tage sichtbar hinterlegt
haben“ – auf dem Produktivtest-Server archivierte der Nachtlauf vom 03.12. 2654 aus dem Abgleich übernommene Tickets
auf einmal. Reihenfolge und Punkte 1 bis 3 vom Anwender freigegeben („Mach das bitte du für mich“).

## Ursache

`archive.Due` zählt die Frist ab `resolved_at`/`ended_at`. Der Abgleich setzt dort das Datum aus dem Fremdsystem.
Liegt es länger zurück als die Frist, archiviert der nächste Nachtlauf sofort. Danach ist „Auf alle bisherigen
Importe anwenden“ für diese Vorgänge gesperrt (Archiv = schreibgeschützt), eine falsche Zuordnung lässt sich also
nicht mehr berichtigen.

## Befund auf dem Server (04.12.2026, nur lesend ausgezählt)

Quelle 2907 Zeilen; „Ende der Störung“ (FaultEnd) ist genau dann leer, wenn die Meldung offen ist – die Zuordnung
„Beendet am“ ist dort also **richtig**; der Status ist nicht mehr zugeordnet. Offen ist genau **eine**
Meldung (13164); sie ist im PDH ein Stillstand, ihre Verknüpfung sagt „Störmeldung“ und steht auf
„Datensatz im PDH nicht mehr vorhanden“. Fast alle archivierten Importe sind Historie (Ende vor dem Stichtag 26.11.2026,
zurück bis 2024); zu früh archiviert sind rund 27 mit Ende ab dem Stichtag. Der Stillstandsgrund „Stillstand Geplant“ ist
ein Vorgabewert des Profils.

## Lösung

1. **Die Frist zählt ab dem Zeitpunkt, zu dem der Vorgang im PDH erledigt wurde**, wenn dieser später liegt als das
   Abschlussdatum: neue Spalte `closed_seen_at` an den sechs Arten mit Archiv, gesetzt in der Datenbank beim Übergang
   „nicht erledigt → erledigt“ (auch beim Anlegen als erledigt), geleert beim Wiederöffnen. Ändert der Abgleich danach
   nur das Datum, bleibt sie. `Due` nimmt den spätesten von Abschluss, `closed_seen_at` und letztem Zurückholen.
   Auswertungen (Dauer, Abschlussdatum) bleiben beim echten Datum.
2. **Historie bleibt Archiv** (Anwender 04.12.2026: „Die Historie soll in der Anlage immer sichtbar bleiben“ – Reiter „Vorgänge“ der Anlage): Importierte Vorgänge, die vor dem Stichtag des Profils
   (`notify_from`; ohne Stichtag: vor dem Tag der Übernahme) beendet waren, werden weiter nach ihrem echten Enddatum
   archiviert. Beendet heißt: „Beendet am“ ist nach den gemerkten Werten (`seen_values`) gesetzt, unabhängig vom Status
   („Beendet am“ gewinnt); nur ohne gesetztes „Beendet am“ zählt ein abgeschlossener Status. Profil gelöscht: beendet vor
   dem Tag der Übernahme. Verglichen wird das Ende aus dem Fremdsystem, nicht ein im PDH berichtigtes. Die Regel
   steht an **einer** Stelle, in der Datenbankfunktion `pdh_import_history`; Nachtlauf
   und Migration fragen sie. Zum Ändern genügt eine Migration, die die Funktion ersetzt.
3. **Zu früh Archiviertes kommt einmalig zurück:** aus dem Abgleich stammende Vorgänge, die keine Historie sind, nicht
   von einer Person archiviert wurden und deren Erledigung im PDH jünger ist als die eingestellte Frist ihrer Art. Still,
   mit einem Verlaufseintrag; sie stehen dann unter „Erledigt“, geöffnet wird nichts. Frist 0 = nie → alle so archivierten
   Importe außer der Historie. Von Hand Archiviertes bleibt.
4. **„Auf alle bisherigen Importe anwenden“ wirkt auch auf automatisch archivierte Importe:** Die Vorschau zählt sie
   mit. Ändert sich nichts, bleiben sie im Archiv. Ändert sich etwas und bleibt der Vorgang erledigt, ist er danach
   wieder im Archiv, wenn er es vorher war. Wird er dadurch offen, kommt er aus dem Archiv. Es leistet dabei alles wie
   bei nicht archivierten (Entscheidung des Anwenders vom 04.12.2026: alle Importe bleiben und werden richtig
   zugeordnet): Anlage, Kategorie, Zuständigkeit, Priorität, Status, Enddatum, Kommentar-Einordnung und das Umwandeln
   der Art. Einträge von Personen bleiben, bei Widerspruch gilt der PDH-Wert. Was eine Person im PDH abgeschlossen oder
   zurückgeholt hat, wird berichtigt, aber nicht geöffnet. Nur von einer Person ins Archiv Gelegtes bleibt unberührt und
   wird gelistet.
   Wurde „Beendet am“ falsch zugeordnet und berichtigt oder entfernt, öffnet das Anwenden die allein dadurch
   geschlossenen Vorgänge wieder, sofern der Status des Fremdsystems sie nicht schließt. Wird nur die Übersetzung des
   Status berichtigt und bleibt „Beendet am“ zugeordnet, öffnet es nichts.
5. **Namen statt Kennungen:** Kategorie, Stillstands- und Rüstgrund (Wert, fester Wert, Vorgabewert) werden über die
   Zuordnungsliste, sonst über einen im Katalog eindeutigen Namen aufgelöst; sonst entfällt die Angabe mit Hinweis.
   Vorgabewerte werden beim Speichern geprüft; aus Vorlagen und über den KI-Zugang entfallen unbekannte mit Hinweis.
6. **Art der Verknüpfung:** Beim Anbinden werden Datensatz und `ref_type` zusammen gesetzt; ein schon angelegter
   Datensatz wird in allen Arten gesucht. Die Migration stellt falsche Verknüpfungen anhand des Herkunftseintrags richtig
   und lässt sie beim nächsten Lauf neu abgleichen.

Normale Läufe ändern an archivierten Vorgängen weiter nichts. Kein neues Recht, eine Migration (251).
Die zentrale Löschfunktion für Importe eines Fremdsystems ist ein eigenes Paket danach.
