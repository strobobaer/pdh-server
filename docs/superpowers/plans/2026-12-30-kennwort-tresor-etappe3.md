# Kennwort-Tresor, Etappe 3: Personen und Abteilungen

Entwurf: `docs/superpowers/specs/2026-12-29-kennwort-tresor-design.md` (bestätigt). Grundlage: Etappe 1 und 2.

## Aufteilung

- **3a (dieses Paket):** Hauptverwalter und Organisation, Einladen nach der Aufklärung, Gruppen je Abteilung, Sperren beim
  Ausscheiden, 90 Tage, Überwachung von Kontowiederherstellung und zweitem Faktor, Seiten „Kennwörter“ und „Tresor
  verwalten“, Widget, Meldungen, Handbuch.
- **3b (danach):** Zugang über Cloudflare (eigener Eingang für den Tunnel, Schalter, Prüfung der Sperre von `/admin` und
  `/api/public` von außen) und die Probe mit Handy-App und Browser-Erweiterung. Der Entwurf verlangt Zugang von außen erst,
  wenn Richtlinien und Personen stehen. Bis dahin weist der Tresor Anfragen über Cloudflare weiter ab.

## Grundsätze

- Das PDH liest aus dem Tresor nur, wer Mitglied ist, welcher Zustand gilt und ob Wiederherstellung und zweiter Faktor
  eingerichtet sind. Es liest nie Einträge, Namen von Sammlungen (verschlüsselt) oder Schlüssel.
- Gehandelt wird nur an Konten, die das PDH eingeladen hat oder die ein Mensch zugeordnet hat (`vault_people.account_id`).
- Im Zweifel melden statt handeln. Ein Lauf misst nach, was er getan hat, und merkt sich nur Gemessenes.
- Sperren geht vor und hängt nicht an Organisation, Richtlinien oder Postfach.
- Nur am aktiven Server; Geheimnisse nur versiegelt in `app_settings` und im Körper der Anfrage an den Agenten.

## Schritte

1. **Migration 660** `vault_people`: Person, Aufklärung, Konto, Einladung, Sperre, Zustand. Zweimal gegen eine frische Datenbank.
2. **Update-Agent** (`vault_people.go`): `POST /v1/vault/people` (Stand, nur lesend aus `pdh_tresor`),
   `/v1/vault/people/invite` (nur Hauptverwalter, solange die Organisation fehlt), `/v1/vault/people/import` (Einladen,
   Zugang geben und nehmen, Gruppen), `/v1/vault/people/account` (sperren, entsperren, Sitzungen beenden, zweiten Faktor
   zurücksetzen, Einladung erneut senden, löschen). Neue Umgebung: Gruppen an, Organisation anlegen nur für Hauptverwalter.
3. **Planung** (`vault_plan.go`): reine Funktion aus Personen, Abteilungen und Stand; Tests zuerst.
4. **Abgleich** (`vault_people.go`): alle 20 Sekunden günstige Prüfung auf Ausgeschiedene, voller Lauf alle 15 Minuten und
   auf Anstoß; Meldungen und Aufgabe beim Ausscheiden.
5. **Oberfläche**: `/kennwoerter`, `/kennwoerter/verwalten`, `/kennwoerter/verwalten/{id}`, Karte „Kennwort-Tresor“
   (Hauptverwalter, Schlüssel der Organisation), Menü, Menüband, Widget, Rechte an jedem Weg.
6. **Handbuch, Übersetzungen, Änderungsprotokoll, AGENTS.**
7. **Probe** gegen Vaultwarden 1.38.0 im eigenen Container, Browserprüfung Fiori/Fluent, hell/dunkel, 390/1366.

## Vorsichtige Festlegungen (der Anwender kann sie ändern)

- Wären auf einmal mehr als fünf und mehr als ein Drittel der Konten zu sperren, hält das PDH an und fragt den
  Tresor-Administrator.
- Entzogenes Recht `vault.use`: nur der Zugang zu den gemeinsamen Kennwörtern endet, das Konto bleibt.
- Im Tresor von Hand entzogene Zugänge gibt das PDH nie von selbst zurück.
- Ein Konto mit bekannter Adresse, das das PDH nicht eingeladen hat, wird nie von selbst übernommen.
- Gelöscht wird nur von Hand (Tresor-Administrator mit Kennwort), nach 90 Tagen erinnert das PDH.
- Das Ereignisprotokoll des Tresors bleibt aus, bis Datenschutz und Betriebsrat geklärt sind.
