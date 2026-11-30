# MCP-Zugang für KI-Werkzeuge (0.82.91) – Entwurf

Stand 30.11.2026. Auftrag des Anwenders: „baue einen mcp Agent für das pdh“.

## Ziel

KI-Werkzeuge mit MCP-Unterstützung (Claude Desktop, Claude Code, andere MCP-Clients)
sollen das PDH abfragen können – mit genau den Rechten der Person, der der Zugang
gehört. Das PDH ist dabei der **MCP-Server**; das Sprachmodell läuft beim Anwender. Das
PDH ruft selbst kein Sprachmodell und keine fremde Adresse auf.

## Festlegungen (Vorschlag, vom Anwender zu bestätigen)

1. **Ein Endpunkt `/mcp`** am PDH-Server, MCP „Streamable HTTP“ (JSON-RPC 2.0 per
   `POST`, Antwort als `application/json`; kein SSE, `GET` → 405). Methoden:
   `initialize`, `notifications/initialized`, `ping`, `tools/list`, `tools/call`.
   Protokollversionen 2025-06-18, 2025-03-26, 2024-11-05.
2. **Anmeldung mit persönlichem Zugangsschlüssel** (`Authorization: Bearer pdhmcp_…`).
   Kein Cookie (schützt vor fremden Webseiten). Schlüssel werden nur als SHA-256
   gespeichert, beim Anlegen einmal angezeigt, mit Name und Ablauf (Standard 90 Tage,
   höchstens 365). Gesperrte oder gelöschte Benutzer: Schlüssel gilt sofort nicht mehr.
3. **Werkzeuge in Stufe 1: nur lesend** – dieselben acht Werkzeuge wie der Copilot
   (`search`, `get_record`, `list_records`, `asset_overview`, `part_stock`,
   `statistics`, `import_values`, `due_maintenance`), ausgeführt mit den Modulrechten
   und der Abteilungssicht der Person (`copilotData`). Schreibende Werkzeuge (Störung
   melden, Maßnahme eintragen) sind Stufe 2 mit eigenem Entwurf.
4. **Rechte**: `mcp.use` (eigene Schlüssel anlegen und den Zugang nutzen) und
   `mcp.admin` (Bereichsadministrator: alle Schlüssel sehen und zurückziehen). Beide
   per Migration nur an Rollen mit `system.manage_roles` – der Zugang ist neu, niemand
   verliert etwas; weitere Rollen schaltet der Administrator frei.
5. **Seite „KI-Zugang (MCP)“** `/mcp-zugang` (Benutzermenü und Verwaltung): eigene
   Schlüssel anlegen, sehen (Name, angelegt, zuletzt genutzt, Ablauf), zurückziehen;
   Einrichtungs-Hinweis für Claude Desktop/Claude Code mit der Adresse des Servers.
   Mit `mcp.admin` zusätzlich alle Schlüssel aller Benutzer.
6. **Protokoll**: jeder Werkzeugaufruf im Server-Protokoll (Bereich `mcp`, Benutzer,
   Werkzeug, Dauer), ohne Inhalte. Je Schlüssel höchstens 60 Aufrufe je Minute.
7. **Spiegel**: liest wie gewohnt (nur lesende Werkzeuge); `last_used_at` wird am
   Spiegel nicht geschrieben.

## Datenbank

Migration 237 `mcp_tokens`: `id uuid` (pdh_uuid_v7), `user_id`, `name`, `token_hash`
(eindeutig), `prefix` (zur Anzeige), `created_at`, `expires_at`, `last_used_at`,
`revoked_at`. Rechte `mcp.use`, `mcp.admin` in Kategorie „KI-Zugang“.

## Nicht Teil von Stufe 1

OAuth-Anmeldung (für claude.ai-Connectors nötig), schreibende Werkzeuge, Ressourcen und
Prompts.
