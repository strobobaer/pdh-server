<#
.SYNOPSIS
  Spielt eine mit export-pdh-vm.ps1 gesicherte PDH-VM auf diesem Hyper-V-Server ein.

.DESCRIPTION
  Das Skript prueft den Export (export.json, Dateigroessen, optional Pruefsummen), legt eine KOPIE der VM
  mit neuer Kennung an (Import-VM -Copy -GenerateNewId) und haengt die Netzwerkkarte zuerst AB: die VM
  startet ohne Netz. Erst danach entscheidest du, unter welcher Adresse sie ans Netz geht:

    -Adresse alt   Die VM behaelt ihre Adresse (und MAC). Das ist nur sicher, wenn die alte VM AUS ist.
    -Adresse neu   Die VM bekommt eine neue Adresse. Du aendest sie in der VM (netplan) und verbindest
                   danach die Karte.

  Es loescht und ueberschreibt nichts. Der Export bleibt unveraendert auf dem Laufwerk.

  Aufruf (PowerShell als Administrator):
    powershell -ExecutionPolicy Bypass -File .\import-pdh-vm.ps1
    powershell -ExecutionPolicy Bypass -File .\import-pdh-vm.ps1 -Plan     nur anzeigen, nichts tun

  Beispiel:
    .\import-pdh-vm.ps1 -Quelle E:\PDH-VM\pipi\20261220-101500 -VmPfad D:\Hyper-V -SwitchName LAN -Adresse neu
#>
[CmdletBinding()]
param(
    [string]$Quelle,
    [string]$VmPfad,
    [string]$SwitchName,
    [string]$NeuerName,
    [ValidateSet('alt', 'neu', '')]
    [string]$Adresse = '',
    [switch]$OhnePruefsumme,
    [switch]$Plan,
    [switch]$Yes
)

Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'

function Write-Info($t) { Write-Host "==> $t" -ForegroundColor Cyan }
function Write-Ok($t)   { Write-Host "OK  $t" -ForegroundColor Green }
function Write-Warn($t) { Write-Host "!   $t" -ForegroundColor Yellow }
function Stop-Here($t)  { Write-Host "FEHLER: $t" -ForegroundColor Red; exit 1 }

function Ask([string]$Frage, [string]$Vorgabe) {
    if ($Vorgabe -ne '') { $a = Read-Host "$Frage [$Vorgabe]" } else { $a = Read-Host $Frage }
    if ([string]::IsNullOrWhiteSpace($a)) { return $Vorgabe }
    return $a.Trim()
}

function AskInt([string]$Frage, [int]$Vorgabe, [int]$Min, [int]$Max) {
    while ($true) {
        $a = Ask $Frage ([string]$Vorgabe)
        $n = 0
        if ([int]::TryParse($a, [ref]$n) -and $n -ge $Min -and $n -le $Max) { return $n }
        Write-Warn "Bitte eine ganze Zahl von $Min bis $Max eingeben."
    }
}

function AskYesNo([string]$Frage, [bool]$Vorgabe) {
    $v = 'n'; if ($Vorgabe) { $v = 'j' }
    while ($true) {
        $a = (Ask "$Frage (j/n)" $v).ToLower()
        if ($a -in @('j', 'ja', 'y', 'yes')) { return $true }
        if ($a -in @('n', 'nein', 'no')) { return $false }
        Write-Warn 'Bitte j oder n eingeben.'
    }
}

function Get-FreeBytes([string]$Pfad) {
    try {
        $d = (Get-Item -LiteralPath $Pfad).PSDrive
        if ($d -and $null -ne $d.Free) { return [int64]$d.Free }
    } catch { }
    return $null
}

function Format-GB([int64]$b) { return ('{0:N1} GB' -f ($b / 1GB)) }

# ---- 1. Voraussetzungen -------------------------------------------------------------
$id = [Security.Principal.WindowsIdentity]::GetCurrent()
if (-not (New-Object Security.Principal.WindowsPrincipal($id)).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Stop-Here 'Bitte PowerShell als Administrator starten (Rechtsklick > Als Administrator ausfuehren).'
}
if (-not (Get-Command Get-VMHost -ErrorAction SilentlyContinue)) {
    Stop-Here 'Das Hyper-V-PowerShell-Modul fehlt. Hyper-V aktivieren: Windows-Features > Hyper-V (inkl. Verwaltungstools), danach neu starten.'
}
try { $vmHost = Get-VMHost } catch { Stop-Here "Hyper-V ist nicht erreichbar: $($_.Exception.Message)" }

# ---- 2. Export lesen ------------------------------------------------------------------
if (-not $Quelle) { $Quelle = Ask 'Exportordner (der mit dem Zeitstempel, z. B. E:\PDH-VM\pipi\20261220-101500)' '' }
$Quelle = $Quelle.Trim('"').TrimEnd('\')
if (-not (Test-Path -LiteralPath $Quelle -PathType Container)) { Stop-Here "Der Exportordner wurde nicht gefunden: $Quelle" }

$infoDatei = Join-Path $Quelle 'export.json'
$info = $null
if (Test-Path -LiteralPath $infoDatei) {
    try { $info = Get-Content -LiteralPath $infoDatei -Raw -Encoding UTF8 | ConvertFrom-Json }
    catch { Stop-Here "export.json ist nicht lesbar: $($_.Exception.Message)" }
} else {
    Write-Warn 'export.json fehlt - der Ordner stammt nicht von export-pdh-vm.ps1. Pruefsummen sind nicht moeglich.'
}
$vmcx = @(Get-ChildItem -LiteralPath $Quelle -Recurse -File -Filter *.vmcx | Where-Object { $_.FullName -match '\\Virtual Machines\\' })
if ($vmcx.Count -ne 1) { Stop-Here ("Im Exportordner wurde " + $vmcx.Count + ' VM-Konfiguration gefunden, erwartet genau eine. Bitte den Ordner mit dem Zeitstempel angeben.') }
$vmcxPfad = $vmcx[0].FullName
$platten = @(Get-ChildItem -LiteralPath $Quelle -Recurse -File | Where-Object { $_.Extension -in @('.vhdx', '.vhd') })
if ($platten.Count -eq 0) { Stop-Here 'Im Export liegt keine virtuelle Platte.' }

$quellName = ''
$quellVersion = ''
$quellZeit = ''
if ($info) {
    if ($info.PSObject.Properties['Name']) { $quellName = [string]$info.Name }
    if ($info.PSObject.Properties['PdhVersion']) { $quellVersion = [string]$info.PdhVersion }
    if ($info.PSObject.Properties['Zeit']) { $quellZeit = [string]$info.Zeit }
}
if ($quellName -eq '') { $quellName = Split-Path -Leaf (Split-Path -Parent $vmcxPfad | Split-Path -Parent) }
Write-Info 'Export'
Write-Host "  VM im Export        : $quellName"
if ($quellZeit -ne '') { Write-Host "  Exportiert am       : $quellZeit" }
if ($quellVersion -ne '') { Write-Host "  PDH-Version         : $quellVersion" }

# Dateigroessen immer pruefen, Pruefsummen wenn moeglich
$bedarf = [int64]0
if ($info -and $info.PSObject.Properties['Platten']) {
    foreach ($p in @($info.Platten)) {
        $pfad = Join-Path $Quelle ([string]$p.Datei)
        if (-not (Test-Path -LiteralPath $pfad)) { Stop-Here "Laut export.json fehlt die Platte: $($p.Datei)" }
        $len = (Get-Item -LiteralPath $pfad).Length
        if ($len -ne [int64]$p.Groesse) { Stop-Here "Die Groesse von $($p.Datei) stimmt nicht (erwartet $($p.Groesse), vorhanden $len). Der Export ist unvollstaendig oder beschaedigt." }
    }
    Write-Ok 'Dateigroessen stimmen mit export.json ueberein.'
}
foreach ($f in $platten) { $bedarf += [int64]$f.Length }

# ---- 3. Speicherort, Name, Platz -------------------------------------------------------
if (-not $VmPfad) { $VmPfad = Ask 'Ordner fuer die VM und ihre virtuelle Platte auf diesem Server' ($vmHost.VirtualMachinePath) }
$VmPfad = $VmPfad.Trim('"').TrimEnd('\')
if (-not (Test-Path -LiteralPath $VmPfad)) {
    if (AskYesNo "Der Ordner '$VmPfad' existiert nicht. Anlegen" $true) { New-Item -ItemType Directory -Path $VmPfad | Out-Null } else { Stop-Here 'Abgebrochen.' }
}
$frei = Get-FreeBytes $VmPfad
$bedarfMit = [int64]($bedarf * 1.1)
if ($null -ne $frei -and $frei -lt $bedarfMit) {
    Stop-Here ('Zu wenig Platz in ' + $VmPfad + ': frei ' + (Format-GB $frei) + ', gebraucht mindestens ' + (Format-GB $bedarfMit) + ' (Platten + 10 %). Es wird nichts veraendert.')
}

if (-not $NeuerName) { $NeuerName = Ask 'Name der VM auf diesem Server' $quellName }
if ($NeuerName -notmatch '^[A-Za-z0-9][A-Za-z0-9 ._-]{0,62}$') { Stop-Here 'Der Name darf nur Buchstaben, Ziffern, Leerzeichen, Punkt, Strich und Unterstrich enthalten.' }
if (Get-VM -Name $NeuerName -ErrorAction SilentlyContinue) { Stop-Here "Es gibt hier schon eine VM mit dem Namen '$NeuerName'. Anderen Namen mit -NeuerName waehlen. Es wird nichts veraendert." }
$zielOrdner = Join-Path $VmPfad $NeuerName
if (Test-Path -LiteralPath $zielOrdner) { Stop-Here "Der Ordner '$zielOrdner' existiert schon. Es wird nichts ueberschrieben - anderen Namen oder Ordner waehlen." }

# ---- 4. Netzwerk und Adresse -----------------------------------------------------------
$switches = @(Get-VMSwitch -ErrorAction SilentlyContinue)
if (-not $SwitchName) {
    Write-Host ''
    Write-Host '    Netzwerk der VM (die Karte bleibt zunaechst abgehaengt):'
    $i = 1
    foreach ($s in $switches) { Write-Host ("      {0}) {1} ({2})" -f $i, $s.Name, $s.SwitchType); $i++ }
    if ($switches.Count -eq 0) { Stop-Here 'Auf diesem Server gibt es keinen virtuellen Switch. Zuerst einen anlegen (Hyper-V-Manager > Manager fuer virtuelle Switches).' }
    $wahl = AskInt 'Auswahl' 1 1 $switches.Count
    $SwitchName = $switches[$wahl - 1].Name
}
if (-not ($switches | Where-Object { $_.Name -eq $SwitchName })) { Stop-Here "Den Switch '$SwitchName' gibt es nicht." }

if ($Adresse -eq '') {
    Write-Host ''
    Write-Host '    Welche Adresse soll die VM haben?'
    Write-Host '      alt = dieselbe wie vorher (nur wenn die alte VM AUS ist und bleibt)'
    Write-Host '      neu = eine neue Adresse (du aenderst sie in der VM)'
    $Adresse = Ask 'Adresse alt oder neu' 'neu'
    if ($Adresse -notin @('alt', 'neu')) { Stop-Here "Bitte 'alt' oder 'neu' angeben." }
}

# ---- 5. Zusammenfassung ----------------------------------------------------------------
Write-Host ''
Write-Info 'Zusammenfassung'
Write-Host "  Quelle              : $Quelle"
Write-Host "  Neue VM             : $NeuerName (Kopie mit neuer Kennung, der Export bleibt unveraendert)"
Write-Host "  Speicherort         : $zielOrdner"
Write-Host ('  Platz               : ' + (Format-GB $bedarf) + ' werden kopiert' + $(if ($null -ne $frei) { ', frei ' + (Format-GB $frei) } else { '' }))
Write-Host "  Switch              : $SwitchName (die Karte wird zuerst abgehaengt)"
Write-Host "  Adresse             : $Adresse"
if ($info -and -not $OhnePruefsumme) { Write-Host '  Pruefsummen         : werden vor dem Einspielen geprueft (dauert)' }
Write-Host '  Automatischer Start : nicht mit dem Host'
Write-Host ''
if ($Plan) { Write-Ok 'Planmodus: es wurde nichts veraendert.'; exit 0 }
if (-not $Yes -and -not (AskYesNo 'So einspielen' $false)) { Write-Host 'Abgebrochen, nichts veraendert.'; exit 0 }

# ---- 6. Pruefsummen --------------------------------------------------------------------
if ($info -and -not $OhnePruefsumme -and $info.PSObject.Properties['Platten']) {
    Write-Info 'Pruefsummen pruefen'
    foreach ($p in @($info.Platten)) {
        $pfad = Join-Path $Quelle ([string]$p.Datei)
        Write-Host "    $($p.Datei) ..."
        $h = (Get-FileHash -LiteralPath $pfad -Algorithm SHA256).Hash
        if ($h -ne [string]$p.Sha256) { Stop-Here "Die Pruefsumme von $($p.Datei) stimmt nicht. Der Export ist beschaedigt - nichts wurde eingespielt." }
    }
    Write-Ok 'Pruefsummen stimmen.'
}

# ---- 7. Importieren --------------------------------------------------------------------
$vm = $null
try {
    Write-Info 'Kompatibilitaet pruefen'
    $vhdZiel = Join-Path $zielOrdner 'Virtual Hard Disks'
    $bericht = Compare-VM -Copy -Path $vmcxPfad -VirtualMachinePath $zielOrdner -VhdDestinationPath $vhdZiel `
        -SnapshotFilePath (Join-Path $zielOrdner 'Snapshots') -SmartPagingFilePath $zielOrdner -GenerateNewId
    # Die Karten werden abgehaengt; ein nicht vorhandener Switch ist deshalb kein Hindernis (Code 33012).
    foreach ($na in @($bericht.VM.NetworkAdapters)) { Disconnect-VMNetworkAdapter -VMNetworkAdapter $na }
    $offen = @($bericht.Incompatibilities | Where-Object { $_.MessageID -ne 33012 })
    if ($offen.Count -gt 0) {
        foreach ($o in $offen) { Write-Host ("    Problem: " + $o.Message) -ForegroundColor Red }
        Stop-Here 'Der Export ist auf diesem Server nicht einspielbar (siehe oben). Es wurde nichts angelegt.'
    }
    Write-Info 'VM einspielen (Platten werden kopiert)'
    $vm = Import-VM -CompatibilityReport $bericht
    if ($vm.Name -ne $NeuerName) { Rename-VM -VM $vm -NewName $NeuerName; $vm = Get-VM -Name $NeuerName }
    Set-VM -VM $vm -AutomaticStartAction Nothing
    Get-VMNetworkAdapter -VM $vm | Disconnect-VMNetworkAdapter
    Write-Ok "VM '$NeuerName' ist eingespielt, die Netzwerkkarte ist abgehaengt."
} catch {
    Write-Host "FEHLER beim Einspielen: $($_.Exception.Message)" -ForegroundColor Red
    Write-Host "Ein halb angelegter Ordner '$zielOrdner' bleibt stehen und wird NICHT automatisch geloescht. Pruefen mit Get-VM '$NeuerName'; mit Remove-VM entfernen und den Ordner von Hand loeschen." -ForegroundColor Yellow
    exit 1
}

# ---- 8. Adresse ------------------------------------------------------------------------
$karten = @()
if ($info -and $info.PSObject.Properties['Netzwerk']) { $karten = @($info.Netzwerk) }
$neueKarten = @(Get-VMNetworkAdapter -VM $vm)

if ($Adresse -eq 'alt') {
    # Gleiche MAC wie vorher, damit netplan (match: macaddress) die Karte wiederfindet.
    if ($karten.Count -eq $neueKarten.Count -and $karten.Count -gt 0) {
        for ($k = 0; $k -lt $karten.Count; $k++) {
            $mac = [string]$karten[$k].Mac
            if ($mac -match '^[0-9A-Fa-f]{12}$') {
                try { Set-VMNetworkAdapter -VMNetworkAdapter $neueKarten[$k] -StaticMacAddress $mac } catch { Write-Warn "MAC $mac konnte nicht gesetzt werden: $($_.Exception.Message)" }
            }
        }
        Write-Ok 'Die MAC-Adressen der alten VM wurden uebernommen.'
    } else {
        Write-Warn 'Die MAC-Adressen der alten VM sind nicht bekannt. Passt netplan in der VM auf die MAC (match: macaddress), die Adresse in der VM pruefen.'
    }
} else {
    Write-Warn 'Die Karte hat eine neue MAC-Adresse. Passt netplan in der VM auf die alte MAC (match: macaddress), muss das dort angepasst werden.'
}

Write-Host ''
Write-Info 'Start ohne Netz'
if (AskYesNo "VM '$NeuerName' jetzt OHNE Netzwerk starten" $true) {
    Start-VM -VM $vm
    Write-Ok "VM gestartet. Konsole: vmconnect.exe localhost '$NeuerName'"
} else {
    Write-Host "    VM bleibt aus. Starten mit: Start-VM -Name '$NeuerName'"
}

$verbinden = $false
if ($Adresse -eq 'alt') {
    Write-Host ''
    Write-Warn 'Adresse ALT: Laeuft die alte VM (oder ein anderer Rechner mit dieser Adresse) noch, gibt es einen Adresskonflikt, und zwei Server sprechen mit denselben Systemen (Cloudflare-Tunnel, Mail, SSO).'
    if (AskYesNo 'Ist die alte VM sicher AUS (und bleibt es)' $false) { $verbinden = $true }
} else {
    Write-Host ''
    Write-Info 'Adresse neu: in der VM aendern'
    Write-Host @"
  1. In der VM (Konsole oder Hyper-V-Verbindung) anmelden.
  2. Im PDH-Programmordner:  sudo bash scripts/pdh-static-ip.sh --ip <Adresse>/<Praefix> --gw <Gateway> --dns <DNS>
     (testet mit netplan try und nimmt die Aenderung nach 120 Sekunden ohne Bestaetigung zurueck)
     oder die Datei in /etc/netplan/*.yaml bearbeiten und  sudo netplan apply  ausfuehren.
  3. Ist das PDH erreichbar, geht es auch in der Oberflaeche: Netzwerk > Karte "Dieser Server" (IP-Adressen).
  4. Danach hier die Karte verbinden.
"@
    if (AskYesNo 'Neue Adresse ist in der VM eingestellt - Karte jetzt verbinden' $false) { $verbinden = $true }
}
if ($verbinden) {
    Get-VMNetworkAdapter -VM $vm | Connect-VMNetworkAdapter -SwitchName $SwitchName
    Write-Ok "Die Netzwerkkarte ist mit '$SwitchName' verbunden."
} else {
    Write-Host "    Die Karte bleibt abgehaengt. Spaeter verbinden: Get-VMNetworkAdapter -VMName '$NeuerName' | Connect-VMNetworkAdapter -SwitchName '$SwitchName'"
}

# ---- 9. Checkliste ---------------------------------------------------------------------
Write-Host ''
Write-Info 'Checkliste nach dem Einspielen (in der VM bzw. im Browser)'
Write-Host @"
  [ ] /health des PDH meldet "ok" (http://<Adresse>:8090/health) und die erwartete Version
  [ ] Es laeuft nur EIN Cloudflare-Tunnel-Connector: cloudflared auf der alten Maschine ist gestoppt
      (sudo systemctl stop cloudflared  auf der alten VM, solange sie noch laeuft)
  [ ] Nextcloud antwortet: https://<Nextcloud-Adresse>/status.php
  [ ] Zwischenspeicher (Valkey): Server-Einstellungen > Zwischenspeicher zeigt "laeuft" (falls genutzt)
  [ ] Die Freigabe fuer Sicherung/Spiegel (z. B. MiniWin) ist erreichbar: mount | grep sicherung
  [ ] Firewall:  sudo ufw status  zeigt die erwarteten Regeln
  [ ] Ausfallschutz: Server-Einstellungen > Ausfallschutz zeigt einen erfolgreichen Lauf
  [ ] Uhrzeit und Zeitzone stimmen:  timedatectl
  [ ] Alte VM erst loeschen, wenn der neue Server mindestens einen Tag sauber gelaufen ist
"@
