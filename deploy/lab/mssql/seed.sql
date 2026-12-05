-- Beispieldaten für das Labor "Fremd". Mehrfach ausführbar.
IF DB_ID('Fremd') IS NULL CREATE DATABASE Fremd;
GO
USE Fremd;
GO
IF OBJECT_ID('dbo.Meldungen') IS NULL
CREATE TABLE dbo.Meldungen (
  MeldungNr INT IDENTITY(1,1) PRIMARY KEY,
  Titel NVARCHAR(200) NOT NULL,
  Beschreibung NVARCHAR(MAX) NULL,
  Prio NVARCHAR(10) NULL,
  Zustand NVARCHAR(20) NOT NULL,
  Faellig DATETIME2 NULL,
  Geaendert DATETIME2 NOT NULL DEFAULT SYSUTCDATETIME(),
  RV ROWVERSION
);
GO
IF OBJECT_ID('dbo.MeldungKommentare') IS NULL
CREATE TABLE dbo.MeldungKommentare (
  Id INT IDENTITY(1,1) PRIMARY KEY,
  MeldungNr INT NOT NULL,
  Text NVARCHAR(MAX) NULL,
  Verfasser NVARCHAR(100) NULL,
  Zeit DATETIME2 NULL
);
GO
-- Kommentar-Regeln (0.82.101): Art M = Maßnahme, U = Ursache, leer = Kommentar.
IF COL_LENGTH('dbo.MeldungKommentare', 'Art') IS NULL
ALTER TABLE dbo.MeldungKommentare ADD Art NVARCHAR(1) NULL;
GO
IF OBJECT_ID('dbo.MeldungenGuid') IS NULL
CREATE TABLE dbo.MeldungenGuid (
  Id UNIQUEIDENTIFIER NOT NULL,
  Werk NVARCHAR(10) NOT NULL,
  Titel NVARCHAR(200) NOT NULL,
  Zustand NVARCHAR(20) NOT NULL,
  PRIMARY KEY (Id, Werk)
);
GO
CREATE OR ALTER TRIGGER dbo.trg_Meldungen_Geaendert ON dbo.Meldungen
AFTER UPDATE AS
BEGIN
  SET NOCOUNT ON;
  IF TRIGGER_NESTLEVEL() > 1 RETURN;
  UPDATE m SET Geaendert = SYSUTCDATETIME()
  FROM dbo.Meldungen m JOIN inserted i ON i.MeldungNr = m.MeldungNr;
END;
GO
IF NOT EXISTS (SELECT 1 FROM dbo.Meldungen)
INSERT INTO dbo.Meldungen (Titel, Beschreibung, Prio, Zustand, Faellig) VALUES
 (N'Pumpe 3 tropft', N'Leckage am Dichtring', N'hoch', N'offen', DATEADD(day, 2, SYSUTCDATETIME())),
 (N'Förderband steht', N'Motor springt nicht an', N'hoch', N'in Arbeit', DATEADD(day, 1, SYSUTCDATETIME())),
 (N'Lampe Halle 2 defekt', NULL, N'niedrig', N'offen', NULL),
 (N'Tür Lager klemmt', N'Scharnier nachziehen', N'mittel', N'offen', DATEADD(day, 7, SYSUTCDATETIME())),
 (N'Druckluft pfeift', N'Schlauch an Station 5', N'mittel', N'erledigt', NULL);
GO
IF NOT EXISTS (SELECT 1 FROM dbo.MeldungKommentare)
INSERT INTO dbo.MeldungKommentare (MeldungNr, Text, Verfasser, Zeit) VALUES
 (1, N'Dichtung bestellt', N'Müller', SYSUTCDATETIME());
GO
IF NOT EXISTS (SELECT 1 FROM dbo.MeldungKommentare WHERE Art IS NOT NULL)
INSERT INTO dbo.MeldungKommentare (MeldungNr, Text, Verfasser, Zeit, Art) VALUES
 (1, N'Dichtring getauscht', N'Müller', '2026-11-20T08:00:00', N'M'),
 (1, N'Dichtring verschlissen', N'Huber', '2026-11-20T07:30:00', N'U');
GO
IF NOT EXISTS (SELECT 1 FROM dbo.MeldungenGuid)
INSERT INTO dbo.MeldungenGuid (Id, Werk, Titel, Zustand) VALUES
 (NEWID(), N'W1', N'Sensor defekt', N'offen'),
 (NEWID(), N'W2', N'Filter wechseln', N'offen');
GO
IF OBJECT_ID('dbo.MeldungenAlt') IS NULL
CREATE TABLE dbo.MeldungenAlt (
  Nr INT NOT NULL PRIMARY KEY,
  Titel NVARCHAR(200) NOT NULL,
  Geaendert DATETIME NULL
);
GO
IF NOT EXISTS (SELECT 1 FROM dbo.MeldungenAlt)
INSERT INTO dbo.MeldungenAlt (Nr, Titel, Geaendert) VALUES
 (1, N'Alt 1', NULL), (2, N'Alt 2', NULL), (3, N'Alt 3', NULL), (4, N'Alt 4', NULL), (5, N'Alt 5', NULL),
 (6, N'Alt 6', NULL), (7, N'Alt 7', NULL), (8, N'Alt 8', NULL), (9, N'Alt 9', NULL), (10, N'Alt 10', NULL);
GO
IF OBJECT_ID('dbo.MeldungenText') IS NULL
CREATE TABLE dbo.MeldungenText (
  Kennung VARCHAR(40) NOT NULL PRIMARY KEY,
  Titel NVARCHAR(200) NOT NULL,
  Geaendert DATETIME2 NULL
);
GO
IF NOT EXISTS (SELECT 1 FROM dbo.MeldungenText)
INSERT INTO dbo.MeldungenText (Kennung, Titel, Geaendert) VALUES
 ('a-b', N'Bindestrich', NULL), ('aa', N'doppelt a', NULL), ('ab', N'a b', NULL),
 ('a''b', N'Apostroph', NULL), ('a b', N'Leerzeichen', NULL), ('A-c', N'Gross', NULL),
 ('b', N'nur b', NULL), ('a-', N'Bindestrich am Ende', NULL), ('M-1', N'M eins', NULL);
GO
IF SUSER_ID('pdh_sync') IS NULL
  CREATE LOGIN pdh_sync WITH PASSWORD = 'Lab-Sync-Kennwort-2026!', CHECK_POLICY = OFF;
GO
IF USER_ID('pdh_sync') IS NULL CREATE USER pdh_sync FOR LOGIN pdh_sync;
GO
GRANT SELECT ON dbo.Meldungen TO pdh_sync;
GRANT SELECT ON dbo.MeldungKommentare TO pdh_sync;
GRANT SELECT ON dbo.MeldungenGuid TO pdh_sync;
GRANT UPDATE ON dbo.Meldungen TO pdh_sync;
GRANT UPDATE ON dbo.MeldungenGuid TO pdh_sync;
GRANT SELECT ON dbo.MeldungenAlt TO pdh_sync;
GRANT UPDATE ON dbo.MeldungenAlt TO pdh_sync;
GRANT SELECT ON dbo.MeldungenText TO pdh_sync;
GRANT UPDATE ON dbo.MeldungenText TO pdh_sync;
GRANT INSERT ON dbo.MeldungKommentare TO pdh_sync;
GO
-- Tabelle in eigenem Schema und eine Sicht: Datenbank-Vorschau und Vorlagen zum Auslesen (0.82.69)
IF SCHEMA_ID('erp') IS NULL EXEC('CREATE SCHEMA erp');
GO
IF OBJECT_ID('erp.Artikel') IS NULL
CREATE TABLE erp.Artikel (
  Nr INT NOT NULL PRIMARY KEY,
  Bezeichnung NVARCHAR(200) NOT NULL,
  Bestand INT NOT NULL
);
GO
IF NOT EXISTS (SELECT 1 FROM erp.Artikel)
INSERT INTO erp.Artikel (Nr, Bezeichnung, Bestand) VALUES
 (1, N'Lager 6204', 12), (2, N'Keilriemen SPA 1250', 4), (3, N'Sicherung 16 A', 30);
GO
CREATE OR ALTER VIEW dbo.MeldungenOffen AS
  SELECT Id, Werk, Titel FROM dbo.MeldungenGuid WHERE Zustand = N'offen';
GO
GRANT SELECT ON erp.Artikel TO pdh_sync;
GRANT SELECT ON dbo.MeldungenOffen TO pdh_sync;
GO
-- Zeitstempel mit Zeitzone (datetimeoffset) für den Abgleich (0.82.70): gemischte Zonen,
-- Zeitpunkt-Reihenfolge 1 = 3 (08:00Z), 4 (08:15Z), 2 (08:30Z); 5 ohne Zeit
IF OBJECT_ID('dbo.MeldungenZone') IS NULL
CREATE TABLE dbo.MeldungenZone (
  Nr INT NOT NULL PRIMARY KEY,
  Titel NVARCHAR(200) NOT NULL,
  Geaendert DATETIMEOFFSET(7) NULL
);
GO
IF NOT EXISTS (SELECT 1 FROM dbo.MeldungenZone)
INSERT INTO dbo.MeldungenZone (Nr, Titel, Geaendert) VALUES
 (1, N'Zone plus 2', '2026-11-13 10:00:00 +02:00'),
 (2, N'Zone UTC', '2026-11-13 08:30:00 +00:00'),
 (3, N'Zone minus 5', '2026-11-13 03:00:00 -05:00'),
 (4, N'Zone plus 1', '2026-11-13 09:15:00 +01:00'),
 (5, N'ohne Zeit', NULL);
GO
GRANT SELECT ON dbo.MeldungenZone TO pdh_sync;
GO
-- Rückmeldung (0.82.109): Beenden, Wiederöffnen und Maßnahmen ins Fremdsystem schreiben.
-- Meldung 6 braucht keine Behebung, 7 ist dort schon beendet, 8 hat schon ein Ende, 9 und 10 sind offen.
IF OBJECT_ID('dbo.MeldungenRueck') IS NULL
CREATE TABLE dbo.MeldungenRueck (
  Nr INT NOT NULL PRIMARY KEY,
  Titel NVARCHAR(200) NOT NULL,
  Resolved BIT NOT NULL,
  NeedsResolvement BIT NOT NULL,
  ResolvedBy NVARCHAR(20) NULL,
  FaultEnd DATETIME2(0) NULL,
  RV ROWVERSION
);
GO
IF OBJECT_ID('dbo.MeldungRueckKommentare') IS NULL
CREATE TABLE dbo.MeldungRueckKommentare (
  Id INT IDENTITY(1,1) PRIMARY KEY,
  MeldungNr INT NOT NULL,
  Text NVARCHAR(MAX) NULL,
  Verfasser NVARCHAR(100) NULL,
  Zeit DATETIME2(0) NULL,
  IsResolvingComment BIT NOT NULL
);
GO
IF NOT EXISTS (SELECT 1 FROM dbo.MeldungenRueck)
INSERT INTO dbo.MeldungenRueck (Nr, Titel, Resolved, NeedsResolvement, ResolvedBy, FaultEnd) VALUES
 (1, N'Rück 1', 0, 1, NULL, NULL), (2, N'Rück 2', 0, 1, NULL, NULL), (3, N'Rück 3', 0, 1, NULL, NULL),
 (4, N'Rück 4', 0, 1, NULL, NULL), (5, N'Rück 5', 0, 1, NULL, NULL),
 (6, N'ohne Behebung', 0, 0, NULL, NULL),
 (7, N'dort beendet', 1, 1, N'Huber', '2026-11-20T08:00:00'),
 (8, N'Ende steht schon', 0, 1, NULL, '2026-11-20T09:00:00'),
 (9, N'Rück 9', 0, 1, NULL, NULL), (10, N'Rück 10', 0, 1, NULL, NULL);
GO
GRANT SELECT, UPDATE ON dbo.MeldungenRueck TO pdh_sync;
GRANT SELECT, INSERT ON dbo.MeldungRueckKommentare TO pdh_sync;
GO
