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
- Bei Cloudflare muss genau **ein** Rechner am Tunnel hängen (`TunnelConnectors`), sonst könnte ein Name beim anderen landen.
- Die zusätzliche Prüfung in cloudflared (Team-Name und AUD) ist im Verbund Pflicht: Sie schützt in der Lücke nach einem Ausfall
  und belegt beim Nachsehen, dass das Ziel vom PDH stammt.
- Bei offenem Zugang schließt der Lauf zusätzlich, wenn der andere Server sich auch als aktiv meldet oder zweimal
  nacheinander mehrere Rechner am Tunnel hängen. Ein ausgefallener Partner allein schließt nicht.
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
