# Archivfrist bei importierten Vorgängen (0.82.104) – kurzer Entwurf, 04.12.2026

Anlass (Anwender, 04.12.2026): „Es werden alle geschlossen und archiviert obwohl wir 10 Tage sichtbar hinterlegt
haben“ – auf dem Produktivtest-Server archivierte der Nachtlauf vom 03.12. 2654 aus dem Abgleich übernommene Tickets
auf einmal. Reihenfolge und Punkte 1 bis 3 vom Anwender freigegeben („Mach das bitte du für mich“).

## Ursache

`archive.Due` zählt die Frist ab `resolved_at`/`ended_at`. Der Abgleich setzt dort das Datum aus dem Fremdsystem.
Liegt es länger zurück als die Frist, archiviert der nächste Nachtlauf sofort. Danach ist „Auf alle bisherigen
Importe anwenden“ für diese Vorgänge gesperrt (Archiv = schreibgeschützt), eine falsche Zuordnung lässt sich also
nicht mehr berichtigen.

## Lösung

1. **Die Frist zählt ab dem Zeitpunkt, zu dem der Vorgang im PDH erledigt wurde**, wenn dieser später liegt als das
   Abschlussdatum: neue Spalte `closed_seen_at` an den sechs Arten mit Archiv, gesetzt in der Datenbank beim Übergang
   „nicht erledigt → erledigt“ (auch beim Anlegen als erledigt), geleert beim Wiederöffnen. Ändert der Abgleich danach
   nur das Datum, bleibt sie. `Due` nimmt den spätesten von Abschluss, `closed_seen_at` und letztem Zurückholen.
   Auswertungen (Dauer, Abschlussdatum) bleiben beim echten Datum.
2. **Zu früh Archiviertes kommt einmalig zurück:** aus dem Abgleich stammende Vorgänge, die nicht von einer Person
   archiviert wurden und deren Erledigung im PDH jünger ist als die eingestellte Frist ihrer Art. Still, mit einem
   Verlaufseintrag. Frist 0 = nie → alle so archivierten Importe kommen zurück. Von Hand Archiviertes bleibt.
3. **„Auf alle bisherigen Importe anwenden“ wirkt auch auf automatisch archivierte Importe:** Die Vorschau zählt sie
   mit. Ändert sich nichts, bleiben sie im Archiv. Ändert sich etwas und bleibt der Vorgang erledigt, ist er danach
   wieder im Archiv, wenn er es vorher war. Wird er dadurch offen, kommt er aus dem Archiv. Von einer Person
   Archiviertes und im PDH von einer Person Abgeschlossenes bleibt unberührt und wird wie bisher gelistet.
   Wurde „Beendet am“ falsch zugeordnet und berichtigt oder entfernt, öffnet das Anwenden die allein dadurch
   geschlossenen Vorgänge wieder, sofern der Status des Fremdsystems sie nicht schließt.

Normale Läufe ändern an archivierten Vorgängen weiter nichts. Kein neues Recht, eine Migration (251).
Die zentrale Löschfunktion für Importe eines Fremdsystems ist ein eigenes Paket danach.
