-- Verbindungsweg des PDH-Terminals (221): Ein Terminal mit eigenem Zugang meldet auch „cloudflare“ in X-Terminal-Route.
-- Nur Anzeige in den Gerätelisten, daraus folgt kein Recht. Wiederholbar.
ALTER TABLE terminal_devices DROP CONSTRAINT IF EXISTS terminal_devices_route_check;
ALTER TABLE terminal_devices ADD CONSTRAINT terminal_devices_route_check CHECK (route IS NULL OR route IN ('lan', 'tailnet', 'cloudflare'));
