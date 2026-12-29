-- SNMP (0.82.505): Art der Abfrage je Zugangsprofil – v1, v2c und v3 mit und ohne Anmeldung
-- (internal/integrations/snmp, internal/web/snmp_store.go). Vorhandene Profile bleiben v3 mit
-- Anmeldung und Verschlüsselung. Die Community von v1/v2c ist ein Geheimnis und liegt wie die
-- Kennwörter nur verschlüsselt in der Datenbank.

ALTER TABLE it_snmp_profiles ADD COLUMN IF NOT EXISTS mode TEXT NOT NULL DEFAULT 'v3_priv';
ALTER TABLE it_snmp_profiles ADD COLUMN IF NOT EXISTS community_enc TEXT NOT NULL DEFAULT '';

ALTER TABLE it_snmp_profiles DROP CONSTRAINT IF EXISTS it_snmp_profiles_mode_check;
ALTER TABLE it_snmp_profiles ADD CONSTRAINT it_snmp_profiles_mode_check
    CHECK (mode IN ('v1', 'v2c', 'v3_noauth', 'v3_auth', 'v3_priv'));
