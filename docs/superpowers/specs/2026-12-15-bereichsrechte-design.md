# Entwurf: Bereiche der Seitenleiste je Recht ausblenden (0.82.184)

Stand 15.12.2026. Vom Anwender freigegeben: „Passt so, nur ausblenden“.

## Ziel

Für jeden Bereich der linken Seitenleiste gibt es ein Recht, mit dem man den
Bereich für eine Rolle oder eine Person ausblenden kann.

## Verworfene und gewählte Wege

| Weg | Inhalt | Ergebnis |
|---|---|---|
| Ein Recht je Bereich, nur Ausblenden | Das Recht steuert allein, was in Leiste und Menü angezeigt wird. | **Gewählt** |
| Auch sperren | Ohne das Recht wären zusätzlich Seiten, Schnittstelle, Suche, Terminal und App gesperrt. | Verworfen: zweite Sperrschicht neben den Fachrechten, Gefahr, dass jemand beim Update ausgesperrt wird, und kein Auftrag dafür. |

## Regeln

- Rechte `bereich.vorgaenge`, `bereich.anlagen`, `bereich.material`,
  `bereich.messmittel`, `bereich.labor`, `bereich.planung`, `bereich.wissen`,
  `bereich.daten`, `bereich.verwaltung`, `bereich.dienste`, Gruppe
  „Bereiche (nur Anzeige)“. **Start** hat kein Recht und ist immer sichtbar.
- Migration 315 gibt alle zehn Rechte allen vorhandenen Rollen. Ausnahme:
  `bildschirmschoner` (technische Rolle ohne Anmeldung und ohne Menü, hat
  grundsätzlich keine Rechte).
- Neue Rollen bekommen die Bereichsrechte, die die anlegende Person selbst
  vergeben darf.
- Sichtbar ist ein Bereich, wenn die Rolle oder ein Einzelrecht der Person ihn
  gibt; ein Recht nur in einer Abteilung zählt für die Anzeige. Ein
  Einzelverbot blendet aus.
- Ohne das Recht fehlen: Eintrag der linken Leiste samt Unterseiten und
  Favoriten (neue Oberfläche, auch am Handy) und die passenden Einträge im
  klassischen Menü. Mit allen Rechten sieht alles aus wie vorher.
- Ein Eintrag, der in mehreren Bereichen steht, bleibt über einen sichtbaren
  Bereich erreichbar. Maßgeblich ist die Menüzuordnung der Firma.
- Ohne Anmeldung ändert sich nichts.

## Ausblenden ist kein Sperren

Seiten, Schnittstelle, Verweise, Datensatztreffer in Strg+K, Terminal und App
bleiben unverändert allein durch ihre bisherigen Rechte geschützt
(`TestAreaRightsOnlyHide`).

## Angebote, die auf Seiten führen

- Strg+K und Favoriten bieten Menüpunkte ausgeblendeter Bereiche nicht an; die
  Suche in den Einstellungsseiten entfällt, wenn „Verwaltung“ ausgeblendet ist.
- Schnellstart bietet Seitenziele ausgeblendeter Bereiche nicht an.
  „Neu“-Aktionen bleiben, sie hängen an ihren eigenen Rechten.
- Wird eine Seite eines ausgeblendeten Bereichs über einen Link geöffnet, steht
  im Menüband nur das Band der Seite, ohne die Bänder des Bereichs.

## Für neue Bereiche

Ein neuer Bereich in `navAreaDefs` braucht sein Recht per Migration
(`TestAreaPermKeys` hält Liste und Bereiche zusammen).
