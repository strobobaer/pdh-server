# Vorgänge-Board: per Ziehen verschieben, Mehrfachauswahl (0.82.93) – Entwurf

Stand 30.11.2026. Wunsch des Anwenders: „In den Vorgängen möchte ich im Board per Drag and
drop die Meldungen von offen in jeden anderen Status verschieben können. Abfrage von
Mitarbeiter, Material und Texte entfallen. Als Zeit wird ein Standard von 1 h genommen.
Rechte: Manager und Admins dürfen alle verschieben ohne Abfrage, alle anderen nur die ihnen
zugewiesenen bzw. ihrer Verantwortlichkeit entsprechend mit Abfrage von Material, Zeit,
Mitwirkenden und Textzwang. Für Admins und Manager soll es auch eine Mehrfachauswahl mittels
Checkbox links geben.“

## Entscheidungen des Anwenders (30.11.2026)

1. **1 h bei jedem Verschieben** ohne Abfrage, auf die verschiebende Person. Läuft auf dem
   Vorgang schon ihre Uhr, wird sie gestoppt statt zusätzlich 1 h zu buchen.
2. **Neues Recht** `work.board_move` „Vorgänge auf dem Board ohne Abfrage verschieben (auch
   mehrere)“ für die Rollen Admin und Manager, je Abteilung (`hasPermRec` am Vorgang).
3. **Eigene Vorgänge** = zugewiesen, verantwortlich, über die eigene Gruppe zugewiesen, bei
   Aufgaben auch als Mitwirkender (wie die Markierung „Meine“ im Board). Selbst angelegt
   allein zählt nicht.
4. **Abfrage für alle anderen:** Text immer Pflicht; Zeit Pflicht, wenn auf dem Vorgang noch
   keine gebucht ist; Material (oder „kein Material“) nur beim Verschieben nach „Erledigt“;
   Mitwirkende werden abgefragt, sind aber freiwillig – wie im Fertigstellen-Assistenten.

## Bedienung

- Jede Karte einer offenen Spalte lässt sich in jede andere Spalte ziehen, auch in
  „Erledigt“ (Maus und Touch; Touch mit kurzem Halten, damit Wischen weiter scrollt).
- **Mit Recht:** Loslassen verschiebt sofort; die Statusleiste meldet „Nach … verschoben“.
  Kein „Rückgängig“ (ein Abschluss bucht Material und Zeit).
- **Ohne Recht, eigener Vorgang:** Loslassen öffnet den Fertigstellen-Assistenten mit dem
  Ziel-Status (Material nur bei „Erledigt“, Zeit, Mitwirkende, Text). Abbrechen legt die Karte
  zurück.
- **Ohne Recht, fremder Vorgang:** Die Karte lässt sich nicht ziehen (Hinweis im Tooltip).
- **Mehrfachauswahl (nur mit Recht):** Kästchen links auf jeder Karte; Leiste „N ausgewählt“
  mit „Verschieben nach …“ und „Auswahl aufheben“. Ziehen einer ausgewählten Karte verschiebt
  alle ausgewählten. Das Ergebnis je Karte (z. B. „Alarm-Ticket braucht eine Ursache“) wird
  gesammelt gemeldet.
- Rüstzeiten und anstehende Wartungen bleiben unverschiebbar.

## Server

- `POST /work/{kind}/{id}/move` (`status`) und `POST /work/{kind}/move` (`ids`, `status`),
  `kind` = ticket, fault, task, maintenance. Gate-Regel; der Handler prüft je Vorgang erneut
  (Abteilungssicht, noch offen, Recht oder eigener Vorgang).
- Verschieben **ohne Abfrage** (Recht): offene Spalte → bedingtes Status-Update über die
  Dienste (Historie, Verknüpfungen); nach „Erledigt“ → Maßnahme „Auf dem Board nach Erledigt
  verschoben“ (zählt nicht als Ursache), Abschluss über `Resolve(noPartsNeeded)` bzw.
  `CompleteTaskValidated` (Reservierungen werden verbraucht, nie `QuickResolve`), 1 h Zeit.
  Pflichtprüfungen bleiben: Alarm-Ticket ohne Ursache und Wartung mit offener
  Pflicht-Checkliste werden abgelehnt und gemeldet.
- Verschieben **mit Abfrage**: Der Fertigstellen-Assistent bekommt ein Ziel `target`;
  `CompletionWeb` setzt nach Zeit, Mitwirkenden und Text den Ziel-Status (offene Spalte) oder
  schließt ab („Erledigt“, wie heute).
- Wettlauf: bedingtes Update (`WHERE status = alter Status`), sonst „Inzwischen geändert“.
- Spiegel und Wartungssperre wie alle Schreibwege; Doppel-Absende-Sperre.

## Rechte und Version

Migration 238: Recht `work.board_move` (Kategorie „Vorgänge“), an Admin und Manager. Version
0.82.93. Handbuch (Vorgänge, Administration), Änderungsprotokoll.
