package web

// Dienste und Programme mit eigenen Bedingungen für die Seite „Impressum & Lizenzen“ (imprint.go).
//
// Hier steht nur, was auf der verlinkten Seite des Herstellers gelesen wurde – keine Einschätzungen. Wer einen Eintrag
// ändert, liest die Seite neu und setzt imprintServiceDate erst, wenn alle Einträge geprüft sind.

const imprintServiceDate = "02.01.2027"

// Kennzeichen eines Dienstes.
const (
	svcFree  = "frei"      // freie Software, im Betrieb ohne Lizenzgebühr
	svcLimit = "grenze"    // kostenlos bis zu einer Grenze (Größe, Anzahl), darüber bezahlt
	svcTerms = "bedingung" // im Betrieb nutzbar, aber mit Grenzen oder nach Verbrauch bezahlt
	svcPaid  = "bezahlt"   // für den Betrieb ist ein bezahlter Tarif nötig
)

type imprintLink struct{ Label, URL string }

type imprintService struct {
	Name, Use, Kind, Note string
	Links                 []imprintLink
}

func (s imprintService) Badge() string {
	switch s.Kind {
	case svcPaid:
		return "b-red"
	case svcTerms, svcLimit:
		return "b-amber"
	}
	return "b-green"
}

func (s imprintService) KindLabel() string {
	switch s.Kind {
	case svcPaid:
		return "Bezahlter Tarif nötig"
	case svcLimit:
		return "Kostenlos bis zur Grenze"
	case svcTerms:
		return "Bedingungen beachten"
	}
	return "Frei nutzbar"
}

var imprintServices = []imprintService{
	{"Tailscale", "Fernzugang und Terminals", svcPaid,
		"Der kostenlose Tarif „Personal“ ist laut Hersteller nur für nicht gewerbliche Nutzung. Im Betrieb ist ein bezahlter Tarif nötig. Das Programm selbst ist freie Software (BSD-3-Clause).",
		[]imprintLink{{"Tarife", "https://tailscale.com/pricing"}}},
	{"Claude: Abo Free, Pro, Max, Ultra", "claude.ai und Claude Code mit einem Einzelabo, auch als KI-Zugang zum PDH", svcPaid,
		"Für diese Abos gelten die Verbraucherbedingungen. Die gelesene Fassung (gültig ab 08.10.2025) schließt gewerbliche und geschäftliche Zwecke aus. Für den Betrieb gibt es Team, Enterprise und die API; dort gelten die Geschäftsbedingungen.",
		[]imprintLink{{"Verbraucherbedingungen", "https://www.anthropic.com/legal/consumer-terms"}, {"Welche Bedingungen gelten", "https://code.claude.com/docs/en/legal-and-compliance"}}},
	{"Claude-API", "Copilot und Datenblattsuche mit eigenem Schlüssel", svcTerms,
		"Kein kostenloser Tarif: abgerechnet wird nach Verbrauch, Guthaben gibt es ab 5 US-Dollar.",
		[]imprintLink{{"Preise", "https://platform.claude.com/docs/en/about-claude/pricing"}}},
	{"Docker Desktop", "nur, wenn der Zeuge oder ein Testsystem auf einem Arbeitsplatz-PC läuft", svcLimit,
		"Kostenlos für kleine Firmen mit weniger als 250 Beschäftigten und zugleich weniger als 10 Millionen US-Dollar Jahresumsatz. Darüber und für Behörden ist ein bezahltes Abo nötig. Die Docker Engine unter Linux ist freie Software (Apache-2.0).",
		[]imprintLink{{"Lizenzregel", "https://docs.docker.com/subscription/desktop-license/"}}},
	{"Cloudflare Zero Trust", "Tunnel, Anmeldung davor, Geräte-App", svcLimit,
		"Der kostenlose Tarif reicht bis 50 Benutzer. Darüber nennt der Hersteller 7 US-Dollar je Benutzer und Monat.",
		[]imprintLink{{"Tarife", "https://www.cloudflare.com/plans/zero-trust-services/"}}},
	{"Cloudflare für die Domain", "DNS und Zugang von außen", svcTerms,
		"Den kostenlosen Tarif beschreibt der Hersteller für persönliche und Hobby-Projekte, die nicht geschäftskritisch sind. Für Firmen bietet er bezahlte Tarife an.",
		[]imprintLink{{"Tarife", "https://www.cloudflare.com/plans/"}}},
	{"n8n", "Automatisierung, getrennt installiert", svcTerms,
		"Keine freie Software, sondern „Sustainable Use License“: erlaubt für eigene interne Geschäftszwecke. Weitergeben nur kostenlos und nicht kommerziell. Dateien mit „.ee.“ im Namen fallen nicht unter diese Lizenz; Firmenfunktionen brauchen eine Enterprise-Lizenz.",
		[]imprintLink{{"Lizenz", "https://github.com/n8n-io/n8n/blob/master/LICENSE.md"}, {"Fragen zur Lizenz", "https://docs.n8n.io/n8n-community-license/community-license/license-faq"}}},
	{"DeepL-API", "Live-Übersetzung", svcTerms,
		"Mit dem kostenlosen Zugang dürfen keine personenbezogenen Daten übersetzt werden, und DeepL darf die Inhalte dauerhaft speichern. Auch mit bezahltem Zugang dürfen personenbezogene Daten nur mit Einwilligung der betroffenen Person oder einer anderen Rechtsgrundlage übersetzt werden; dafür gilt DeepLs Vertrag zur Auftragsverarbeitung als Teil des Vertrags.",
		[]imprintLink{{"Bedingungen (3.3.2, 8.1.5, 8.3.11)", "https://www.deepl.com/en/pro-license"}, {"Vertrag zur Auftragsverarbeitung", "https://deepl.safebase.us/item/data-processing-agreement"}}},
	{"Llama 3.2", "Vorgabe für den Copilot im eigenen Haus (Ollama)", svcTerms,
		"Eigene Lizenz des Herstellers, kostenlos. Eine gesonderte Erlaubnis braucht erst, wer mehr als 700 Millionen Benutzer im Monat hat. Wer das Modell weitergibt, muss die Lizenz beilegen und „Built with Llama“ nennen. Das vorgegebene Modell „llama3.2“ verarbeitet nur Text. Für die Bild-Modelle (Vision) von Llama 3.2 gibt der Hersteller Firmen mit Hauptsitz in der EU und dort wohnenden Personen keine Lizenz.",
		[]imprintLink{{"Lizenz", "https://github.com/meta-llama/llama-models/blob/main/models/llama3_2/LICENSE"}, {"Nutzungsregeln (letzter Absatz)", "https://github.com/meta-llama/llama-models/blob/main/models/llama3_2/USE_POLICY.md"}, {"Modelle", "https://ollama.com/library/llama3.2"}}},
	{"Microsoft 365", "Mailversand und Anmeldung", svcPaid,
		"Kostenpflichtiger Vertrag des Betriebs mit Microsoft: Wer Exchange Online nutzt, braucht dort einen Abo-Plan. Der Mailversand über Microsoft Graph steht nicht auf der Liste der gesondert berechneten Schnittstellen.",
		[]imprintLink{{"Exchange Online", "https://learn.microsoft.com/en-us/office365/servicedescriptions/exchange-online-service-description/exchange-online-service-description"}, {"Berechnete Schnittstellen", "https://learn.microsoft.com/en-us/graph/metered-api-list"}}},
	{"Telegram", "Nachrichten und Meldungen über einen Bot", svcTerms,
		"Bots senden bis 30 Nachrichten je Sekunde kostenlos. Für den Bot gelten Telegrams Bedingungen für Entwickler: Er braucht eine Datenschutzerklärung, sonst gilt Telegrams Standardtext. Nutzer aus der EU müssen für ein Telegram-Konto mindestens 18 Jahre alt sein.",
		[]imprintLink{{"Bedingungen für Bots (4, 6.2.5)", "https://telegram.org/tos/bot-developers"}, {"Nutzungsbedingungen", "https://telegram.org/tos/de"}}},
	{"DuckDuckGo", "Suche nach Bildern und Datenblättern zu Teilen", svcTerms,
		"Es gelten die Nutzungsbedingungen und Nutzungsregeln des Anbieters. Die Regeln untersagen unter anderem, Teile des Dienstes in einem anderen Dienst einzubetten oder ähnlich anzuzeigen und den Dienst weiterzuverkaufen. Gefundene Inhalte gehören Dritten.",
		[]imprintLink{{"Nutzungsbedingungen", "https://duckduckgo.com/terms"}, {"Nutzungsregeln", "https://duckduckgo.com/acceptable-use"}}},
	{"Openverse", "Ersatz für die Bildersuche zu Teilen", svcTerms,
		"Wer ein Bild nutzt, prüft dessen Lizenz selbst und nennt den Urheber, wenn die Lizenz es verlangt. Anwendungen müssen deutlich angeben, dass sie Openverse nutzen und nicht von Openverse geprüft sind. Gebühren für gewerbliche Nutzung behält sich der Anbieter vor.",
		[]imprintLink{{"Nutzungsbedingungen (2 bis 5)", "https://docs.openverse.org/terms_of_service.html"}}},
	{"ESPHome", "Firmware der ESPPDH-Geräte", svcFree,
		"Python-Teil MIT, C++-Teil GPLv3. Wer Geräte mit dieser Firmware weitergibt, muss die GPLv3 einhalten.",
		[]imprintLink{{"Lizenz", "https://github.com/esphome/esphome/blob/dev/LICENSE"}}},
	{"Grafana", "Auswertungen", svcFree, "AGPL-3.0, getrennt installiert.",
		[]imprintLink{{"Lizenz", "https://github.com/grafana/grafana/blob/main/LICENSE"}}},
	{"Nextcloud", "Dateien und Kalender", svcFree, "AGPL-3.0, getrennt installiert. Für eigene gewerbliche Angebote mit dem Namen gelten die Markenregeln.",
		[]imprintLink{{"Lizenz", "https://github.com/nextcloud/server/blob/master/COPYING"}, {"Markenregeln", "https://nextcloud.com/trademarks/"}}},
	{"Vaultwarden", "Kennwort-Tresor", svcFree, "AGPL-3.0, unverändert vom Hersteller geholt. Gehört nicht zu Bitwarden Inc.",
		[]imprintLink{{"Lizenz", "https://github.com/dani-garcia/vaultwarden/blob/main/LICENSE.txt"}}},
	{"PostgreSQL", "Datenbank", svcFree, "PostgreSQL License.",
		[]imprintLink{{"Lizenz", "https://www.postgresql.org/about/licence/"}}},
	{"nginx", "Webserver", svcFree, "BSD-2-Clause.",
		[]imprintLink{{"Lizenz", "https://github.com/nginx/nginx/blob/master/LICENSE"}}},
	{"Valkey", "Zwischenspeicher", svcFree, "BSD-3-Clause.",
		[]imprintLink{{"Lizenz", "https://github.com/valkey-io/valkey/blob/unstable/COPYING"}}},
	{"Ollama", "Copilot im eigenen Haus", svcFree, "MIT. Für jedes Modell gilt zusätzlich dessen Lizenz.",
		[]imprintLink{{"Lizenz", "https://github.com/ollama/ollama/blob/main/LICENSE"}}},
	{"code-server", "Editor im Browser", svcFree, "MIT.",
		[]imprintLink{{"Lizenz", "https://github.com/coder/code-server/blob/main/LICENSE"}}},
	{"pgAdmin 4", "Datenbankpflege", svcFree, "PostgreSQL License.",
		[]imprintLink{{"Lizenz", "https://www.pgadmin.org/licence/"}}},
}
