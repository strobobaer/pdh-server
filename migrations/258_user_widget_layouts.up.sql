-- 258_user_widget_layouts.up.sql – Widget-Raster je Person und Seite (Baum und Detail Paket 3a,
-- Aufgabe 12): das Cockpit der Core-Einstellungen (page = 'cockpit') speichert hier, welche
-- Widgets eine Person in welcher Lage sehen will. Keine Zeile = Vorgabe der Firma
-- (app_settings 'defaults.widgets.cockpit'), sonst die Vorgabe im Programm. Die Startseite
-- bleibt in users.dashboard_widgets. Zusammengesetzter Schlüssel (Person, Seite), keine eigene
-- Kennung; mit der Person wird auch ihre Zusammenstellung gelöscht.
CREATE TABLE IF NOT EXISTS user_widget_layouts (
    user_id    uuid        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    page       text        NOT NULL CHECK (page ~ '^[a-z][a-z0-9-]{0,39}$'),
    widgets    jsonb       NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, page)
);
