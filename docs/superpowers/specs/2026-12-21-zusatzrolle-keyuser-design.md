# Zusatzrolle: Keyuser und Administrator mit Stammabteilung (0.82.305)

Stand 21.12.2026, Entscheidungen des Anwenders. Baut auf Paket A (0.82.303, Abteilungsgrenze, Schalter) auf.

## Zusatzauswahl im Benutzerstamm
Neben der normalen Rolle eine zweite Auswahl „Zusatzrolle“: keine | Keyuser | Administrator. Die normale Rolle bleibt unverändert; Rechte beider gelten zusammen.

### Keyuser
- Macht aus der Person den **Bereichsadmin ihrer Abteilung** (samt Unterabteilungen): alle `<bereich>.admin`-Rechte der Bereiche, die der Ernennende bei der Ernennung aus einer Liste wählt (Vorgabe: alle Bereiche der Abteilung). Keine Rechte-Vergabe, keine Systemrechte, kann niemanden ernennen.
- Ernennen und entziehen dürfen **nur der Vorgesetzte der Abteilung** (für seine Abteilung und Unterabteilungen) **oder der Administrator**.
- Außerhalb der Abteilung: gesperrt (normale Abteilungsregel `hasPermRec`).

### Administrator (Zusatzrolle)
- Hat alle Rechte, aber nur mit **Stammabteilung**: Alles außerhalb seiner Abteilung verlangt die **Kennwortabfrage als Popup** (Freigabe 15 Minuten je Abteilung und Sitzung, wie `/abteilung/freigeben`). Statt Weiterleitung öffnet sich ein Popup; nach der Eingabe läuft die Aktion weiter.
- **Die Grenze gilt für ihn immer** – unabhängig vom Schalter `rights.admin_home` (auch bei „aus“ oder „nur melden“). Der Schalter regelt nur die bisherigen Administratoren mit Stammabteilung.
- **Ernennen darf nur der Administrator ohne Stammabteilung** (Vollzugriff überall).

## Entzug
- Zusatzrollen und Rechte entziehen darf **nur ein Administrator ohne Stammabteilung**, alle Rechte **außer seinen eigenen** (nie die eigene Zusatzrolle oder eigene Rechte ändern).
- Zusätzlich entzieht ein Abteilungswechsel der Person die Zusatzrolle automatisch.
- Der Vorgesetzte darf einen Keyuser seiner Abteilung entziehen.

## Protokoll und Sicherheit
- Jede Ernennung/jeder Entzug ins Protokoll; Administratoren werden benachrichtigt.
- Neue Rechte per Migration (`users.extra_role_keyuser`, `users.extra_role_admin`), in `hierarchy.go` eingeordnet, `gateRules`, Handbuch Administration, CHANGELOG `### Sicherheit`.
- Kein Zusatz-Administrator darf Zusatzrollen vergeben; Bearer/Token-Wege bleiben in der Stammabteilung.
- Tests: Ernennung nur durch Berechtigte, kein Selbst-Entzug, Wechsel entzieht, Popup-Freigabe, Grenze auch bei Schalter „aus“.
