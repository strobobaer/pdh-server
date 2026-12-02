# Baum und Detail – Paket 2 „Material“ (Entwurf, 02.12.2026)

Teil des Umbaus „Baum und Detail“ (Entwurf
`docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md`, Abschnitte 3.1 und
6.1). Bestand: `docs/superpowers/notes/2026-12-02-material-bestandsaufnahme.md`.
Entscheidungen des Anwenders vom 02.12.2026: **Lagerorte bekommen eine Abteilung**
(vererbt, Teile gelten dort, wo sie liegen), **Umbuchen und Inventur als eigene
Seiten**, Ansichtslücke im Lager sofort geschlossen (erledigt mit 0.82.99).
Wie Paket 1: nur im neuen Rahmen, der klassische Rahmen bleibt unverändert.

## 1. Seiten im neuen Rahmen

| Seite | Baum links | Mitte |
|---|---|---|
| **Ersatzteile** (`/inventory`) | Lagerortbaum (Lagerort › Regal › Fach › Platz); Blätter = Ersatzteile mit Bestand an diesem Ort; ein Teil an zwei Orten steht an beiden; unten „Ohne Lagerort“ | Liste der Teile des gewählten Knotens samt Unterknoten (Spalten wählbar, Drucken, Export). Klick klappt die **Kurzansicht** auf (wie 0.82.99): Bestand je Ort, Mindestbestand, reserviert, Lieferant, letzte Bewegungen. Doppelklick bzw. „Öffnen“: Ersatzteil-Seite |
| **Ersatzteil** (`/inventory/{id}`) | derselbe Baum, das Teil markiert | Detailseite ohne eigene Überschrift, Reiter im Menüband und als Auswahl |
| **Lager** (`/storage`) | derselbe Baum, nur Lagerorte | Lagerort-Detail (Bestand, Bewegungen, Felder …); Lagerorte anlegen, umbenennen, verschieben (Ziehen wie heute) und löschen im Menüband |
| **Lagerbewegungen** (`/inventory/movements`) | derselbe Baum | Bewegungen des gewählten Orts samt Unterorten |
| **Material buchen**, **Umbuchen**, **Inventur** | – (Aktion-Seiten) | Formular |

Ein Baumknoten öffnet die Liste dieses Orts, ein Blatt klappt das Teil in der Liste auf –
genau wie bei den Vorgängen. Baum, Kurzansicht und Menüband nutzen denselben Baustein wie
Paket 1 (verallgemeinert, nicht kopiert).

## 2. Menüband

| Gruppe | Tasten |
|---|---|
| Neu | Ersatzteil, Lagerort |
| Buchen | Material buchen, **Umbuchen** (neu), **Inventur** (neu), Etikett drucken |
| Ersatzteil | Öffnen, Bearbeiten, Buchen für dieses Teil, Bestellvorschlag, Sperren/Ausblenden; Reiter (Übersicht, Stammdaten, Feldsätze, Lager & Bewegungen, Einkauf, Kanban, Verwendung, Dokumente, Historie) |
| Lagerort | Bearbeiten, Unterort anlegen, Verschieben, Etiketten, Löschen (nur ohne Bestand) |
| Ansichten | Ersatzteile, Lager, Lagerbewegungen, Bestellvorschlag |
| Liste | Exportieren, Drucken, Spalten |

Jede Taste ist da; ohne Recht oder ohne Auswahl grau mit Grund (wie Paket 1).

## 3. Abteilung der Lagerorte

- Migration: `storage_nodes.department_id` (leer = keine eigene) und eine Sicht
  `storage_department`, die – wie `infrastructure_department` – die nächste gesetzte
  Abteilung von oben erbt.
- **Abteilungen eines Teils** = Abteilungen der Orte, an denen es Bestand oder
  Reservierungen hat, **und** wie bisher die Abteilung seiner Anlage. Hat es keine (keine
  Anlage, nur Orte ohne Abteilung), sieht es jeder mit einem Lager-Recht – so wie heute.
- **Sicht:** Ersatzteilliste, Baum, Kurzansicht, Ersatzteil-Seite, Lagerbewegungen,
  Strg+K und Etiketten zeigen nur Teile und Orte, für die man ein Lager-Recht in einer
  ihrer Abteilungen hat. Orte fremder Abteilungen erscheinen im Baum nicht.
- **Rechte am Datensatz** mit `hasPermRec`: Teil bearbeiten (`inventory.edit`) in einer
  Abteilung des Teils; Buchen (`inventory.book`) in der Abteilung des **Orts**, an dem
  gebucht wird; Lagerort bearbeiten/löschen in der Abteilung des Orts; endgültig löschen
  weiter nur `inventory.admin`.
- **Zuordnen:** im Lagerort-Formular „Abteilung“; nur Abteilungen, in denen man selbst
  `inventory.edit` hat. Bestehende Lagerorte bleiben ohne Abteilung (also wie heute
  sichtbar), bis jemand sie zuordnet – kein Update sperrt jemanden aus.

## 4. Umbuchen (neu, Aktion-Seite)

`/inventory/transfer`: von Ort → nach Ort, mehrere Teile auf einmal (Scan oder Suche, je
Zeile Menge und verfügbarer Bestand), alles in einer Buchung (`inventory.BookBatch`, Art
`transfer`, gleiche Sperren und Einmal-Kennung wie Material buchen). Recht:
`inventory.book` in der Abteilung beider Orte. Am Terminal mit dem Schalter „Material
buchen“ (Recht der Rolle Terminal).

## 5. Inventur (neu, Aktion-Seite)

`/inventory/stocktake`: Lagerort wählen (mit Unterorten) → Liste der Teile mit
Soll-Bestand, Ist eintragen (Scan springt auf die Zeile), Differenzen farbig, **Buchen**
übernimmt die Differenzen als Korrekturbuchungen; Zwischenstand bleibt gespeichert, eine
zweite Person kann weiterzählen. Grundlage sind die vorhandenen Inventur-Wege
(`/api/v1/inventory/stocktake*`, Inventursperre aus 0.82.97). Das Fenster in der
Ersatzteilliste entfällt im neuen Rahmen (klassisch bleibt es). Recht wie heute
`inventory.book` (Vorschlag), Buchen der Differenzen zusätzlich `inventory.correct`.

## 6. Versionen und Pakete (Vorschlag)

- **0.82.100** Baum und Kurzansicht für Ersatzteile, Lager, Lagerbewegungen, Menüband
  „Lager“, Abteilung der Lagerorte (Migration 241).
- **0.82.101** Umbuchen und Inventur als eigene Seiten.

## 7. Entscheidungen des Anwenders (02.12.2026)

Alle vier Vorschläge bestätigt:

1. **Abteilungen eines Teils** = Orte mit Bestand oder Reservierung **und** die Anlage des
   Teils; ohne beides für jeden mit Lager-Recht.
2. **Zwei Seiten** mit demselben Lagerortbaum: Ersatzteile (Teile, Kurzansicht) und Lager
   (Orte pflegen).
3. **Inventur:** zählen mit `inventory.book`, Differenzen buchen zusätzlich mit
   `inventory.correct`.
4. **Zwei Versionen:** 0.82.100 Baum, Kurzansicht, Menüband und Abteilung der Lagerorte;
   0.82.101 Umbuchen und Inventur.
