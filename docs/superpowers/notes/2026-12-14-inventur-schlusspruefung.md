# Inventur-Nachweis: Befunde der Schlussprüfung (14.12.2026)

Branch `feature/inventur-nachweis`. Jeder Befund wurde am Code geprüft, mit
einem zuerst scheiternden Test nachgestellt, behoben und einzeln committet.
Migration 282 ist unveröffentlicht und wurde ergänzt (wiederholbar, Prüfsumme
in `migrations/checksums.txt` nachgezogen); 282/283 nicht umnummeriert.

## Lagerbuch und Datenbank

| Nr. | Ergebnis | Was gilt jetzt |
|-----|----------|----------------|
| L1 | behoben | Buchungen nehmen die Siegel-Sperre geteilt; das Tagessiegel wartet auf offene Buchungen. Auch das Ur-Siegel sperrt rückdatierte Zeilen. |
| L2 | behoben | Zählzeilen, Zähleinträge und Inventurbuchungen sperren die Inventurzeile (`FOR SHARE`) gegen den Abschluss. |
| L3 | behoben | `created_at` eingefroren; keine neuen Inventur-Anhänge und kein nachgetragenes `sha256` an versiegelten Tagen; `TRUNCATE` abgelehnt, sobald es Inventur-Anhänge gibt. |
| L4 | behoben | Jede Buchung sperrt Teil und Bestand, auch der Verbrauch. |
| L5 | behoben | Ein Storno muss die genaue Gegenbuchung sein, eine Umbuchung nur beidseitig. `ReverseStocktake` prüft die Rechte in der Transaktion. |
| L6 | behoben (Ursache etwas anders) | Neue Unterorte im gesperrten Bereich lehnte schon der Auslöser ab. Offen war: ein wieder eingeblendeter Unterort erlaubte eine zweite Inventur. Die Überschneidung wird jetzt über den ganzen Teilbaum geprüft. |
| L7 | behoben | `bm_issues` ist festgeschrieben (nur einmal Storno bzw. Berichtigung nachtragen), steht mit der neuen Spalte `recorded_at` im Tagessiegel; Verweise `ON DELETE RESTRICT`. |
| L8 | behoben | `consumeTx` sperrt erst Reservierungen und Teile und liest die Mengen danach neu. |
| L9 | behoben | Nummern ab 10000 bleiben vollständig. |
| L10 | behoben | Neue Spalte `transfer_pos`; das Storno paart dieselbe Position. Alte, nicht eindeutige Sammel-Umbuchungen werden mit Meldung abgelehnt. |

## Oberfläche

| Nr. | Ergebnis | Was gilt jetzt |
|-----|----------|----------------|
| W1 | behoben | Bei gleicher Kennung gewinnt der Siegelverlauf dieses Servers. Zeilen, die nur die Sicherung kennt, kommen weiter dazu (nötig für den Wiederaufbau auf neuem Server). |
| W2 | behoben | Rechte beim Inventur-Storno werden in der Buchung geprüft; die Meldung nennt beide Rechte. |
| W3 | behoben | Tage bis `sealed_until` der Sicherung gelten nicht als erklärte Lücke. |
| W4 | behoben | Nach der Sperre zählt `clock_timestamp()`. Nur per Quelltext-Test abgesichert (Mitternacht nicht nachstellbar). |
| W5 | behoben | Inventar zum Stichtag zeigt auch heute ausgeblendete Lagerorte. |
| W6 | behoben | Die jetzige Person steht immer in der Auswahl. |
| W7 | behoben | Die Datenbank legt beim Buchen, Abbrechen und Stornieren Pfade, Teile und Namen im Ereignis ab (`details.snapshot`, mitversiegelt); Dokumente drucken diesen Stand. Offene und alte Inventuren zeigen die heutigen Stammdaten. Der Firmenkopf bleibt der heutige. |
| W8 | behoben | Der Storno-Nachtrag entsteht erst nach dem Protokoll. Nur bei Inventuren von vor der Festschreibung steht weiter „kein Protokoll vorhanden“. |
| W9 | behoben | Das Original gilt erst als gezogen, wenn Schreiben und Flush ohne Fehler waren. Bricht die Verbindung erst danach ab, merkt das der Server nicht. |
| W10 | behoben | Übersicht und CSV rechnen verborgene Teile nicht ein (wie die Summen der Inventurseite). |
| W11 | behoben | Ein langer Zählverlauf läuft auf der nächsten Seite weiter. |
| W12 | trifft nicht zu | Migration 282 kopiert bei alten abgebrochenen Inventuren `booked_by/booked_at` nach `cancelled_by/cancelled_at`, auch beim Zurückspielen alter Sicherungen (Test in `pkg/database/inventur_nachweis_integration_test.go`). „unbekannt“ erscheint nur, wenn auch `booked_*` leer ist. |

## Nachtrag: Stichtagsbestand bei gleichzeitigen Buchungen (behoben)

`pdh_stock_at` ordnet nach `created_at`, und das war der Beginn der Transaktion
(`now()`). Schrieb eine früher begonnene Buchung erst nach einer später
begonnenen, fehlte sie im Stichtagsbestand (Test
`TestStockAtCountsEarlierStartedLaterBooking`: 15 statt 17). Migration 282 setzt
die Vorgabe von `stock_movements.created_at` jetzt auf `clock_timestamp()`. Die
Vorgabe wird erst beim Schreiben ausgewertet, also nach der Sperre des Teils;
die Zeiten folgen damit der Reihenfolge der Bestände. Das gilt für alle
Schreibwege (Buchen, Rückbuchung per Auslöser). Bestandszeilen bleiben
unverändert. Datenbanken, die einen früheren Stand von 282 schon eingespielt
haben (nur Labor, 282 ist nicht veröffentlicht), bekommen die Vorgabe nicht
nachträglich.

## Zusätzlich beobachtet, nicht geändert

- Wird eine Sicherung von vor 282 zurückgespielt, bekommen die
  Betriebsmittelausgaben als `recorded_at` den Zeitpunkt der
  Wiederherstellung; sie werden dann mit diesem Tag versiegelt.
