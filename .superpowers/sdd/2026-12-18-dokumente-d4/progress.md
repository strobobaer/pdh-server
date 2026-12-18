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

Nicht gebaut (offen für den Anwender):
- Übersicht `/documents/rules/{kind}` (bestehende Seiten /protocols/zeitplan|trigger bedienen Art "protocol").
- Knopf "Erneut senden" für `unclear`; Anzeige der Zustellungen im Berichts-Reiter.
- Test-Hinweis: Skripttests in cmd/pdh-ha laufen nur in Git Bash.
