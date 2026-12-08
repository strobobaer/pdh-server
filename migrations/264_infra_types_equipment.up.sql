-- 263_infra_types_equipment.up.sql
-- Neue Anlagentypen für Betriebsmittel: Ordner (group), Fahrzeug, Anhänger,
-- Druckgerät, Hydraulikaggregat, Schlauchleitung, Gebäudeteil, Gebäudetechnik.
-- Enum-Werte sind nicht rückbaubar und werden in dieser Migration nicht benutzt
-- (Transaktion).
ALTER TYPE infra_type ADD VALUE IF NOT EXISTS 'group';
ALTER TYPE infra_type ADD VALUE IF NOT EXISTS 'vehicle';
ALTER TYPE infra_type ADD VALUE IF NOT EXISTS 'trailer';
ALTER TYPE infra_type ADD VALUE IF NOT EXISTS 'pressure_device';
ALTER TYPE infra_type ADD VALUE IF NOT EXISTS 'hydraulic_unit';
ALTER TYPE infra_type ADD VALUE IF NOT EXISTS 'hose';
ALTER TYPE infra_type ADD VALUE IF NOT EXISTS 'building_part';
ALTER TYPE infra_type ADD VALUE IF NOT EXISTS 'building_system';
