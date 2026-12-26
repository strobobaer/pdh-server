# Serverauslastung: Messung, Verlauf, Warnungen und Optimierung

Stand 26.12.2026, Basis `main` 0.82.429/430. **Entwurf, bestätigt 26.12.2026** (alle Empfehlungen; Stufe 1 gebaut mit 0.82.438, Stufe 2 mit 0.82.442). Bau nach Generalüberholung Teil 3.

## Ziel

Der Administrator sieht im PDH und in Grafana, wie stark der Server belastet ist, was ihn belastet und wann es eng wird.
Zuerst nur der Rechner, auf dem das PDH läuft (Anwender 26.12.2026). Andere Rechner (SNMP) sind nicht Teil dieses Pakets.

## Was es heute gibt (am Code geprüft)

- `internal/modules/extsync/load.go` liest Last und freien Arbeitsspeicher aus `/proc`, nur um den Abgleich zu bremsen. Nichts
  wird gespeichert.
- Zwischenspeicher (Valkey): `cache.Status()` fragt `INFO` ab (belegter Speicher, Einträge, Version), sichtbar in den
  Server-Einstellungen. Installiert mit fest 64 MB, `allkeys-lru`, Dienstgrenze 128 MB. Einträge leben höchstens 5 Sekunden.
- **Das PDH legt im Zwischenspeicher bisher nichts ab** (nur Test und Leeren). Trefferquote und Belegung sind deshalb praktisch
  null, und eine größere Speichergrenze bringt heute nichts.
- Datenbank: keine Auswertung (`pg_stat_*`, Größe) außer der Spiegelung im Ausfallschutz.
- Nextcloud: nur die Benutzer-Schnittstelle; Verbrauch und Hintergrundaufgaben werden nicht gelesen.
- Der Update-Agent läuft als root und kennt Dienste und Container schon (Protokolle, Zusatzdienste).
- Grafana: mitgelieferte Dashboards lesen nur geprüfte Sichten im Schema `stat` über eine eigene Datenquelle.

## Ansätze

| | Weg | Bewertung |
|---|---|---|
| **A** | Das PDH misst selbst (`/proc`, cgroups, Datenbank) und speichert in PostgreSQL | **Empfohlen.** Kein Zusatzprogramm, gleiche Zahlen im PDH und in Grafana |
| B | Prometheus mit node_exporter | Mehr Werte, aber zwei weitere Dienste, eigene Datenhaltung, eigene Rechte |
| C | Nur Jetzt-Werte ohne Speicherung | Billig, aber kein Verlauf und keine Prognose |

## Aufbau

### Messung

- Jede Minute eine Messung im Hintergrund, Dauer höchstens 2 Sekunden; fällt ein Wert aus, bleibt nur dieser leer.
- **Server:** Prozessor gesamt und Wartezeit auf Festplatten, Last, Arbeitsspeicher (verfügbar statt „frei“), Swap, je Laufwerk
  Füllstand, Lesen/Schreiben, Netzwerk je Schnittstelle, Temperatur falls vorhanden, Laufzeit seit Neustart.
- **Je Dienst:** Prozessor und Arbeitsspeicher aus den cgroups (PDH, PostgreSQL, nginx, Valkey, Tunnel). Container (Grafana, n8n,
  code-server, Gitea) ordnet der Update-Agent den Namen zu; ohne Agent fehlen nur diese Zeilen, mit Hinweis.
- **Datenbank:** Größe gesamt und die zehn größten Tabellen (stündlich), Verbindungen gegen Grenze, Trefferquote des
  Datenbankspeichers, älteste laufende Transaktion, blockierte Abfragen. Langsame Abfragen nur, wenn `pg_stat_statements`
  eingerichtet ist; angezeigt wird die Abfrageform ohne Werte.
- **Zwischenspeicher:** nur wenn aktiviert – belegter Speicher gegen Grenze, Einträge, Treffer, Verdrängungen, Antwortzeit. Solange
  das PDH nichts ablegt, steht das ausdrücklich dabei.
- **Nextcloud:** nur wenn angebunden. Prozessor/Speicher von PHP, Größe des Datenordners (nachts gezählt), freier Platz, Version,
  letzter Lauf der Hintergrundaufgaben, aktive Benutzer – über den Update-Agent bzw. die Schnittstelle „serverinfo“. Läuft
  Nextcloud auf einem anderen Rechner, gibt es nur die Werte der Schnittstelle.

### Speicherung

- Minutenwerte 14 Tage, Stundenwerte (Mittel und Höchstwert) 13 Monate. Alte Werte räumt ein täglicher Lauf auf.
- Je Server mit Kennung. Im Verbund misst jeder Server sich selbst; nur der aktive kann in die Datenbank schreiben, der passive
  meldet seine Werte über die vorhandene Verbindung im Verbund. Ist er nicht erreichbar, steht „keine Werte“ da, nie ein alter Wert.
- Nicht Teil des Änderungsverlaufs.

### Seite „Serverauslastung“ (Verwaltung, neuer Rahmen)

Links die Bereiche Server, Dienste, Datenbank, Zwischenspeicher, Nextcloud, Warnungen; in der Mitte das Detail mit Jetzt-Werten,
Ampel und Verlauf (Stunde, Tag, Woche, Monat, Jahr). Bei Laufwerken und Datenbank eine Schätzung „voll in etwa … Wochen“,
nur bei mindestens 14 Tagen Verlauf und klarem Anstieg.

### Warnungen

| Wert | Gelb | Rot |
|---|---|---|
| Laufwerk voll | 80 % | 90 % |
| Arbeitsspeicher belegt, 10 Minuten | 85 % | 95 % |
| Prozessor, 15 Minuten | 80 % | 95 % |
| Datenbank-Verbindungen | 70 % | 90 % |
| Temperatur, 5 Minuten | 75 °C | 85 °C |

Einstellbar und einzeln abschaltbar. Gemeldet wird bei Rot einmal und wieder bei Entwarnung, an Personen mit dem Recht.

### Kachel „Optimierung“

Zeigt je Wert: jetzt, Vorschlag, Begründung. Jede Änderung wird geprüft, steht im Verlauf und lässt sich zurücksetzen.

- **Zwischenspeicher:** Speichergrenze (16 MB bis höchstens ein Achtel des Arbeitsspeichers; die Dienstgrenze wächst mit) und
  Verhalten bei vollem Speicher. Umsetzung durch den Update-Agent mit kurzem Neustart des Zwischenspeichers. Die Haltezeit
  bleibt fest bei höchstens 5 Sekunden: Sie ist eine Sicherheitsregel, keine Einstellung.
- **Datenbank:** Speicher der Datenbank (`shared_buffers`), erwarteter Systemspeicher (`effective_cache_size`), Speicher je
  Sortierung (`work_mem`). In dieser Stufe **nur Vorschlag mit Befehl zum Kopieren**, weil eine falsche Einstellung den Start der
  Datenbank verhindern kann und ein Neustart alle kurz unterbricht.

### Widget und Grafana

- Widget „Serverauslastung“: vier Ampeln (Prozessor, Speicher, vollstes Laufwerk, Datenbank) mit kleinem Verlauf.
- Mitgeliefertes Dashboard „Serverauslastung“. Es bekommt eine eigene Datenquelle mit einem Datenbankbenutzer, der nur diese Sichten
  lesen darf, und wird im Durchreicher am Recht geprüft (Muster „PDH Personen“). So sieht es niemand über die allgemeine Statistik.

### Rechte

- Neu: `system.load_view` (ansehen) und `system.load_manage` (Grenzen und Optimierung), beide nur überall gültig, anfangs nur
  Administratoren. Administratoren mit Stammabteilung wie bei den Server-Einstellungen.
- Zwischenspeicher ändern verlangt zusätzlich `system.server_config` wie heute.

## Nicht dabei

Andere Rechner, NAS und Switches; automatische Änderungen ohne Bestätigung; Beenden von Prozessen; Auswertung je Person.

## Reihenfolge (je eigene Version)

1. Messung, Speicherung, Seite mit Server, Diensten und Datenbank, Widget, Warnungen
2. Zwischenspeicher, Nextcloud, Kachel „Optimierung“
3. Grafana-Dashboard

## Stand Stufe 2 (0.82.442) – Abweichungen und Grenzen

- Keine Migration: Die Werte liegen in den Verlaufstabellen der Stufe 1, der Verlauf der Änderungen beim Update-Agenten.
- Verlauf zum Zwischenspeicher nur für den Server, auf dem die Seite läuft; jeder Server misst und stellt nur seinen eigenen.
- Den Ordner der Nextcloud sucht der Update-Agent selbst (übliche Orte), ein anderer kommt über `PDH_NEXTCLOUD_DIR` in seine
  Konfiguration. PHP zählt alle php-fpm-Prozesse, die Hintergrundaufgaben (cron) nicht.
- Die Werte vom Rechner und der Schnittstelle gelten nur als dieselbe Nextcloud, wenn „serverinfo“ antwortet. Fällt sie aus,
  werden Ordnergröße und Alter der Hintergrundaufgaben in dieser Zeit nicht in den Verlauf geschrieben.
- Je Anbindung (BASEURL) ein eigener Verlauf; nach einem Wechsel wird der alte nicht mehr gezeigt.
- Die Datenbank-Grenze (MemoryMax) kommt aus dem Dienst, in dem der Serverprozess der PDH-Verbindung nachweislich läuft
  (`cgroup.procs`); sonst (entfernte Datenbank, Container, von Hand gestarteter Server) gibt es keinen Befehl. Ein höheres
  `work_mem` steht in den Befehlen hinter dem Neustart. `work_mem` wird als Worst Case über alle
  Verbindungen gerechnet; bei vielen Verbindungen gibt es deshalb oft nur einen Hinweis.
- Keine neuen Warnungen. Offen: Browserprüfung und Probe an einem echten Linux-Server (Valkey-Neustart, `occ`, „serverinfo“).

## Offene Fragen an den Anwender

1. **Zwischenspeicher:** Die Kachel wirkt erst, wenn das PDH dort etwas ablegt. Vorschlag: mitbauen und danach prüfen, welche
   langsamen, unkritischen Abfragen ihn sinnvoll nutzen – die Messung zeigt dann, wo es sich lohnt.
2. **Datenbank-Werte:** nur Vorschlag mit Befehl (empfohlen) oder auch per Knopf ändern?
3. **Aufbewahrung** 14 Tage Minutenwerte und 13 Monate Stundenwerte: passt das?
