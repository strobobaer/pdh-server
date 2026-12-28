-- 540_equipment_export.up.sql
-- Tägliche Datei „Fuhrpark“ für das Energiemanagement (0.82.472, Betriebsmittel Teil 3). Nur hinzufügend.

-- Kennung je Gerät und Größe in den Dateien. Einmal vergeben, hängt sie nicht mehr am Gerätenamen.
CREATE TABLE IF NOT EXISTS equipment_export_keys (
    infrastructure_id UUID NOT NULL REFERENCES infrastructure(id) ON DELETE CASCADE,
    size              TEXT NOT NULL CHECK (size IN ('hours', 'km', 'fuel')),
    export_key        VARCHAR(64) NOT NULL CHECK (export_key <> ''),
    updated_by        UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (infrastructure_id, size)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_equipment_export_keys_key ON equipment_export_keys (lower(export_key));

-- Tagesdateien: Ortstag der Datei (NULL bei Dateien der Messstellen), CSV-Format, in dem sie geschrieben ist, und
-- Tag, an dem der Export begann (die ersten Dateien entstehen in der Nacht danach).
ALTER TABLE energy_export_files ADD COLUMN IF NOT EXISTS day DATE;
ALTER TABLE energy_export_files ADD COLUMN IF NOT EXISTS csv_format TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS uq_energy_export_files_day ON energy_export_files (connection_id, day) WHERE day IS NOT NULL;
ALTER TABLE energy_export_state ADD COLUMN IF NOT EXISTS first_day DATE;

-- Was in einer Tagesdatei steht: damit erkennt der Export Nachträge und Ungültigsetzen. Ohne Fremdschlüssel auf
-- die Anlage: Die Zeilen eines gelöschten Geräts bleiben in der alten Datei. field_id: Feld, aus dem der Wert kam.
CREATE TABLE IF NOT EXISTS energy_export_lines (
    file_id           UUID NOT NULL REFERENCES energy_export_files(id) ON DELETE CASCADE,
    infrastructure_id UUID NOT NULL,
    size              TEXT NOT NULL,
    field_id          UUID NOT NULL,
    export_key        VARCHAR(64) NOT NULL,
    value             DOUBLE PRECISION NOT NULL,
    PRIMARY KEY (file_id, infrastructure_id, size)
);
CREATE INDEX IF NOT EXISTS idx_energy_export_lines_key ON energy_export_lines (lower(export_key));
