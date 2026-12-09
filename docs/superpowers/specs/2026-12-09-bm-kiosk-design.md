# Betriebsmittelausgabe im Kiosk-Stil (0.82.140)

Stand: 09.12.2026. Baut auf 0.82.136 (`/bm`, `internal/web/bm.go`,
`internal/modules/inventory/bm_issue.go`) auf. Migration **274** (272
Lesebereich, 273 Labor vergeben).

## Wunsch des Anwenders (09.12.2026, wörtlich)

„Betriebsmittelausgabe mehr im mc Donalds Design
Kachelansicht, erste Seite was will ich tun Ausgabe, Rückgabe, Reservierung,
Nächstevseite was hichfrequentiertes oben mit Suche
Nächstes User und buchen“

Gemeint ist der Stil eines Selbstbedienungs-Bestellterminals: große Kacheln,
wenige Schritte, Warenkorb, fertig. Es wird **kein** fremdes Markenbild
übernommen (keine fremden Farben, Logos oder Namen) – Farben und Formen kommen
aus der Gestaltungsgrundlage des PDH (`tokens.css`, `--accent`).

## Ablauf (drei Schritte, Fortschritt oben „1 Was – 2 Artikel – 3 Person & Buchen“)

1. **„Was möchtest du tun?“** – drei große Kacheln: **Ausgabe**, **Rückgabe**,
   **Reservierung**. Darunter klein (nur mit Recht): Bestand, Auswertung,
   Einrichtung (die bisherigen Reiter aus 0.82.136). Ausgabestelle oben wählbar,
   gemerkt je Gerät.
2. **Artikel** – Kacheln je Artikel (Bild des Teils, sonst Symbol; Name;
   Bestand; Preis nur mit Recht). **Häufig genutzte oben** (Anzahl der
   Ausgaben an dieser Ausgabestelle in den letzten 90 Tagen), darüber ein großes
   **Suchfeld** (Name, Nummer, Scan). Antippen legt 1 in den **Korb**; im Korb
   „–/+“ und Menge. Korb unten (Handy) bzw. rechts (breit) mit Anzahl und
   „Weiter“. Nicht vorrätige Artikel ausgegraut mit „nicht vorrätig“.
3. **Person & Buchen** – Karte vorhalten oder Name suchen (wie bisher, Karte nie
   in der Adresse); Kostenstelle oder Anlage (vorbelegt mit der letzten Wahl
   dieser Person); Zusammenfassung; großer Knopf **„Buchen“**. Danach
   Bestätigungsseite mit großem Haken und Liste; nach 8 Sekunden (oder
   „Fertig“) zurück zu Schritt 1, Korb leer.

**Rückgabe:** Reihenfolge Person → Kacheln der Teile, die diese Person noch hat
(„Wer hat noch was“ aus 0.82.136) → Menge → Buchen.

**Reservierung (neu):** wie Ausgabe, aber in Schritt 3 zusätzlich
„Abholung am“ (Datum, Vorgabe morgen). Die Menge wird am Lagerplatz
reserviert (nicht abgebucht). Bei der nächsten Ausgabe an diese Person
erscheinen ihre Reservierungen oben im Korb vorbelegt; „Abholen“ bucht sie als
Ausgabe. Offene Reservierungen sieht die Ausgabestelle in einer Liste;
Stornieren durch die Person selbst oder mit `bm.approve`. Nicht abgeholte
Reservierungen verfallen nach einstellbaren Tagen (Vorgabe 7) und geben die
Menge frei. Tabelle `bm_reservations` (Migration 274, UUIDv7), die Menge zählt
im verfügbaren Bestand mit (wie `spare_part_reservations`).

## Bedienung

Für Finger gebaut: Ziele mindestens 64 px hoch, große Schrift, kein Hover
nötig, Wischen nicht nötig. Zurück-Knopf in jedem Schritt; Abbrechen leert den
Korb nach Rückfrage. Am Anlagenterminal (Funktion „Betriebsmittel-Lager“) läuft
derselbe Ablauf, beschränkt auf das eigene Lager wie in 0.82.136, mit
Kartensitzung. Barrierefrei: Kacheln sind Knöpfe mit Text, Fokusreihenfolge,
Esc = zurück.

## Rechte

Unverändert aus 0.82.136: Ausgabe/Rückgabe `bm.issue`; **Reservierung
`bm.order`**; Stornieren fremder Reservierungen `bm.approve`; Einrichtung
`bm.admin`. Kein neues Recht.

## Nicht enthalten

Bestellung mit Freigabe und Min/Max-Automatik (Teil 3 aus 0.82.136), Bezahlen.

## Mitpflegen

Handbuch-Kapitel Betriebsmittelausgabe mit neuer Skizze, CHANGELOG 0.82.140,
AGENTS-Punkt, Übersetzungen en/ro/tr/mk, beide Rahmen, Fiori/Fluent,
hell/dunkel, 320–1366 px und Terminal (1280×800 hoch und quer).
