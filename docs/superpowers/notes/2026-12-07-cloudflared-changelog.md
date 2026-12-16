## [x.y.z] – JJJJ-MM-TT

### Neu
- In den Server-Einstellungen zeigt der Reiter „Cloudflare-Tunnel“ die Karte „cloudflared auf diesem Server“: installierte und laufende Version, neueste Version bei GitHub mit Datum, Art der Installation, Stand des Tunnels und letzter Lauf.
- „Jetzt aktualisieren“ spielt eine neue cloudflared-Version ein, nach einer Rückfrage wegen der kurzen Unterbrechung des Tunnels; das PDH prüft danach Dienst und Verbindungen.
- Klappt ein Update nicht, stellt das PDH die vorige Version selbst wieder her und merkt sich die gescheiterte Version samt Grund und Protokoll.
- „Zurück zu …“ setzt cloudflared auf die vorige Version zurück; „Tunnel neu starten“ übernimmt eine schon installierte neuere Version, die der Tunnel noch nicht nutzt.
- Ist der Tunnel gestört, steht eine Warnung in der Statusleiste, bis er wieder läuft; die Karte nennt den passenden Befehl für die Konsole.
- Das Update läuft weiter, wenn die Verbindung zum PDH oder der Update-Agent kurz abbricht; die Karte zeigt nach dem Neuladen den laufenden Schritt.

### Sicherheit
- Das PDH spielt eine cloudflared-Datei nur ein, wenn sie von GitHub (`cloudflare/cloudflared`) stammt, GitHub mindestens eine Prüfsumme dazu nennt und alle genannten stimmen.
- Prüfen, Aktualisieren, Zurücksetzen und Neustarten verlangt das Recht „Cloudflare verwalten (DNS, Proxy, Tunnel)“ überall und den Zugang zu den Server-Einstellungen.
- Der Tunnel-Token steht nie im Protokoll.
