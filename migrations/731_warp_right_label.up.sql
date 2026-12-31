-- Das Recht „Cloudflare-Geräte“ gilt auch für den Zugang der Terminals (warp_term.go). Nur die Beschreibung ändert sich. Wiederholbar.
UPDATE permissions SET label = 'Cloudflare-Geräte: Zugang für Handys, PCs und Terminals schalten, Personen und Terminals zulassen'
 WHERE key = 'system.warp' AND label = 'Cloudflare-Geräte: Zugang für Handys und PCs schalten, Personen zulassen';
