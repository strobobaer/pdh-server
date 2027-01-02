package main

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/rs/zerolog/log"

	"pdh"
	"pdh/internal/core/addins"
	"pdh/internal/core/cache"
	"pdh/internal/core/costcenters"
	"pdh/internal/core/directory"
	"pdh/internal/core/grafanadb"
	"pdh/internal/core/infrastructure"
	"pdh/internal/core/rbac"
	"pdh/internal/core/shifts"
	"pdh/internal/core/sshnode"
	"pdh/internal/core/storage"
	"pdh/internal/core/synclink"
	"pdh/internal/core/users"
	"pdh/internal/mirror"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/checklists"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/inventory"
	"pdh/internal/modules/it"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/projects"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
	"pdh/internal/modules/timetracking"
	"pdh/internal/setup"
	"pdh/internal/web"
	"pdh/pkg/config"
	"pdh/pkg/database"
	"pdh/pkg/logger"
	"pdh/pkg/middleware"
	"pdh/pkg/response"
)

var buildCommit = "unknown"

func main() {
	// Erstinstallation: Einstellungsdatei laden. Sie enthaelt mindestens den
	// Datenbank-Zugang und den Schluessel fuer verschluesselte Einstellungen
	// (wird automatisch erzeugt); alles andere liegt in der Datenbank.
	envPath := config.EnvFilePath()
	if err := config.ApplyEnvFile(envPath); err != nil {
		fmt.Fprintf(os.Stderr, "einstellungsdatei %s: %v\n", envPath, err)
		os.Exit(1)
	}
	keyCreated, err := config.EnsureSettingsKey(envPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config: %v\n", err)
		os.Exit(1)
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "config: %v\n", err)
		os.Exit(1)
	}

	logger.Init(cfg.Server.Env)
	log.Info().Str("version", pdh.Version()).Str("commit", buildCommit).Str("env", cfg.Server.Env).Str("einstellungen", envPath).Msg("PDH startet")
	reportDevFiles()
	if keyCreated {
		log.Info().Str("datei", envPath).Msg("schlüssel für verschlüsselte server-einstellungen erzeugt (PDH_SETTINGS_KEY) – datei mitsichern!")
	}
	addr := fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port)

	db, err := openDatabase(&cfg.Database)
	if err != nil {
		// Im Ausfallschutz-Verbund nie den Assistenten öffnen (z. B. auf dem
		// passiven Server, solange PostgreSQL noch startet): beenden, systemd
		// bzw. pdh-ha starten neu.
		if haConfigured() {
			log.Fatal().Err(err).Msg("datenbank nicht verfügbar – Ausfallschutz eingerichtet, kein Einrichtungsassistent; neuer Versuch durch systemd/pdh-ha")
		}
		// Datenbank fehlt/unerreichbar -> Einrichtungsassistent im Browser
		log.Warn().Err(err).Msg("datenbank nicht verfügbar – starte Einrichtungsassistent")
		if err := setup.Run(context.Background(), setup.Options{Addr: addr, NeedDB: true, DBError: err.Error()}); err != nil {
			log.Fatal().Err(err).Msg("einrichtung")
		}
		if cfg, err = config.Load(); err != nil {
			log.Fatal().Err(err).Msg("config")
		}
		if db, err = openDatabase(&cfg.Database); err != nil {
			log.Fatal().Err(err).Msg("datenbank")
		}
	}
	defer db.Close()
	log.Info().Msg("datenbank verbunden")
	devFilesAfterDB(db)

	// „pdh 2fa-reset BENUTZER“: Zwei-Faktor eines Kontos am Server zurücksetzen (einziger Administrator ohne Telefon).
	if len(os.Args) > 1 && os.Args[1] == "2fa-reset" {
		reset2FA(db.Pool, os.Args[2:])
		return
	}
	// „pdh 2fa-aus“: die Regel für alle am Server ausschalten (niemand kommt mehr mit vollen Rechten herein).
	if len(os.Args) > 1 && os.Args[1] == "2fa-aus" {
		switchOff2FA(db.Pool)
		return
	}

	// Spiegelmodus: PostgreSQL-Standby bzw. schreibgeschützte Datenbank. Dann
	// startet das PDH nur lesend, ohne Sicherung, Migration oder Hintergrunddienste.
	mode, merr := detectWithRetry(3, time.Second, func() (mirror.Mode, error) {
		detectCtx, detectCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer detectCancel()
		return mirror.Detect(detectCtx, db.Pool)
	})
	if merr != nil {
		if haConfigured() { // im Verbund nicht raten: keine Vollsicherung/Migration auf einem Spiegel
			log.Fatal().Err(merr).Msg("spiegelmodus nicht ermittelbar – Ausfallschutz eingerichtet, neuer Versuch durch systemd/pdh-ha")
		}
		log.Warn().Err(merr).Msg("spiegelmodus nicht ermittelbar – starte wie gewohnt")
	}
	mirrorOn := mode == mirror.ReadOnly
	restricted := false
	mirrorReason := ""
	if mirrorOn {
		// Hinkt die Datenbank hinterher (aktiver Server noch nicht aktualisiert) oder ist sie weiter als das Programm
		// (dieser Spiegel hat noch das alte), ist die Anmeldung eingeschränkt – ebenso, wenn der Stand nicht lesbar ist.
		sctx, scancel := context.WithTimeout(context.Background(), 30*time.Second)
		state, serr := loadSchemaState(sctx, db.Pool)
		scancel()
		if serr != nil {
			log.Warn().Err(serr).Msg("spiegel: migrationsstand nicht ermittelbar – anmeldung eingeschränkt, neue prüfung alle 30 s")
		}
		restricted, mirrorReason = mirrorRestriction(state, serr)
		log.Warn().Bool("schema_veraltet", restricted).Msg("spiegelmodus: PDH startet nur lesend")
	}

	if mirrorOn {
		cfg = loadServerSettingsReadOnly(db)
		var humans int
		if err := db.Pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM users WHERE NOT is_bot AND NOT is_system_user`).Scan(&humans); err != nil {
			log.Fatal().Err(err).Msg("spiegel: benutzer konnten nicht gezählt werden")
		} else if humans == 0 {
			log.Fatal().Msg("spiegel: keine benutzer in der datenbank – einrichtung im Spiegel nicht möglich")
		}
	} else {
		// Neue Programmversion bzw. ausstehende Datenbank-Aenderungen: vorher
		// automatisch eine Vollsicherung des bisherigen Stands anlegen.
		backupCtx, backupCancel := context.WithTimeout(context.Background(), 2*time.Hour)
		if skipUpdateBackup(func(key string) string { return startupAppSetting(db, key) }, buildCommit) {
			// Der Update-Agent hat vor dem Einspielen schon eine Rückfallkopie angelegt.
			log.Info().Str("commit", buildCommit).Msg("Sicherung vor Update ausgelassen – Rückfallkopie vorhanden")
		} else if err := web.BackupBeforeUpdate(backupCtx, db.Pool, buildCommit, pdh.Migrations()); err != nil {
			if os.Getenv("PDH_SKIP_UPDATE_BACKUP") == "1" {
				log.Error().Err(err).Msg("vollsicherung vor dem update fehlgeschlagen – PDH_SKIP_UPDATE_BACKUP=1, update wird trotzdem angewendet")
			} else {
				backupCancel()
				log.Fatal().Err(err).Msg("vollsicherung vor dem update fehlgeschlagen – update wird NICHT angewendet (Speicherplatz/Sicherungsordner prüfen; im Notfall PDH_SKIP_UPDATE_BACKUP=1 setzen)")
			}
		}
		backupCancel()

		migrationCtx, migrationCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer migrationCancel()
		if err := database.RunMigrationsFS(migrationCtx, db.Pool, pdh.Migrations()); err != nil {
			log.Fatal().Err(err).Str("dateien", pdh.FilesSource()).Msg("migrationen")
		}
		log.Info().Msg("migrationen geprüft")
		// Normalbetrieb mit einer neueren Datenbank (z. B. nach einem Zurücksetzen nur des Programms): läuft wie bisher, aber sichtbar.
		if state, err := loadSchemaState(migrationCtx, db.Pool); err != nil {
			log.Warn().Err(err).Msg("migrationsstand nach dem start nicht lesbar – ob das programm zur datenbank passt, ist ungeprüft")
		} else if state.Ahead {
			log.Warn().Str("version", pdh.Version()).Msg("die datenbank ist neuer als dieses programm – bitte das PDH aktualisieren")
		}
		cfg = loadServerSettings(db, envPath)
		// Nur-Lese-Benutzer fuer Grafana (Statistik); Fehler bremsen den Start nicht
		if pw := os.Getenv("PDH_GRAFANA_DB_PASSWORD"); pw != "" {
			if err := grafanadb.EnsureReader(migrationCtx, db.Pool, pw); err != nil {
				log.Warn().Err(err).Msg("grafana: nur-lese-benutzer nicht eingerichtet")
			} else {
				log.Info().Str("benutzer", grafanadb.Role).Msg("grafana: nur-lese-benutzer eingerichtet")
			}
			// Leserollen für die geprüften Statistik-Sichten (Schema stat bzw. stat_person)
			if err := grafanadb.EnsureStatReaders(migrationCtx, db.Pool, pw); err != nil {
				log.Warn().Err(err).Msg("grafana: statistik-leserollen nicht eingerichtet")
			} else {
				log.Info().Str("benutzer", grafanadb.StatRole+", "+grafanadb.PersonRole+", "+grafanadb.LoadRole).Msg("grafana: statistik-leserollen eingerichtet")
			}
		}

		// Noch kein Benutzer (frische Datenbank, z. B. Docker): ersten
		// Administrator im Browser anlegen lassen.
		var humans int
		if err := db.Pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM users WHERE NOT is_bot AND NOT is_system_user`).Scan(&humans); err == nil && humans == 0 {
			log.Warn().Msg("noch kein benutzer vorhanden – starte Einrichtungsassistent")
			if err := setup.Run(context.Background(), setup.Options{Addr: addr, Pool: db.Pool}); err != nil {
				log.Fatal().Err(err).Msg("einrichtung")
			}
			cfg = loadServerSettings(db, envPath) // z. B. neue oeffentliche Adresse
		}
	}
	addr = fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port) // Port/Host koennen aus der Datenbank kommen

	// Services
	userRepo := users.NewRepository(db.Pool)
	userSvc := users.NewService(userRepo, cfg.Auth.JWTSecret, cfg.Auth.TokenDuration)

	rbacRepo := rbac.NewRepository(db.Pool)
	rbacSvc := rbac.NewService(rbacRepo)
	if err := rbacSvc.Warm(context.Background()); err != nil {
		log.Warn().Err(err).Msg("rbac-cache konnte nicht initial geladen werden")
	}

	userHandler := users.NewHandler(userSvc, rbacSvc)

	shiftRepo := shifts.NewRepository(db.Pool)

	storageRepo := storage.NewRepository(db.Pool)
	storageSvc := storage.NewService(storageRepo)
	storageHandler := storage.NewHandler(storageSvc)
	shiftSvc := shifts.NewService(shiftRepo)
	shiftHandler := shifts.NewHandler(shiftSvc)
	shiftHandler.SetPermChecker(func(r *http.Request, perm string) bool {
		uid, _ := r.Context().Value(middleware.UserIDKey).(string)
		role, _ := r.Context().Value(middleware.RoleKey).(string)
		return rbacSvc.HasPermissionForUser(uid, role, perm)
	})

	infraRepo := infrastructure.NewRepository(db.Pool)
	infraSvc := infrastructure.NewService(infraRepo)
	infraHandler := infrastructure.NewHandler(infraSvc)

	costCenterRepo := costcenters.NewRepository(db.Pool)
	costCenterSvc := costcenters.NewService(costCenterRepo)
	costCenterHandler := costcenters.NewHandler(costCenterSvc)

	directoryRepo := directory.NewRepository(db.Pool)
	directorySvc := directory.NewService(directoryRepo)
	directoryHandler := directory.NewHandler(directorySvc)

	ticketRepo := tickets.NewRepository(db.Pool)
	ticketSvc := tickets.NewService(ticketRepo)
	ticketHandler := tickets.NewHandler(ticketSvc)

	taskRepo := tasks.NewRepository(db.Pool)
	taskSvc := tasks.NewService(taskRepo)
	taskHandler := tasks.NewHandler(taskSvc)

	projectRepo := projects.NewRepository(db.Pool)
	projectSvc := projects.NewService(projectRepo)
	projectHandler := projects.NewHandler(projectSvc)

	faultRepo := faults.NewRepository(db.Pool)
	// FIX: AnthropicModel wird jetzt aus der Config übergeben statt hardcoded (copilot.go)
	copilot := faults.NewCopilot(cfg.Copilot.AnthropicKey, cfg.Copilot.OllamaURL, cfg.Copilot.Model, cfg.Copilot.AnthropicModel, faultRepo)
	copilot.SetAnthropicWorkspace(cfg.Copilot.AnthropicWorkspace)
	copilot.SetOllamaClient(web.NewFirmennetzClient(300*time.Second, true))
	faultSvc := faults.NewService(faultRepo, copilot)
	faultHandler := faults.NewHandler(faultSvc)

	timeRepo := timetracking.NewRepository(db.Pool)
	timeSvc := timetracking.NewService(timeRepo)
	timeHandler := timetracking.NewHandler(timeSvc)
	timeHandler.SetPermChecker(func(r *http.Request, perm string) bool {
		uid, _ := r.Context().Value(middleware.UserIDKey).(string)
		role, _ := r.Context().Value(middleware.RoleKey).(string)
		return rbacSvc.HasPermissionForUser(uid, role, perm)
	})

	maintRepo := maintenance.NewRepository(db.Pool)
	maintSvc := maintenance.NewService(maintRepo)
	maintHandler := maintenance.NewHandler(maintSvc)

	invRepo := inventory.NewRepository(db.Pool)

	itRepo := it.NewRepository(db.Pool)
	itSvc := it.NewService(itRepo)
	itHandler := it.NewHandler(itSvc)
	invSvc := inventory.NewService(invRepo)
	invHandler := inventory.NewHandler(invSvc)
	maintenance.SetInventoryService(invSvc)
	tickets.SetInventoryService(invSvc)
	faults.SetInventoryService(invSvc)
	tasks.SetInventoryService(invSvc)

	// Add-ins: Ereignis-Bus + Verwaltung (nur Admin, siehe internal/core/addins)
	addinsRepo := addins.NewRepository(db.Pool)
	addinsBus := addins.NewEventBus(addinsRepo)
	addinsBus.SetHTTPClient(web.NewFirmennetzClient(10*time.Second, false))
	addinsHandler := addins.NewHandler(addinsRepo, addinsBus)
	tickets.SetEventBus(addinsBus)
	faults.SetEventBus(addinsBus)

	// Stoerung <-> Ticket Synchronisation (Status + Massnahmen)
	linker := synclink.New()
	faults.SetLinker(linker)
	tickets.SetLinker(linker)
	tasks.SetLinker(linker)
	inventory.SetEventBus(addinsBus)
	maintenance.SetEventBus(addinsBus)

	// Uploads-Verzeichnis
	os.MkdirAll("uploads", 0755)

	// Modul: Anhänge
	attachRepo := attachments.NewRepository(db.Pool)
	attachSvc := attachments.NewService(attachRepo)
	attachHandler := attachments.NewHandler(attachSvc)

	// Modul: Checklisten
	checkRepo := checklists.NewRepository(db.Pool)
	checkSvc := checklists.NewService(checkRepo)
	checkHandler := checklists.NewHandler(checkSvc)

	// Templates laden (aus dem Programm, nie aus dem Quellordner – programfiles.go)
	tmpl, err := web.LoadTemplates()
	if err != nil {
		log.Fatal().Err(err).Str("dateien", pdh.FilesSource()).Msg("templates laden fehlgeschlagen")
	}
	log.Info().Int("count", len(tmpl.Templates())).Msg("templates geladen")

	// Web Handler
	webHandler := web.NewHandler(db.Pool, tmpl, userSvc, shiftSvc, storageSvc, infraSvc, ticketSvc, faultSvc, maintSvc, invSvc, itSvc, timeSvc, checkSvc, taskSvc, projectSvc, rbacSvc, cfg.Auth.JWTSecret)
	timeHandler.SetTargetResolver(webHandler.TimeTargetResolverFor())                     // Zeit ohne Vorgang über /api/v1/time (Anlage, IT-Asset, Sonstiges)
	projectHandler.PeopleAllowed = webHandler.MayChangeProjectPeople                      // Leitung eines Projekts mit Anlagen im Bau nur mit Leitung oder Sonderrecht
	webHandler.GuardMilestones(projectHandler)                                            // Meilensteine eines Projekts über /api/v1/projects/{id}/milestones
	milestoneHandler := web.NewMilestoneAPI(webHandler)                                   // einzelner Meilenstein über /api/v1/milestones
	projectHandler.LockPeople = webHandler.HoldConstruction                               // Prüfung und Schreiben der Leitung unter der Sperre der Anlagen im Bau
	projectHandler.ClearAllowed = webHandler.MayClearProjectAsset                         // Anlage entfernen nur mit Recht überall (sonst ohne Abteilung)
	projectHandler.AssetAllowed = webHandler.MayUseProjectAsset                           // Projekt nur an eine Anlage hängen, für deren Abteilung projects.edit gilt
	invHandler.Sight, storageHandler.Sight = webHandler.StockSight, webHandler.StockSight // Lesewege /api/v1/inventory und /api/v1/storage: Lager-Recht und Abteilung wie auf den Seiten (0.82.106)
	invHandler.AssetAllowed = webHandler.PartAssetAllowed                                 // Anlage eines Teils über die Schnittstelle: wie in den Stammdaten (0.82.106)
	invHandler.BookAllowed = webHandler.InventoryBookAllowed                              // Schnittstelle /api/v1/inventory/book: Korrektur-Recht, Abteilung je Lagerort und Bezug (0.82.97, 0.82.100)
	invHandler.StocktakeBookAllowed = webHandler.InventoryStocktakeBookAllowed            // Inventur buchen: zusätzlich Bestandskorrektur, je Zeile wie eine Einzelbuchung (0.82.103)
	invHandler.StocktakeCancelAllowed = webHandler.InventoryStocktakeCancelAllowed        // abbrechen: Ersteller ohne Zählung, sonst Bestandskorrektur
	invHandler.StocktakeAllowed = webHandler.InventoryStocktakeAllowed                    // Inventur über die Schnittstelle: Recht in der Abteilung jedes Lagerorts (0.82.100)
	invHandler.StocktakePartsAllowed = webHandler.InventoryStocktakePartsAllowed          // Inventur: Teile ergänzen und zuordnen nur, wenn die Person sie sieht (0.82.103)
	invHandler.StocktakeItems = webHandler.InventoryStocktakeItems                        // Inventur: Teile einer anderen Abteilung nicht beim Namen (0.82.103)
	invHandler.StocktakeNames = webHandler.InventoryStocktakeNames                        // Inventur: Orte, die die Person nicht sehen darf, nicht beim Namen (0.82.103)
	invHandler.MovementTexts = webHandler.InventoryMovementTexts                          // Bewegungen: Vorgänge in Referenz und Notiz nur mit Sicht (0.82.106)
	invHandler.StocktakeBooked = webHandler.StocktakeBooked                               // Inventur gebucht: Kanban-Karten der Teile abgleichen (0.82.103)
	invHandler.StocktakeClosed = webHandler.StocktakeClosed                               // Inventur gebucht oder abgebrochen: Protokoll (Nachweis B6)
	faultHandler.Downtime = webHandler.FaultResolveDowntimeHook() // Stillstandszeit beim Beheben über /api/v1/faults/{id}/resolve (0.82.323, resolve_downtime.go)
	faultHandler.PendingPartAllowed = webHandler.MaterialAllowed("fault")                // Material am Vorgang reservieren und entfernen: Person, Sicht, Zustand, Lagerort (0.82.106, record_material.go)
	ticketHandler.PendingPartAllowed = webHandler.MaterialAllowed("ticket")
	taskHandler.PendingPartAllowed = webHandler.MaterialAllowed("task")
	maintHandler.PendingPartAllowed = webHandler.MaterialAllowed("maintenance")
	maintHandler.MeasureAccess = webHandler.MeasureAccess
	taskHandler.ProjectAllowed = webHandler.MayLinkProject                                           // Aufgabe nur mit einem Projekt verknüpfen, das man sehen darf
	webHandler.SetMirror(web.MirrorInfo{On: mirrorOn, Restricted: restricted, Reason: mirrorReason}) // vor Routes(), danach unveränderlich
	webHandler.GuardAPI(userHandler, infraHandler, timeHandler, attachHandler)                       // Schnittstelle: Benutzer, Anlagen, fremde Zeiten und Anhänge wie in der Oberfläche (api_guard.go)
	webHandler.RegisterMaintenanceProtocol()                                                         // Wartungsprotokoll (PDF) an der Anlage
	webHandler.ConfigureUpdates(cfg.Update.AgentURL, cfg.Update.AgentToken, buildCommit)
	webHandler.ConfigureMicrosoft(web.MicrosoftOAuthConfig{
		ClientID:          cfg.Microsoft.ClientID,
		ClientSecret:      cfg.Microsoft.ClientSecret,
		RedirectURL:       cfg.Microsoft.RedirectURL,
		TenantID:          cfg.Microsoft.TenantID,
		TeamsSenderUserID: cfg.Microsoft.TeamsSenderUserID,
		TeamsID:           cfg.Microsoft.TeamsID,
		TeamsChannelID:    cfg.Microsoft.TeamsChannelID,
	})
	webHandler.ConfigureMail(cfg.Mail)
	webHandler.LoadIconOverrides(context.Background())
	// Wartungssperre: Sitzungs-Epoche laden und Update-Auftrag abfragen, bevor
	// Hintergrunddienste starten und Anfragen angenommen werden – läuft eine
	// Sperre, startet das PDH gesperrt; danach hält ein Takt (2 s) den Zustand aktuell.
	webHandler.LoadMaintLock(context.Background())
	webHandler.StartDataKeyWatcher(context.Background()) // Format der gespeicherten Geheimnisse (v2 nur nach Schalter), auch am Spiegel
	webHandler.StartCache(context.Background())          // Zwischenspeicher Valkey (optional; aus = alles wie bisher), auch am Spiegel
	if !mirrorOn { // Spiegel: keine Hintergrunddienste, die schreiben oder nach außen wirken
		// Kennwörter der Verbindungen einmalig verschlüsseln (vor den Diensten, die sie lesen)
		if n, err := webHandler.EncryptConnectionSecrets(context.Background()); err != nil {
			log.Error().Err(err).Msg("verbindungen: kennwörter konnten nicht verschlüsselt werden")
		} else if n > 0 {
			log.Info().Int("anzahl", n).Msg("verbindungen: kennwörter im klartext verschlüsselt")
		}
		webHandler.StartUpdateChecker(context.Background())
		webHandler.StartCertRenewal(context.Background()) // Let's-Encrypt-Zertifikate (optional): täglich prüfen und erneuern
		webHandler.StartInternetWatch(context.Background()) // Stammzertifikate der Firewall: rechtzeitig vor dem Ablauf warnen
		webHandler.StartEnabledMqttBrokers(context.Background())
		webHandler.StartEnabledMqttConsumers(context.Background())
		webHandler.StartEnabledExportSchedules(context.Background())
		webHandler.StartPurchaseReportSchedule(context.Background())
		webHandler.StartBackupSystem(context.Background())
		webHandler.StartCloudflaredWatch(context.Background()) // cloudflared: Warnung „Tunnel gestört“, Lauf im Protokoll
		webHandler.StartServiceUpdateWatch(context.Background()) // Zusatzdienste: Warnung „gestört“, Schild „Update verfügbar“, Lauf im Protokoll
		webHandler.StartVaultCF(context.Background())    // … Zugang über Cloudflare: schließen, aufräumen, von außen prüfen
		webHandler.StartVaultWatch(context.Background()) // Kennwort-Tresor: neue Versionen und Störungen melden (ohne Tresor geschieht nichts)
		webHandler.StartVaultPeople(context.Background()) // Kennwort-Tresor: Personen und Abteilungen abgleichen (ohne Tresor geschieht nichts)
		webHandler.StartSSHWatch(context.Background()) // SSH-Zugang über Cloudflare: Frist, Warnung, Aufräumen
		webHandler.StartWarp(context.Background()) // Geräte über Cloudflare: Regel nachsehen, melden, schließen (ohne Einrichtung geschieht nichts)
		webHandler.StartChangeNotifier(context.Background())
		webHandler.StartSync(context.Background())                            // Abgleich mit Fremdsystemen (optional): ohne scharfes Profil geschieht nichts
		maintSvc.StartScheduler(context.Background(), webHandler.MaintLocked) // je Wartungsplan genau ein offener Auftrag (stuendlich)
		webHandler.StartTrainingScheduler(context.Background())
		webHandler.StartMailIn(context.Background())
		webHandler.StartLegalUpdates(context.Background())
		webHandler.StartObligationReminders(context.Background())
		webHandler.StartITDeletionMarks(context.Background()) // vorgemerkte IT-Assets: Bescheid und Löschen nach 30 Tagen (it_deletion_marks.go)
		webHandler.StartLabTriggers(context.Background()) // Labor: Aufträge nach Intervall und Ereignis (lab_trigger.go)
		webHandler.StartToolingAlerts(context.Background()) // fällige Werkzeugwechsel: Meldungen und Aufgaben (tooling_job.go)
		webHandler.StartGaugeTasks(context.Background()) // Kalibrier-Aufgaben der Messmittel (gauges_job.go)
		webHandler.StartDirectoryWatch(context.Background()) // Lebenszeichen von domainctl: Warnung, Ticket, Ende (nur gekoppelt)
		webHandler.StartBMExpiry(context.Background())   // nicht abgeholte Reservierungen der Ausgabestellen verfallen lassen (bm_kiosk.go)
		webHandler.StartBMAutoOrders(context.Background()) // Mindestbestände der Terminal-Lager: Bestellungen anlegen (bm_orders.go)
		webHandler.StartNextcloudAdminSync(context.Background())                         // Dienstkonto pdhNCadmin: PDH-Passwort hat Vorrang
		webHandler.StartMailBridge(context.Background())                                 // lokales SMTP-Relais: Nextcloud versendet über den Mailweg des PDH
		webHandler.StartSSOWatch(context.Background()) // Ausfall des SSO-Anbieters beobachten (sso_only.go)
	webHandler.StartNextcloudSync(context.Background())                              // Benutzer, Rollen, Gruppen, Laufwerke: PDH → Nextcloud
		webHandler.StartMessenger(context.Background())                                  // Messenger (Telegram): Abruf und Versand der Kurzhinweise (messenger.go)
		webHandler.StartPushNotifier(context.Background())                               // Push aufs Handy bei neuen Störungen/Tickets
		faultSvc.StartPendingTicketWatcher(context.Background(), webHandler.MaintLocked) // Ticket aus Störung erst nach Zuweisung
		webHandler.StartKVPScheduler(context.Background())
		webHandler.StartArchiveScheduler(context.Background()) // erledigte Vorgänge nach den eingestellten Tagen archivieren
		webHandler.StartExternalExpiry(context.Background())   // Zeitarbeitskräfte: Konto nach dem Einsatzende stilllegen (external_users.go)
		webHandler.StartIconCSSRefresh(context.Background())   // Symbol-Stildatei: gewählte Symbole jede Minute abgleichen (Netz unter den Speicherwegen)
		webHandler.StartSetupMonitor(context.Background())     // Rüstzeiten: nach Höchstdauer plus Karenz eine Störmeldung
		webHandler.StartEnergySampler(context.Background())    // Energiedaten: Minutenwerte der Messstellen
		webHandler.StartCalcEngine(context.Background())       // Berechnete Werte: rechnet bei jedem neuen Eingangswert und alle 10 s
		webHandler.StartESPPDHLimits(context.Background())     // Messgeräte: Meldung bei Grenzwert (esppdh_limits.go)
		webHandler.StartEnergyAlarms(context.Background())     // Energiedaten: Schwellwerte prüfen, Alarm-Tickets
		webHandler.StartITNetsync(context.Background())        // IT-Assets: Netzabgleich mit UniFi, Ausfall-Tickets
		webHandler.StartServerLoad(context.Background())       // Serverauslastung: jede Minute messen (nur aktiver Server)
		webHandler.StartDueDates(context.Background())         // Fälligkeiten nur an Arbeitstagen (duedate_job.go)
		webHandler.StartEnergyExporter(context.Background())   // Energiedaten: Efficio-CSV erzeugen und ablegen
		webHandler.StartEnergyRecalc(context.Background())     // Energiedaten: rückwirkende Neurechnung nach einer Fassung bis heute

		// Inventur: Tagessiegel des Lagerbuchs und fehlende Protokolle (ledger_jobs.go)
		webHandler.StartLedgerSeals(context.Background())
		webHandler.StartStocktakeProtocols(context.Background())
		// Protokollierung: Zeitplan-Regeln und Trigger (protocol_jobs.go)
		webHandler.StartDocuments(context.Background()) // Dokumente der Protokollarten (vor den Protokoll-Diensten)
		webHandler.StartProtocolJobs(context.Background())
		webHandler.StartDriveMonitor(context.Background())
		// Terminal: „Macht jemand weiter?“ ohne Antwort nach 5 min wie „Nein“ (Zeit 1, 7a)
		webHandler.StartZeitAskExpiry(context.Background())
		webHandler.StartMaintSessionCloser(context.Background()) // vergessene Abschnitte einer Wartung (maint_session_job.go)
		webHandler.StartWaitReminders(context.Background()) // Hinweis „Wiedervorlage fällig“ (wait_job.go)
		webHandler.StartProductionCalendar(context.Background()) // Produktionszeiten für Grafana (production_calendar.go)
		webHandler.StartMeasureSources(context.Background()) // Messwerte aus Import-Zuordnungen (measure_sources.go)
		// Gesamtinventur: Erinnerung an den nächsten Termin (stocktake_campaign.go)
		webHandler.StartCampaignReminders(context.Background())
		webHandler.StartEnabledImportPolls(context.Background())
		webHandler.StartEnabledQueryPolls(context.Background())
		webHandler.VPNStartup(context.Background()) // WireGuard: Konfiguration für den Dienst „wireguard“ schreiben
	}
	// Geräte im Netz (Syslog, standardmäßig aus): empfangen wird nur am aktiven Server; ein belegter Port hält den Start nie auf.
	webHandler.StartSyslog(context.Background(), !mirrorOn)
	// ESPPDH: auf jedem Server Reste eines abgestürzten Baus löschen (sie enthalten Kennwörter);
	// den Arbeiter, der Firmware nacheinander baut, gibt es nur am aktiven Server, nicht in Docker.
	webHandler.StartESPPDH(context.Background())
	// ESPPDH: jeder Server prüft täglich selbst auf eine neuere ESPHome-Version und probt sie
	// (Probebau nur am aktiven Server; am Spiegel nur die Konfigurationsprüfung).
	webHandler.StartESPPDHUpdate(context.Background())
	// Datennetz (optional, standardmäßig aus): Knoten im Hintergrund, blockiert nie.
	// Auf beiden Servern; den Rückkanal für Meldungen bedient nur der aktive.
	webHandler.StartDataNet(context.Background(), !mirrorOn)
	// Ausfallschutz: Tunnel-Token an den lokalen pdh-ha weiterreichen – auf beiden
	// Servern (aktiv und Spiegel); liest nur aus der Datenbank.
	if haConfigured() {
		go webHandler.RunTunnelSync(context.Background())
	}

	// Modus überwachen (auch im Normalmodus: fängt eine spätere Abschottung ab).
	// Im Spiegel zusätzlich: Datenbank 60 s weg -> Neustart; im Normalmodus
	// beenden nur Moduswechsel den Prozess (Einzelserver bleiben wie bisher).
	watchEvery, watchLost := 5*time.Second, time.Duration(0)
	if mirrorOn {
		watchLost = 60 * time.Second
	}
	go mirror.Watch(context.Background(), db.Pool, mode, watchEvery, watchLost, func(reason string) {
		log.Error().Str("grund", reason).Msg("spiegelmodus gewechselt – neustart")
		os.Exit(3)
	})
	// Eingeschränkter Spiegel: sobald Datenbank und Programm zusammenpassen
	// (Schema nachgezogen bzw. dieser Server aktualisiert), neu starten – dann ohne Einschränkung.
	if restricted {
		go watchSchemaCatchUp(context.Background(), 30*time.Second, func(ctx context.Context) (schemaState, error) {
			return loadSchemaState(ctx, db.Pool)
		}, func() {
			log.Warn().Msg("spiegel: datenbank auf programmstand – neustart ohne einschränkung")
			os.Exit(3)
		})
	}

	copilotModel := cfg.Copilot.Model // Ollama
	if cfg.Copilot.Backend == "anthropic" {
		copilotModel = cfg.Copilot.AnthropicModel
		if copilotModel == "" {
			copilotModel = faults.DefaultAnthropicModel
		}
	}
	log.Info().Str("backend", cfg.Copilot.Backend).Str("model", copilotModel).Msg("copilot bereit")

	r := chi.NewRouter()
	// RequestID vor dem Protokoll, damit jede Zeile ihre Request-ID traegt
	r.Use(chimw.RequestID, webHandler.RequestLogger, chimw.Recoverer, webHandler.SecurityMiddleware, webHandler.WarpMiddleware, webHandler.CORSMiddleware)
	// Web-App: /app/web/v1/… ist die App-Schnittstelle für die angemeldete Person (app_web.go)
	r.Use(webHandler.AppWebMiddleware)
	// Kennungen in ungewöhnlicher Schreibweise (32 Hexziffern, Klammern, urn:uuid:) abweisen,
	// bevor Abteilungs- und Rechteprüfung den Pfad ansehen (uuid_path.go)
	r.Use(web.NonCanonicalUUIDPathMiddleware)
	// Das Konto „Gast“ der Direktlinks lässt sich nicht ändern, löschen oder aktivieren (guest_account_guard.go)
	r.Use(webHandler.TwoFactorMiddleware)
	r.Use(web.GuestAccountGuardMiddleware)
	// Wartungssperre während eines Updates: vor allen Routen und Schnittstellen (maint_lock.go)
	r.Use(webHandler.MaintLockMiddleware)
	// Dauerverbindungen (EventSource) enden beim Beenden sofort (streams.go)
	r.Use(webHandler.StreamsMiddleware)
	// Spiegelmodus: Schreibsperre fuer Web und API (vor allem, was schreiben koennte)
	r.Use(webHandler.MirrorMiddleware)
	// Aenderungshinweise (Bearbeiter merken), Stammdaten-Sperre, DELETE -> Loeschvormerkung
	// Löschen nur mit Recht (Bereichsadministrator), vor der Löschvormerkung
	r.Use(webHandler.PermissionGateMiddleware)
	// Anlagen im Bau: nur Projektmitglieder hängen etwas an sie (Web und /api/v1, construction_guard.go)
	r.Use(webHandler.ConstructionWriteGuard)
	// Anlagen im Bau: nach schreibenden Aufrufen an Anlagen, Projekten, Gruppen und Benutzern gilt der
	// Stand dieses Servers als verworfen (construction_switch.go) – die Sicht stimmt sofort
	r.Use(webHandler.ConstructionForgetMiddleware)
	// Archivierte Vorgänge sind schreibgeschützt (Web und /api/v1, archive_guard.go)
	r.Use(webHandler.ArchivedWriteGuard)
	r.Use(webHandler.ChangeTrackingMiddleware)

	// API
	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			http.Error(w, "db error", 503)
			return
		}
		// Von außen und über Cloudflare nur „ok“; Version, Modus und Migrationsstand nur aus dem eigenen Netz (security.go)
		if !webHandler.HealthDetailAllowed(r) {
			response.JSON(w, http.StatusOK, map[string]any{"status": "ok", "service": "pdh"})
			return
		}
		response.JSON(w, http.StatusOK, map[string]any{
			"status":  "ok",
			"service": "pdh",
			"version": pdh.Version(),
			"mode":    mode.String(),
			"commit":  buildCommit,
			// false: Spiegel mit offenen Migrationen bzw. Programm zu alt für die Datenbank
			"migrations_ok": !restricted,
			// Zwischenspeicher Valkey (optional): "aus", "ok" oder "gestört" – ohne Netzzugriff (cache.HealthWord)
			"valkey": cache.Default().HealthWord(),
		})
	})

	// Rollentausch: pdh-ha am selben Server lässt den SSH-Zugang schließen (ssh_verbund.go; eigener Nachweis)
	r.Post(sshnode.ClosePath, webHandler.SSHCloseHA)

	r.Route("/api/v1", func(r chi.Router) {
		r.Use(webHandler.APIDepartmentScope)
		r.Mount("/users", userHandler.Routes(cfg.Auth.JWTSecret))
		r.Mount("/storage", storageHandler.Routes(cfg.Auth.JWTSecret))
		r.Mount("/shifts", shiftHandler.Routes(cfg.Auth.JWTSecret))
		r.Mount("/infrastructure", infraHandler.Routes(cfg.Auth.JWTSecret, rbacSvc.RequirePermission("infrastructure.edit")))
		r.Mount("/costcenters", costCenterHandler.Routes(cfg.Auth.JWTSecret))
		r.Mount("/directory", directoryHandler.Routes(cfg.Auth.JWTSecret))
		r.Mount("/tickets", ticketHandler.Routes(cfg.Auth.JWTSecret))
		r.Mount("/tasks", taskHandler.Routes(cfg.Auth.JWTSecret))
		r.Mount("/projects", projectHandler.Routes(cfg.Auth.JWTSecret))
		r.Mount("/milestones", milestoneHandler.Routes(cfg.Auth.JWTSecret))
		r.Mount("/faults", faultHandler.Routes(cfg.Auth.JWTSecret))
		r.Mount("/time", timeHandler.Routes(cfg.Auth.JWTSecret))
		r.Mount("/maintenance", maintHandler.Routes(cfg.Auth.JWTSecret))
		r.Mount("/it", itHandler.Routes(cfg.Auth.JWTSecret))
		r.Mount("/inventory", invHandler.Routes(cfg.Auth.JWTSecret))
		// Teile und Lagerorte für das Material an einem Vorgang (record_material.go)
		r.With(middleware.Auth(cfg.Auth.JWTSecret)).Get("/material/{type}/{id}", webHandler.MaterialPickAPI)
		r.Mount("/attachments", attachHandler.Routes(cfg.Auth.JWTSecret))
		r.Mount("/checklists", checkHandler.Routes(cfg.Auth.JWTSecret))
		r.Mount("/addins", addinsHandler.Routes(cfg.Auth.JWTSecret))
	})

	// App-Symbole (Favicon, Apple-Touch-Icon, Manifest) - oeffentlich
	icons := webHandler.BrandIcons(web.AppIconHandler()) // mit dem Firmenlogo, wenn eines hinterlegt ist
	for _, name := range web.AppIconFiles {
		r.Handle("/"+name, icons)
	}
	// /vendor/…: alter Symbol-Pfad, Symbol-Stildatei und -SVG, mitgelieferte
	// Bibliotheken (htmx, Sortable, Gantt, Chart.js …) – Version in der Adresse
	web.RegisterVendorRoutes(r, webHandler)

	// Static uploads – ohne uploads/esppdh (Firmware nur über die Seiten mit Recht)
	r.Handle("/uploads/*", webHandler.UploadsHandler(attachments.UploadDir))

	// Zertifizierungsstelle für Nextcloud: CA-Zertifikat und Sperrliste öffentlich
	// (Geräte installieren die CA, nginx holt die Sperrliste; pki_web.go)
	r.Get("/pki/ca.crt", webHandler.PKICACertWeb)
	r.Get("/pki/crl.pem", webHandler.PKICRLWeb)
	r.Get("/pipinet/ca.crt", webHandler.PipinetCACertWeb)
	r.Get("/pipinet/crl.pem", webHandler.PipinetCRLWeb)

	// n8n und pgAdmin unter /n8n/ bzw. /pgadmin/ (admin_tools_proxy.go) – vor der
	// PDH-Anmeldung, weil n8n-Webhooks ohne Sitzung ankommen müssen; der Proxy
	// prüft alles andere selbst (nur Administratoren).
	for _, tool := range []string{"n8n", "pgadmin"} {
		r.Handle("/"+tool, webHandler.AdminToolProxy(tool))
		r.Handle("/"+tool+"/*", webHandler.AdminToolProxy(tool))
	}

	// SSO routes must be mounted before the protected web UI.
	r.Get("/sso/nextcloud", webHandler.NextcloudSSO)

	// Öffentliche Kopplungs-API der PDH-Terminals (Einmalcode / Geräte-Geheimnis).
	r.Post("/api/terminal/v1/pair", webHandler.TerminalPairAPI)
	r.Get("/api/terminal/v1/device", webHandler.TerminalDeviceAPI)
	r.Put("/api/terminal/v1/functions", webHandler.TerminalFunctionsAPI)
	r.Post("/api/terminal/v1/cloudflare", webHandler.TerminalCloudflareAPI)

	// Öffentliche Einstiegs-Schnittstellen der PDH-App (ohne Anmeldung).
	r.Get("/api/app/v1/server", webHandler.AppServerAPI)
	r.Get("/api/app/v1/branding", webHandler.AppBrandingAPI)
	r.Get("/api/app/v1/departments", webHandler.AppDepartmentsAPI)
	r.Post("/api/app/v1/requests", webHandler.AppRequestCreateAPI)
	r.Get("/api/app/v1/requests/{id}", webHandler.AppRequestStatusAPI)
	r.Post("/api/app/v1/setup", webHandler.AppSetupAPI) // per QR-Code einrichten (app_setup_code.go)
	r.Get("/app/setup", webHandler.AppSetupPage)
	r.Get("/app/setup/android.apk", webHandler.AppPackageDownload)
	// Angemeldete App-Schnittstellen: Token + Signatur + Sperre + Mindestversion + app.use.
	r.With(webHandler.AppAuth).Get("/api/app/v1/me", webHandler.AppMeAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/crew", webHandler.AppCrewAPI) // Team-Gerät (app_crew.go)
	r.With(webHandler.AppAuth).Get("/api/app/v1/work", webHandler.AppWorkAPI)
	// Startbildschirm: Kacheln und die Listen dahinter (app_cockpit.go)
	r.With(webHandler.AppAuth).Get("/api/app/v1/cockpit", webHandler.AppCockpitAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/work/open", webHandler.AppWorkOpenAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/assign", webHandler.AppAssignListAPI) // offene Zuweisungen (app_assign.go)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/assign/{type}/{id}", webHandler.AppAssignAPI)
	// Werkzeuge ansehen; Werkzeug, Betriebsmittel und Material neu anlegen (app_create.go)
	r.With(webHandler.AppAuth).Get("/api/app/v1/tooling", webHandler.AppToolingListAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/tooling/{id}", webHandler.AppToolingDetailAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/new/{area}", webHandler.AppCreateInfoAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/new/{area}", webHandler.AppCreateAPI)
	r.With(webHandler.AppAuthPhoto, webHandler.AppWrite).Post("/api/app/v1/new/{area}/{id}/photo", webHandler.AppCreatePhotoAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/work/{type}/{id}", webHandler.AppWorkDetailAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/scan", webHandler.AppScanAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/assets", webHandler.AppAssetsAPI)
	// Nachschlagen in der App, nur lesend (app_library.go)
	r.With(webHandler.AppAuth).Get("/api/app/v1/infra", webHandler.AppInfraListAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/infra/{id}", webHandler.AppInfraDetailAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/infra/{id}/documents", webHandler.AppInfraDocsAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/knowledge", webHandler.AppKnowledgeListAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/knowledge/{id}", webHandler.AppKnowledgeDetailAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/parts", webHandler.AppPartsAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/parts/{id}", webHandler.AppPartDetailAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/files/{id}", webHandler.AppFileAPI)
	// Ersatzteile: Lageransicht und Buchen (app_stock.go)
	r.With(webHandler.AppAuth).Get("/api/app/v1/stock/places", webHandler.AppStockPlacesAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/stock/places/{id}", webHandler.AppStockPlaceAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/stock/targets", webHandler.AppStockTargetsAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/stock/parts", webHandler.AppStockPartsAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/stock/refs", webHandler.AppStockRefsAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/stock/bookings", webHandler.AppStockBookAPI)
	// Abschluss-Assistent und Material am Vorgang (app_complete.go)
	r.With(webHandler.AppAuth).Get("/api/app/v1/work/{type}/{id}/complete", webHandler.AppCompleteInfoAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/work/{type}/{id}/complete", webHandler.AppCompleteAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/work/{type}/{id}/pause", webHandler.AppPauseInfoAPI) // Wartung unterbrechen (app_pause.go)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/work/{type}/{id}/pause", webHandler.AppPauseAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/work/{type}/{id}/material", webHandler.AppWorkMaterialAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/work/{type}/{id}/material", webHandler.AppWorkReserveAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/work/{type}/{id}/material/{item}/remove", webHandler.AppWorkUnreserveAPI)
	// Zeit von Hand (app_time.go)
	r.With(webHandler.AppAuth).Get("/api/app/v1/time/day", webHandler.AppTimeDayAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/time/refs", webHandler.AppTimeRefsAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/time/it-assets", webHandler.AppTimeAssetsAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/time/entries", webHandler.AppTimeAddAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/time/entries/{id}/remove", webHandler.AppTimeRemoveAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/time/entries/{id}/confirm", webHandler.AppTimeConfirmAPI)
	// Schichtplan, nur lesend (app_shifts.go)
	r.With(webHandler.AppAuth).Get("/api/app/v1/shifts", webHandler.AppShiftsAPI)
	// Chat (app_chat.go)
	r.With(webHandler.AppAuth).Get("/api/app/v1/chat", webHandler.AppChatAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/chat/unread", webHandler.AppChatUnreadAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/chat/files/{id}", webHandler.AppChatFileAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/chat/direct", webHandler.AppChatDirectAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/chat/{id}/messages", webHandler.AppChatMessagesAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/chat/{id}/messages", webHandler.AppChatSendAPI)
	r.With(webHandler.AppAuthChatFile, webHandler.AppWrite).Post("/api/app/v1/chat/{id}/files", webHandler.AppChatSendFileAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/chat/{id}/read", webHandler.AppChatReadAPI)
	// Anmeldung am PC per QR-Code bestätigen (qr_login_app.go)
	r.With(webHandler.AppAuth).Get("/api/app/v1/login-qr", webHandler.AppQRStateAPI)
	r.With(webHandler.AppAuth).Get("/api/app/v1/login-qr/request", webHandler.AppQRRequestAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/login-qr/link", webHandler.AppQRLinkAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/login-qr/approve", webHandler.AppQRApproveAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/login-qr/reject", webHandler.AppQRRejectAPI)
	// Ausfüllformulare in der App (D9d Teil 2, app_forms.go)
	r.With(webHandler.AppAuth).Get("/api/app/v1/forms", webHandler.AppFormsAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Put("/api/app/v1/forms/instances/{id}", webHandler.AppFormPutAPI)
	r.With(webHandler.AppAuthFormFile, webHandler.AppWrite).Put("/api/app/v1/forms/instances/{id}/files/{fileID}", webHandler.AppFormFileAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/forms/instances/{id}/submit", webHandler.AppFormSubmitAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/faults", webHandler.AppFaultCreateAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/work/{type}/{id}/start", webHandler.AppWorkStartAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/work/{type}/{id}/actions", webHandler.AppWorkActionAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/work/{type}/{id}/comments", webHandler.AppWorkCommentAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/work/{type}/{id}/steps/{stepID}", webHandler.AppWorkStepAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/work/{type}/{id}/finish", webHandler.AppWorkFinishAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/work/{type}/{id}/join", webHandler.AppWorkJoinAPI)
	r.With(webHandler.AppAuth, webHandler.AppWrite).Post("/api/app/v1/work/{type}/{id}/leave", webHandler.AppWorkLeaveAPI)

	// Public shop-floor dashboard; its write actions authenticate each operator by RFID.
	r.Mount("/global", webHandler.GlobalDashboardRoutes())

	// Web UI
	// Schnittstelle domainctl: eigene Prüfung (aus, Herkunft, Schlüssel), directory_api.go
	r.Mount("/api/directory/v1", webHandler.DirectoryAPI())
	r.Mount("/", webHandler.Routes())

	srv := &http.Server{Addr: addr, Handler: r,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 120 * time.Second, IdleTimeout: 120 * time.Second}
	// Shutdown wartet nicht auf offene Browser-Tabs (Chat-Stream), sonst bis 30 s
	srv.RegisterOnShutdown(webHandler.CloseStreams)

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	// Neustart aus Verwaltung -> Server-Einstellungen
	restart := make(chan struct{}, 1)
	webHandler.SetRestartFunc(func() {
		select {
		case restart <- struct{}{}:
		default:
		}
	})
	// Belegter Port: warten, notfalls auf den letzten funktionierenden ausweichen (listen.go)
	ln, err := openServerPort(cfg.Server.Host, cfg.Server.Port, config.FromProcessEnv("PDH_SERVER_PORT"),
		dbPortStore{db: db, readOnly: mirrorOn}, ".", portWait)
	if err != nil {
		log.Fatal().Err(err).Str("addr", addr).Msg("port lässt sich nicht öffnen – belegt das ein anderes programm? Ist PDH_SERVER_PORT am Server vorgegeben (systemd/Docker), dort korrigieren")
	}
	go func() {
		log.Info().Str("addr", ln.Addr().String()).Msg("server läuft")
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Fatal().Err(err).Msg("server fehler")
		}
	}()
	doRestart := false
	select {
	case <-quit:
	case <-restart:
		doRestart = true
	}
	log.Info().Bool("neustart", doRestart).Msg("PDH wird gestoppt...")
	// ESPPDH: eine laufende ESPHome-Prüfung zuerst abbrechen – systemd beendet ESPHome mit dem PDH,
	// das darf nicht als gescheiterte Probe zählen
	webHandler.StopESPPDHUpdate()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
	webHandler.StopESPPDH() // laufenden Bau abbrechen und als gescheitert eintragen
	webHandler.StopDataNet()
	webHandler.StopServerLoad() // laufende Messung zu Ende
	webHandler.StopMqttBrokers()
	webHandler.StopExportSchedules()
	webHandler.StopImportPolls()
	webHandler.StopSyslog()
	if doRestart {
		db.Close()
		log.Info().Msg("PDH startet neu")
		if err := execSelf(); err != nil {
			log.Error().Err(err).Msg("neustart fehlgeschlagen – bitte den Dienst manuell starten")
			os.Exit(1)
		}
	}
	log.Info().Msg("PDH gestoppt")
}

// openDatabase verbindet sich; fehlt nur die Datenbank selbst (Benutzer
// darf sich anmelden), wird sie automatisch angelegt.
func openDatabase(cfg *config.DatabaseConfig) (*database.DB, error) {
	if cfg.User == "" || cfg.Name == "" {
		return nil, fmt.Errorf("keine Datenbank-Zugangsdaten konfiguriert")
	}
	db, err := database.New(cfg)
	if err != nil && database.IsMissingDatabase(err) {
		log.Warn().Str("datenbank", cfg.Name).Msg("datenbank fehlt – versuche sie anzulegen")
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if cerr := database.CreateDatabaseAsOwner(ctx, cfg); cerr != nil {
			log.Warn().Err(cerr).Msg("datenbank konnte nicht automatisch angelegt werden")
			return nil, err
		}
		log.Info().Str("datenbank", cfg.Name).Msg("datenbank angelegt")
		db, err = database.New(cfg)
	}
	return db, err
}

// loadServerSettings uebertraegt noch nicht uebernommene Werte aus der
// Einstellungsdatei in die Datenbank, laedt die Datenbank-Einstellungen,
// erzeugt ein fehlendes JWT-Secret und liefert die fertige Konfiguration.
func loadServerSettings(db *database.DB, envPath string) *config.Config {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	imported, err := config.ImportEnvFileToDB(ctx, db.Pool, envPath, web.IsSecretSetting)
	if err != nil {
		log.Error().Err(err).Msg("server-einstellungen: übernahme aus der einstellungsdatei")
	}
	if len(imported) > 0 {
		log.Info().Strs("werte", imported).Str("datei", envPath).Msg("server-einstellungen aus der einstellungsdatei in die datenbank übernommen")
	}
	bad, err := config.ApplyDBSettings(ctx, db.Pool)
	if err != nil {
		log.Fatal().Err(err).Msg("server-einstellungen laden")
	}
	if len(bad) > 0 {
		log.Warn().Strs("werte", bad).Msg("server-einstellungen nicht entschlüsselbar (anderer PDH_SETTINGS_KEY?) – bitte unter Server-Einstellungen neu eingeben")
	}
	if s := os.Getenv("PDH_AUTH_JWTSECRET"); len(s) < 32 || strings.Contains(s, "AENDERN") {
		if config.FromProcessEnv("PDH_AUTH_JWTSECRET") {
			log.Fatal().Msg("PDH_AUTH_JWTSECRET ist von außen gesetzt, aber ungültig (mind. 32 Zeichen)")
		}
		secret := config.RandomSecret(32)
		if err := config.SaveDBSettings(ctx, db.Pool, map[string]string{"PDH_AUTH_JWTSECRET": secret}, web.IsSecretSetting, "generated", ""); err != nil {
			log.Fatal().Err(err).Msg("jwt-secret speichern")
		}
		os.Setenv("PDH_AUTH_JWTSECRET", secret)
		log.Info().Msg("neues JWT-Secret erzeugt und in der datenbank gespeichert")
	}
	cfg, err := config.Load()
	if err != nil {
		log.Fatal().Err(err).Msg("config")
	}
	if err := cfg.Validate(); err != nil {
		log.Fatal().Err(err).Msg("config")
	}
	logger.Init(cfg.Server.Env)
	return cfg
}

// reportDevFiles meldet den Entwicklungsschalter: wirksam als Warnung, im Betrieb (ignoriert) als Fehler.
func reportDevFiles() {
	if dir := pdh.DevFilesIgnored(); dir != "" {
		log.Error().Str("ordner", dir).Msg("entwicklungsschalter " + pdh.DevFilesEnv + " wird im Betrieb (PDH_SERVER_ENV=production) ignoriert – bitte entfernen")
	} else if dir := pdh.DevFilesDir(); dir != "" {
		log.Warn().Str("ordner", dir).Msg("entwicklungsschalter " + pdh.DevFilesEnv + " ist gesetzt: Vorlagen, Übersetzungen und Migrationen kommen aus diesem Ordner – im Betrieb entfernen")
	}
}

// devFilesAfterDB: Die Betriebsart kann auch in der Datenbank stehen. Sie muss feststehen, bevor Migrationen gelesen
// werden – sonst kämen sie noch aus dem Ordner. Fehlt die Tabelle (frische Datenbank), gilt die Umgebung.
func devFilesAfterDB(db *database.DB) {
	before := pdh.DevFilesDir()
	if before == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := config.ApplyDBSettings(ctx, db.Pool); err != nil {
		log.Warn().Err(err).Msg("server-einstellungen noch nicht lesbar – betriebsart aus der umgebung")
	}
	if pdh.DevFilesDir() != before {
		reportDevFiles()
	}
}

// startupAppSetting liest einen Wert aus app_settings, bevor der Handler existiert ("" = fehlt).
func startupAppSetting(db *database.DB, key string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var v string
	if err := db.Pool.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1`, key).Scan(&v); err != nil {
		return ""
	}
	return v
}

// switchOff2FA schaltet die Zwei-Faktor-Regel aus. Die zweiten Faktoren der Konten bleiben eingerichtet.
func switchOff2FA(pool *pgxpool.Pool) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := web.TwoFactorOff(ctx, pool); err != nil {
		fmt.Fprintf(os.Stderr, "Ausschalten fehlgeschlagen: %v\n", err)
		os.Exit(1)
	}
	log.Warn().Str("bereich", "auth").Msg("zwei-faktor-regel am server ausgeschaltet (pdh 2fa-aus)")
	fmt.Println("Die Zwei-Faktor-Regel ist ausgeschaltet. Eingerichtete Konten fragen beim Anmelden weiter nach dem Code.")
}

// reset2FA: wird im Protokoll festgehalten; die Person ist danach überall abgemeldet.
func reset2FA(pool *pgxpool.Pool, args []string) {
	if len(args) != 1 || args[0] == "" {
		fmt.Fprintln(os.Stderr, "Aufruf: pdh 2fa-reset BENUTZERNAME (oder E-Mail-Adresse)")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var id, name string
	if err := pool.QueryRow(ctx, `SELECT id::text, username FROM users WHERE lower(username) = lower($1) OR lower(email) = lower($1)`,
		args[0]).Scan(&id, &name); err != nil {
		fmt.Fprintf(os.Stderr, "Konto %q nicht gefunden: %v\n", args[0], err)
		os.Exit(1)
	}
	if err := web.ResetTwoFactor(ctx, pool, id); err != nil {
		fmt.Fprintf(os.Stderr, "Zurücksetzen fehlgeschlagen: %v\n", err)
		os.Exit(1)
	}
	log.Warn().Str("bereich", "auth").Str("user", id).Str("user_name", name).Msg("zwei-faktor am server zurückgesetzt (pdh 2fa-reset)")
	fmt.Printf("Zwei-Faktor für %s zurückgesetzt. Alle Anmeldungen dieses Kontos sind beendet.\n", name)
}
