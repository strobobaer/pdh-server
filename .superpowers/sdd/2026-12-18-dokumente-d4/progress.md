# D4 Gemeinsames Auslöser-Modul (0.82.246, Migration 400)

Entscheidungen (konservativ, wo der Entwurf offen ließ):
- Tabellen werden umbenannt (protocol_* -> doc_*), nicht kopiert. Alte Regeln (Aktion `send`) laufen unverändert.
- Neue Aktion `deliver` mit Zielen (JSON) nur an Triggern (Ereignis protocol_released). Zeitpläne erzeugen nur Entwürfe, haben keine Ziele, aber Zeitfenster.
- `report_deliveries`: je Bericht, Regel und Ziel genau eine Zeile. `sending` und `unclear` werden nie wiederholt; `sending` älter als 30 min wird `unclear`. Wiederholung nur bei `error` (15 min, 1 h, 6 h, 24 h, dann Schluss).
- Druck: jeder Fehler gilt als `unclear` (nie wiederholt); höchstens 200 je Regel, nur fester Netzwerkdrucker, Recht `forms.print`.
- Verliert die Regelbesitzerin ein Recht, wird das Ziel `skipped` mit Grund (kein Wiederholen).
- Mail an externe Adressen aus Triggern nur mit `forms.release`.
- Netzlaufwerk-Pfad nur aus festen Platzhaltern, kein `..`, kein absoluter Pfad, `.pdf` Pflicht.
- Zeitfenster: von/bis und Wochentage, geprüft gegen Ereigniszeit bzw. Lauf.

Korrekturrunde nach unabhängiger Prüfung (W1–W5, K2, K5, K8):
- W1: "Versand gescheitert: …" (Mailserver nicht erreichbar) ist bei Zustellungen ein Fehler mit Wiederholung
  (`protoSendFailedPrefix`), nicht "skipped". Echte Ablehnungen (Recht fehlt) bleiben "skipped", Unklar nie wiederholt.
- W2: `doc_events.retry_at`: ein Ereignis, das auf eine Wiederholung wartet, wird erst zum nächsten fälligen Versuch
  wieder aufgegriffen (sonst nach 1 Minute); wartende zählen nicht zu den 100 je Lauf.
- W3: `last_error` wird nur bei neuem Fehler gesetzt; ein Lauf, der etwas versucht hat, leert ihn nur, wenn kein Ziel der
  Regel mehr im Fehler/unklar/abgelehnt ist; reines Warten ändert nichts. Die Regelliste zeigt "Zustellungen: n Fehler,
  n unklar, n abgelehnt" aus `report_deliveries`.
- W4: Netzlaufwerk nur mit "Import & Export" und nicht schreibgeschützt (wie Efficio) – beim Speichern, in der Auswahlliste und
  zur Laufzeit. Begründung der engeren Wahl: Das Flag ist die ausdrückliche Freigabe des Administrators für automatische
  Dateiausgabe; zusätzlich darf ein neues Laufwerk nur festlegen, wer `system.manage_roles` hat (wie bei Lab-Plänen); ein schon
  eingetragenes Laufwerk bleibt für andere unverändert.
- W5: Anhang-Ziel nur für Wartungsprotokolle (Speichern lehnt andere Arten und "alle Arten" ab); ist `infra_attachment_id`
  gesetzt, gilt das Ziel als erfüllt ohne zweite Kopie.
- K2: `target_key` = Art + Hash (SHA-256, 16 Byte) der Angaben. K5: totes `var _ = json.Marshal` entfernt. K8: Kürzel der
  Wochentage nach Runen. K1/K4/K6/K3: aus der Meldung des Koordinators nicht zuzuordnen; nicht bearbeitet.
- Tests: Mail (Erfolg, Fehler+Wiederholung, last_error, Zähler), Rechte zur Laufzeit, Netzlaufwerk lokal (Erfolg, nie
  überschreiben, Freigabe entzogen), Stau mit 150 wartenden Ereignissen, Migration 400 erneut mit alter send-Regel.

Nicht gebaut (offen für den Anwender):
- Übersicht `/documents/rules/{kind}` (bestehende Seiten /protocols/zeitplan|trigger bedienen Art "protocol").
- Knopf "Erneut senden" für `unclear`; Anzeige der Zustellungen im Berichts-Reiter.
- Test-Hinweis: Skripttests in cmd/pdh-ha laufen nur in Git Bash.

## Nachprüfung (f31d0f47): zweite Korrekturrunde

- W5 Anhang: Wartungsprotokoll mit Auftrag gilt als abgelegt, sobald die freigegebene Kopie an der Anlage liegt (`attachments.created_at >= protocols.released_at`); sonst wartet das Ziel (2 Minuten nach der Freigabe, Ereignis bleibt offen), danach Fehler mit Wiederholung. Ohne Auftrag: unter `protoAttachMu` neu lesen, genau eine Kopie ablegen, in `protocols.infra_attachment_id` vermerken. Ohne Auftrag ersetzt eine neuere Fassung die Kopie nicht (`protoAttach` kehrt ohne Auftrag früh zurück).
- Klein 2 (Entwurfskopie zählt nicht), Klein 3 (`retry_at` nur aus Zustellungen noch aktiver Regeln; Speichern einer Regel setzt offene Wartezeiten zurück), Klein 5 (Datenbankfehler bei der Laufwerkssuche = Fehler mit Wiederholung, `docDrive`), Klein 8 (Pfadmuster am Laufwerk und Entfernen nur mit „Rollen verwalten“), Klein 9 (nicht mehr freigegebenes Laufwerk bleibt sichtbar, Speichern verweigert mit Hinweis).
- Klein 6: keine neue Migration (401 ist vergeben). Betrifft nur Labor-Datenbanken, die einen älteren Stand von 400 ohne `doc_events.retry_at` eingespielt haben: Zeile 400 aus `schema_migrations` löschen und neu anlegen (kein Produktionsserver hat 400).
- Punkte 4, 7, 10, 11 und K3 der Prüfnummerierung sind der Teilpaketleitung im Wortlaut nicht bekannt und daher nicht bearbeitet; bitte nennen.
- Nicht automatisch getestet: Datenbankfehler in `loadDrives`/`docDrive` (schwer zu erzeugen).
