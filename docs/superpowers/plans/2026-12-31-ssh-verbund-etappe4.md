# Bauplan: SSH im Verbund, Etappe 4 – Zugang über Cloudflare freigeben

Entwurf: `docs/superpowers/specs/2026-12-28-ssh-verbund-design.md`, Abschnitt 8 Nr. 4. Version 0.82.533, keine Migration.
**Abweichung vom Entwurf:** Die Probe von Etappe 3 am Testverbund und am echten Cloudflare-Konto fehlt. Der Anwender will
trotzdem jetzt gebaut haben (31.12.2026). Deshalb strengere Regeln beim Öffnen, und Karte und Handbuch sagen es offen.

## Festlegungen

- Der Schalter `sshClusterOpen` entfällt. Ab Werk ist der Zugang zu; geöffnet wird nur von Hand.
- **Jedes** Öffnen im Verbund braucht Kennwort und einen eigenen Haken („noch nicht erprobt“), auch bei bekannten Adressen.
- Höchstens 24 Stunden: Auswahl, Freischalten und jeder Lauf prüfen es (auch eine zu lange gespeicherte Frist schließt).
- Vor dem Öffnen muss feststehen (`sshClusterBlock`), sonst bleibt zu:
  dieser Server sicher aktiv und für diese Amtszeit nachgesehen; kein Update im Verbund; der andere Server erreichbar, passiv, mit
  gleicher Version, gleichem Datenschlüssel (sonst könnte er den Cloudflare-Zugang nicht lesen und nicht schließen) und gleichem
  Tunnel-Token; der Tunnel läuft hier und wird von pdh-ha gesteuert.
- Bei Cloudflare muss genau **ein** Rechner am Tunnel hängen, und zwar nachweislich dieser (`sshConnectors`). Zählen genügt nicht: Startet
  der eigene Dienst gerade erst, kann ein fremder Rechner mit demselben Token der einzige sein. Verglichen wird die Kennung:
  - cloudflared nennt sie auf `/ready` seines Kennzahlen-Anschlusses als `connectorId` (`metrics/readiness.go`, `cmd/cloudflared/tunnel/cmd.go`)
    und meldet sich mit derselben bei Cloudflare an (`client/config.go`, `ClientID: c.ConnectorID[:]`); neu bei jedem Start.
    Quelle: https://github.com/cloudflare/cloudflared, gelesen 31.12.2026.
  - Die Schnittstelle `GET /accounts/{account_id}/cfd_tunnel/{tunnel_id}/connections` liefert sie als `client_id` („UUID of the Cloudflare
    Tunnel connector“). Quelle: https://developers.cloudflare.com/api/, gelesen 31.12.2026.
  - Der Agent fragt nur Anschlüsse, die dem Hauptprozess des Dienstes `cloudflared` gehören. Nicht ermittelbar = zu. Nach der
    Antwort prüft er Prozess und Anschluss noch einmal.
  - Die API-Beschreibung kennzeichnet `client_id` und `conns` als optional; eine Zusage, dass ein gesunder Eintrag sie immer trägt, gibt
    es nicht. Fehlt sie, gilt der Eintrag als unklar, auch neben einem passenden: Der Zugang bleibt zu.
- Der im PDH gespeicherte Tunnel-Token muss der sein, mit dem pdh-ha den Tunnel betreibt (Prüfsumme).
- Selbst angelegte Access-Anwendungen gehen im Verbund nicht: Ohne Datenbankstand ließe sich ihr Ziel nicht als eigenes belegen; es bliebe
  ohne Frist stehen, über einen DNS-Platzhalter auch ohne eigenen DNS-Eintrag erreichbar.
- Die zusätzliche Prüfung in cloudflared (Team-Name und AUD) ist im Verbund Pflicht: Sie schützt in der Lücke nach einem Ausfall
  und belegt beim Nachsehen, dass das Ziel vom PDH stammt.
- Bei offenem Zugang schließt der Lauf zusätzlich, wenn der andere Server sich auch als aktiv meldet oder ein fremder oder
  mehrere Rechner am Tunnel hängen (sofort). Unklares duldet er drei Läufe im Minutentakt. Ein ausgefallener Partner allein schließt nicht.
- Steht bei Cloudflare ein Zugang des PDH, den die Datenbank nicht (mehr) als offen kennt, schließt ihn der Lauf auch ohne
  Rollentausch (z. B. nach dem Zurückspielen einer Sicherung) – sonst gälte dort keine Frist.
- Hintergrundläufe schließen weiter nur.

## Schritte (Tests zuerst)

1. Cloudflare-Client: Anzahl der Rechner am Tunnel; Attrappe dazu.
2. Regeln zum Öffnen, Kennwort, Haken, Schlussprüfung.
3. Lauf: Frist, zweiter Aktiver, zweiter Rechner, unbekannter Zugang.
4. Karte: Formular im Verbund, Gründe, „Endet bei jedem Rollentausch, spätestens um …“, Hinweis „nicht erprobt“.
5. Handbuch, Übersetzungen, Änderungsprotokoll, Version, AGENTS.

## Bleibt offen

Probe am Testverbund und am echten Cloudflare-Konto: öffnen, geplanter Tausch, aktiven Server hart ausschalten, zurücktauschen.
