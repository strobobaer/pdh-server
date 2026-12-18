# Sicherheitspaket 4 – Ledger (0.82.254, lokal)

- Paket 2 (Leitstand-Rechte, ab 0.82.253) wertet die drei Schlüssel `security.board_pick_without_card`, `security.board_public`, `security.board_public_outside` aus. Paket 4 speichert sie nur (dreiwertig: nicht festgelegt = Eintrag fehlt, on, off); fehlt der Eintrag, bleibt das bisherige Verhalten.
- W1: frame-ancestors steht im Modus „melden“ nur im Report-Only-Header; erzwungen erst im Modus „Durchsetzen“. nginx-Konflikt (`scripts/harden-pdh-frame-embedding.sh`) im Handbuch genannt.
- W3: CSP-Sammelweg sammelt im Speicher, schreibt alle 60 s gebündelt (eine Anweisung), räumt dabei > 30 Tage; Grenzen 30/min je Absender (IPv6 je /64), 600/min gesamt.
- K1 secCfg fragt ohne Sperre ab (Wiederholung nach 2 s bei Fehler). K2 /n8n und /pgadmin ohne Größengrenze. K3 HSTS ab Werk aus. K5 SQL zum Abschalten der CSRF-Prüfung im Handbuch.
- Offen/hingenommen (K9, K10): Sitzungs-Cookie-Zeile auf der Seite ist nur Hinweis (Paket 1); `object-src 'self'` statt 'none' (PDF-Vorschau); `hostTermOriginStrict`/`sshMayWrite` bleiben strenger; Integrationstests mit Labor-DB nicht gelaufen.
