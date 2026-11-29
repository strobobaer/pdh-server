-- 232_sync_profile_template.up.sql
-- Vorlage beim Anlegen eines Profils (Entwurf 3.8).
--
-- Die Vorlage „Störmeldung mit Anlage, Anlagenteil, Grund, Art und Kommentaren“
-- merkt sich das Profil, damit der Schritt „Quelle“ die vier üblichen
-- Nachschlagetabellen vorbereitet zeigen kann – der Anwender wählt dort nur
-- noch Tabelle und Spalten. Leer bedeutet: ohne Vorlage angelegt.
--
-- Nur hinzufügend; bestehende Profile bleiben ohne Vorlage.

ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS template text NOT NULL DEFAULT '';
