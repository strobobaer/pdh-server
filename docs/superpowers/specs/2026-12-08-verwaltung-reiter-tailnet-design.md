# Verwaltung: drei Reiter, Benutzerbaum, Tailnet-Seite – Entwurf

Stand 08.12.2026, main 0.82.121. Ergänzt den bestätigten Plan
`docs/superpowers/plans/2026-12-05-baum-detail-paket3b-benutzer-rollen.md` (Paket 3b) und den
Entwurf `docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md`.

## Wunsch des Anwenders (08.12.2026, wörtlich)

„Was auch noch muss unter Verwaltung ist nun der Baum links wunderbar, sollte dann die
Verlinkungen im oberen Rahmen nicht wegfallen, und für den Benutzerverwaltung, Rollen und rechte,
usw ein eigener Baum erstellt werden dann währen es etliche Rahmenhandlung weniger. Unter Netzwerk
muss noch die tailnet Seite eingebaut werden“

Antworten auf die Rückfragen (08.12.2026):
- Reiter oben: „Drei Reiter, allerdings soll das Band Einstellungen so bleiben“.
- Tailnet-Seite: „Bündeln, Datennetz bleibt“.
- Zustand von Tailscale auslesen: „Ja, nur lesen“.

## Bestand (Bestandsaufnahme 08.12.2026)

- Der Bereich Verwaltung hat im neuen Rahmen 24 Reiter (`navAreaDefs["verwaltung"]`,
  `nav_areas.go`). 18 davon stehen als `nav:`-Blatt im Einstellbaum, dazu Core- und
  Server-Einstellungen als Sammelseiten. Nur Benutzer, Abteilungen & Gruppen, Organigramm und
  Rollen & Rechte haben keinen Baum.
- Tailnet liegt an drei Stellen: Datennetz (`/datanet`, Bereich Daten, Daten-Clients),
  Schalter „Karten nur über das Tailnet“ auf der Seite Netzwerk (`/admin/network/card-mode`),
  Tailnet-Namen der Server aus Term 3 (Core-Einstellungen › Anlagenterminal, noch nicht auf main).

## Teil A – Paket 3b mit drei Reitern (eine Korrekturversion)

1. **Paket 3b wie geplant** (Aufgaben 15–21 des Plans): Personenbaum (Abteilungen mit Personen,
   feste Blätter Abteilungen & Gruppen, Organigramm, „Ohne Abteilung“), Kurzansicht einer Person,
   Menüband mit grauen Tasten samt Grund, Rollenbaum (Rangstufen → Rollen, Rechte der Rolle in
   der Mitte), Handy erst Baum, dann Seite. Klassischer Rahmen Byte für Byte gleich.
2. **Drei Reiter im Bereich Verwaltung** (neue Aufgabe 22):
   - **Systemeinstellungen** → `/core/settings`, aktiv auf jeder Seite des Einstellbaums.
   - **Benutzer & Abteilungen** → `/users`, aktiv auf Benutzerliste, Person, Abteilungen &
     Gruppen, Organigramm.
   - **Rollen & Rechte** → `/admin/roles`.
   - Ein Reiter erscheint nur, wenn die Person mindestens ein Blatt seines Baums sehen darf.
   - Das **Band „Einstellungen“** (Core-Einstellungen, Server-Einstellungen) **bleibt unverändert**.
   - Die Gruppe „Oberfläche“ unter Ansicht (Gestaltung, Seitenaufbau) entfällt – beide stehen im
     Einstellbaum.
   - Die übrigen 18 Verwaltungsseiten bleiben Mitglied des Bereichs (Zuordnung der Bereichsleiste,
     Favoriten, Strg+K, Schnellstart, Firmenvorgabe der Bereiche), erscheinen aber nicht mehr als
     eigener Reiter. Die Funktionen der offenen Seite stehen unter dem aktiven Reiter.
   - *Festlegung (Claude):* Der erste Reiter heißt „Systemeinstellungen“, damit er sich vom
     gleichnamigen Band „Einstellungen“ unterscheidet.
   - *Festlegung (Claude):* Die Schnellstart-Vorgabe der Verwaltung bleibt, sie ist eine Auswahl
     des Anwenders und kein doppelter Verweis.
   - Klassischer Rahmen unverändert.

## Teil B – Seite „Tailnet“ (eigene Korrekturversion, nach dem Merge von Term 3)

- Neue Seite `/admin/network/tailnet`, Blatt „Tailnet“ in „Netzwerk & Fernzugang“ direkt nach
  „Netzwerk“; im klassischen Rahmen über einen Verweis auf der Seite Netzwerk erreichbar.
- Inhalt, gebündelt:
  1. **Dieser Server im Tailnet** – nur lesend vom Server selbst ausgelesen (`tailscale status
     --json`, `tailscale serve status --json`, Zeitgrenze wenige Sekunden): Name im Tailnet,
     angemeldet ja/nein, Tailnet-Adressen, „tailscale serve“ für https aktiv ja/nein. Ist
     Tailscale nicht installiert oder nicht lesbar, steht dort ein Hinweis. Das PDH ändert und
     meldet an Tailscale nichts an.
  2. **Tailnet-Namen der Server** (aus Term 3, zieht aus Core-Einstellungen › Anlagenterminal
     hierher; dort bleibt ein Verweis): ein Feld je Server, der ausgelesene Name als Vorschlag
     („übernehmen“), **der Eintrag von Hand gewinnt**.
  3. **Anmeldung mit Karte** – der Schalter „Karten nur über das Tailnet“ zieht von der Seite
     Netzwerk hierher (dort ein Verweis).
  4. **Terminals** – gekoppelte Geräte mit ihrem Weg (LAN/Tailnet) und dem Hinweis aus Term 3
     („seit über 3 Tagen nur Firmennetz“).
  5. **Datennetz** – Verweis auf die Seite Datennetz (bleibt im Bereich Daten).
- Rechte: kein neues Recht. Ansehen mit `system.network` (wie Netzwerk); jede Änderung behält
  das Recht ihres heutigen Ortes (Kartenschalter wie heute, Tailnet-Namen wie in Term 3).
- *Festlegung (Claude):* Live ausgelesen wird nur der Server, der die Seite ausliefert; der
  andere Server des Verbunds erscheint mit seinem eingetragenen Namen und, falls pdh-ha ihn
  meldet, seinem Zustand, sonst „nicht von hier lesbar“.
- Handbuch: Kapitel „Tailnet“ (Netzwerk und Datennetz verweisen darauf), Skizze.

## Reihenfolge

1. Teil A sofort (Branch `feature/baum-detail-benutzer`, ab main 0.82.121).
2. Term 3 abschließen und mergen.
3. Teil B danach auf main.
