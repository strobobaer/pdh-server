# RFID-Karten einlernen (0.82.306)

Stand 21.12.2026. Neuer Entwurf, ersetzt nichts, wird aus AGENTS.md verlinkt. Wortlaut des Anwenders:
„Wir brauchen noch eine Funktion im benutzermenü zum einlernen seiner rfid Karte - keine doppelten Karten ermöglichen allerdings dürfen auch mehrere Karten aktiv gelernt werden. Sie sind für andere User gesperrt und alle Karten werden mit Benutzernamen in einer unter Personal angezeigten Seite angezeigt ohne Inhalt der Karte nur Name und letzter Login, adminstratoren können löschen.“
Antworten: „USB leser als anfang nur an ausgewählten Terminals, personen dürfen nicht, kennwort bei anmeldung“.

## Verhalten
- Eintrag „Meine Karten“ im Benutzermenü (beide Rahmen), **nur an Terminals, die der Administrator dafür freigegeben hat** (Einstellung je Terminal „Karten anlernen erlaubt“; USB-Leser, der wie eine Tastatur tippt: Karten-ID plus Enter). Anderswo gibt es den Eintrag nicht.
- Anlernen verlangt das **Kennwort der Person** (Bremse wie die Anmeldung). Mehrere Karten je Person sind möglich.
- **Keine doppelten Karten:** Eine Karte gehört genau einer Person (eindeutig über Hash der Karten-ID). Doppelte → „bereits vergeben“, ohne zu sagen, bei wem.
- **Personen dürfen eigene Karten NICHT selbst entfernen** – nur Administratoren (neues Recht, Protokoll).
- Karten-IDs werden nur als Hash gespeichert, nie angezeigt, nie exportiert.

## Seite „Karten“ unter Personal
- Liste: Person, Anzahl Karten, Zeitpunkt der letzten Anmeldung mit Karte – **kein Karteninhalt**. Leserecht neu (`people.cards.view`); Löschen nur `people.cards.delete` (Administratoren, Bereichsadmin Personal).
- Beide Rahmen, Handbuch, CHANGELOG, Fiori/Fluent.

## Technik
- Neue Tabelle `user_cards` (user_id, uid_hash, created_at, last_used_at, enrolled_at_terminal); Migration übernimmt vorhandene `users.rfid_uid` (nichts geht verloren); Kartenanmeldung (auth_card*.go, users.GetByRFID) sucht in der neuen Tabelle, altes Feld bleibt bis zur Folgeversion lesend.
- Anlernen/Löschen als schreibende Wege mit gateRules, Abteilungsregel (`hasPermRec`), Rechte in `hierarchy.go`; Sicherheitsprüfung (Karteninhalt nie im Protokoll).
