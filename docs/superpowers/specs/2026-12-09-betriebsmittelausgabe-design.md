# Betriebsmittelausgabe (0.82.136) – Entwurf

Vom Anwender am 09.12.2026 bestätigt („Betriebsmittelausgabe passt“). Freigabe der Terminal-Bestellung: „beides“ (Schalter je Terminal-Lager); Ausgabe: „beides“ (Abgang mit Kosten, dazu Rückgabe für Rücknahme-Artikel).

## Wunsch (wörtlich)
„Ebenso benötigen wir eine Betriebsmittelausgabe, ein eigenes Dashboard welches auf einen Lagerort wirkt dort soll dir einfaches zu und Abgang buchen möglich sein Betriebsmittel wie Handschuhe, Schürzen, Spachteln... auszugeben an Mitarbeiter Auswahl des Mitarbeiters via Namen Suchfunktion oder RFID Karte, Eingabe des Verwendungsortes via kostenstelle oder Infrapicker das soll auch eine zusätzliche terminalfunktion sein. Dort soll es möglich sein an einen Terminal "betriebsmittel Lager" auszuwählen und eine Bestellung an dennzuständigen Anlagen Verantwortlichen zu senden ebenso wird ein umbuchungsauftrag angelegt welchen dann im Lager als Reservierung zur Buchung verwendet werden kann/muss ein kleines Lager in der Terminal Abteilung wird angelegt. Mit maximalbestand und minimalbestand zur automatischen Vorbestellung und Reservierung. Der Betriebsmittel Ausgabe verantwortliche sieht auch die beständer der Terminals und unterlagerorte bzw. Anlagen“

## Bestand, auf dem aufgebaut wird
Bestände je Lagerort (`spare_part_stock`), Buchungskern `inventory.BookBatch` (Transaktion, Sperren, Einmal-Kennung, Inventursperre), Material buchen auch am Terminal mit Karte (`material_book.go`, Schalter `fn_material`, `systemBookOK`), Umbuchen (`/inventory/transfer`, `transfer_id`), Reservierungen (sofort vom Lagerplatz abgebucht, Migration 090), Kanban, Bestellvorschlag, Anlagenverantwortliche (`infrastructure_responsible`), Kostenstellen (`cost-center-picker`), Abteilungen der Lagerorte (`storage_department`).

## Lösung
```
Betriebsmittelausgabe · Zentrallager Halle 1        [Lagerort ▾]
[Mitarbeiter: Name suchen | RFID-Karte]  [Verwendungsort: Kostenstelle | Anlage]
 Artikel scannen/suchen   Menge   → Ausgeben | Zurücknehmen | Zugang | Abgang
──────────────────────────────────────────────────────────────
Offene Umbuchungsaufträge (3)       Terminal-Lager (Stand gegen Min/Max)
 T-Linie2: 20 Paar Handschuhe ▸ buchen   Linie 2 ●  Presse 4 ●  Lackierung ●
```

### Teil 1 – Ausgabestelle
- Lagerort als **Ausgabestelle** markieren (`storage_nodes.issue_point`). Seite `/bm` bzw. `/bm/{lagerort}` (Dashboard der Ausgabestelle) im Bereich Material, Menüband.
- Artikel = Teile des Materialstamms; Haken **„Rücknahme“** am Teil (`spare_parts.returnable`).
- **Ausgabe an Mitarbeiter**: Person per Namenssuche oder RFID-Karte, Verwendungsort Kostenstelle **oder** Anlage (Picker), Menge → Abgang über den Buchungskern; Bewegung trägt Person, Kostenstelle/Anlage; Kosten = Menge × Teilepreis.
- **Rückgabe** nur bei Rücknahme-Artikeln, höchstens die offene Menge der Person; Übersicht „hat noch“ je Person.
- **Zugang/Abgang** ohne Person über die vorhandene Buchung.
- **Auswertung** Verbrauch je Person/Kostenstelle/Anlage/Artikel im Zeitraum mit Kosten, CSV (Baustein Liste).

### Teil 2 – Terminal-Lager und Terminalfunktion
- **Terminal-Lager**: Lagerort in der Abteilung des Terminals, dem Terminal zugeordnet (`terminal_settings`), Mindest- und Höchstbestand je Artikel und Lagerort (neue Tabelle `storage_part_levels(part_id, storage_node_id, min_qty, max_qty)`), Bezugs-Ausgabestelle (Zentrallager), Schalter **„Freigabe nötig“**.
- Terminalfunktion **„Betriebsmittel-Lager“** (Schalter `fn_bm` wie die übrigen Terminalfunktionen): Ausgabe aus dem Terminal-Lager mit Karte oder Name und Verwendungsort; Rückgabe; **Bestellung** von Artikeln beim Zentrallager.

### Teil 3 – Bestellung, Freigabe, Min/Max, Übersicht
- **Bestellung** erzeugt einen **Umbuchungsauftrag** (Zentrallager → Terminal-Lager, Positionen). „Freigabe nötig“ aus: Reservierung im Zentrallager sofort, Nachricht an den Anlagenverantwortlichen der Terminal-Anlage, der stornieren kann. An: Auftrag wartet auf „Freigeben“ (Recht `bm.approve` bzw. Anlagenverantwortlicher), erst dann Reservierung.
- Im Zentrallager: Liste offener Aufträge, „Buchen“ führt die Umbuchung über die Reservierung aus (vorhandener Umbuchungskern, genau einmal).
- **Min/Max-Automatik**: fällt Bestand + offene Aufträge eines Terminal-Lagers unter den Mindestbestand, entsteht ein Auftrag bis zum Höchstbestand (gleiche Freigaberegel; nie zwei offene Automatik-Aufträge je Artikel und Lager). Unterschreitet das Zentrallager seinen Mindestbestand, greift der vorhandene Bestellvorschlag.
- **Übersicht** für den Ausgabeverantwortlichen: Bestände aller Terminal-Lager, Unterlagerorte und Lagerorte an Anlagen, farbig gegen Min/Max.

## Rechte (Migration 270, Kategorie „Betriebsmittelausgabe“, mit Abteilungsebene)
`bm.issue` (ausgeben/zurücknehmen/Zu- und Abgang an Ausgabestellen) an Rollen mit `inventory.book` (auch Terminal); `bm.order` (bestellen) an Rollen mit `inventory.view` und Terminal; `bm.approve` (freigeben/stornieren) an Rollen mit `inventory.edit`; `bm.admin` (Ausgabestellen, Terminal-Lager, Min/Max, endgültig löschen) an Rollen mit `inventory.admin`. Niemand wird ausgesperrt.

## Reihenfolge
Teil 1, dann 2, dann 3 – vor dem 12.12. realistisch Teil 1 und 2.
