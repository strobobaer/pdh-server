# Plan: SNMP v1, v2c und v3 mit und ohne Anmeldung (0.82.504)

Entscheidung des Anwenders vom 29.12.2026: Auswahlfeld im Zugangsprofil mit fünf Arten, dazu MD5 und DES für alte
v3-Geräte; Unsicheres bekommt einen Warnhinweis. Ergänzt `specs/2026-11-17-it-snmp-design.md`.

## Festlegungen

- Arten (Schlüssel in der Datenbank): `v1`, `v2c`, `v3_noauth`, `v3_auth`, `v3_priv`. Vorgabe und Wert aller vorhandenen
  Profile: `v3_priv`. Eine fehlende Art gilt als `v3_priv`, nie als etwas Unsichereres.
- Die Community ist ein Geheimnis wie die Kennwörter: verschlüsselt (`community_enc`), nie in Ausgabe, Protokoll, Fehlertext.
  1 bis 127 Byte (Grenze von gosnmp v1.47.0), keine Steuerzeichen, kein Leerzeichen am Rand.
- Beim Wechsel der Art werden nicht mehr gebrauchte Angaben und Geheimnisse geleert; fehlt ein jetzt nötiges Geheimnis,
  wird mit Nennung des Felds abgelehnt.
- v1: Durchlauf mit GetNext; lehnt das Gerät eine Sammelfrage mit noSuchName ab, wird jeder Wert einzeln gefragt. 64-Bit-Zähler
  liest das PDH nicht (Geschwindigkeit: ifHighSpeed, sonst ifSpeed, beide 32 Bit). Kleinere Zeilengrenze wegen der Zeit.
- v1/v2c: falsche Community = Schweigen. Zustand „keine Antwort“, der Text nennt die Community als mögliche Ursache. Nach einer
  Änderung der Community zählt das Gerät erst nach der ersten Antwort wieder als überwacht – ein Tippfehler löst keine
  Offline-Meldungen aus.
- Der Socket ist mit der gefragten Adresse verbunden; Antworten anderer Absender verwirft das Betriebssystem.
- gosnmp bringt MD5 und DES mit, das Projekt schaltet den FIPS-Modus von Go nicht ein: zulässig.
- Kein neues Recht (`system.snmp`, `system.snmp_admin`).

## Schritte

1. Paket `internal/integrations/snmp`: Tests mit nachgebautem Agenten auf 127.0.0.1 (alle Arten, falscher Zugang, v1-Sonderfälle,
   fremder Absender), dann Code; Labor-Dienst um die neuen Arten erweitern.
2. Migration 590 (`mode`, `community_enc`), Speichern, Abgleich, Umschlüsseln, Testkopie, Sperrlisten für Geheimnisse.
3. Formular mit Auswahl, Warnhinweisen und `pdh-snmp.js`; Feldnennung bei Ablehnung; Übersetzungen.
4. Handbuch, Entwurf-Nachtrag, Änderungsprotokoll, Version, AGENTS.
5. vet, Tests, Integrationstests, Browserprüfung am eigenen Rechner.
