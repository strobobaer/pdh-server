# Klänge: Willkommen und Störung (0.82.302)

Stand 20.12.2026, Entscheidung des Anwenders: beides je Benutzer auswählbar, jeweils auch „aus“.

## Einstellungen je Benutzer (Profil)
- **Willkommensklang:** aus | bei jeder Anmeldung | einmal am Tag. Vorgabe: bei jeder Anmeldung.
- **Störungsklang** (bei neuer Störung, solange die Seite offen ist): aus | für alle Störungen, die ich sehen darf | nur Instandhaltung (Störungen, die mir oder meiner Gruppe zugewiesen sind, oder ohne Zuständigen, wenn ich Verteiler für Störungen bin). Vorgabe: aus.
- Browser spielt Klänge erst nach einer Bedienung ab (Autoplay-Sperre); der Willkommensklang startet daher bei der ersten Berührung nach dem Laden der Startseite.

## Klangdateien
- Standardklänge liegen mit; Administratoren laden eigene Dateien (mp3/ogg/wav, höchstens 1 MB) unter Verwaltung → Gestaltung hoch, auch löschbar (zurück zum Standard).
- Keine Wiedergabe auf Terminal und Handscanner.

## Recht
- Hochladen: neues Recht `branding.sounds` (Kategorie wie Gestaltung, Hierarchie: Tätigkeitsrecht zum Lesen der Gestaltung), per Migration den Rollen geben, die Gestaltung ändern dürfen.
- Eigene Einstellung: jeder angemeldete Benutzer für sich (kein Recht nötig).

## Umsetzung
- Neue Migration (Nummer gegen origin/main prüfen), Handbuch, CHANGELOG, Tests, beide Rahmen, Fiori/Fluent.
