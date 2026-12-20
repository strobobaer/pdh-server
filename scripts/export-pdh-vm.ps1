<#
.SYNOPSIS
  Sichert die PDH-VM (Hyper-V) auf ein externes Laufwerk, z. B. ein USB-Laufwerk.

.DESCRIPTION
  Das Skript exportiert die ganze VM samt virtueller Platte nach
    <Ziel>\<Name>\<Zeitstempel>\
  schreibt dort eine Datei export.json (Name, Zeit, PDH-Version, Pruefsummen) und prueft danach
  die Dateigroessen. Auf dem anderen Hyper-V-Server wird die VM mit import-pdh-vm.ps1 eingespielt.

  Es laeuft nur von Hand, es gibt keine Aufgabenplanung. Es loescht nichts ausser eigenen aelteren
  Exporten desselben Namens im Ziel (die Pfade werden vorher angezeigt, Vorgabe: die letzten 2 bleiben).

  WICHTIG: Ein Export enthaelt alle Daten und Schluessel des PDH. Das Laufwerk muss mit BitLocker
  verschluesselt sein (Laufwerk > Rechtsklick > BitLocker aktivieren) und gehoert nach dem Export
  an einen sicheren Ort.

  Aufruf (PowerShell als Administrator):
    powershell -ExecutionPolicy Bypass -File .\export-pdh-vm.ps1
    powershell -ExecutionPolicy Bypass -File .\export-pdh-vm.ps1 -Plan      nur anzeigen, nichts tun

  Fuer einen Umzug die VM vorher herunterfahren lassen (-Gestoppt). Ein Export der laufenden VM geht
  nur, wenn die VM Produktionskontrollpunkte nutzt (Set-VM -CheckpointType Production).

  Beispiel:
    .\export-pdh-vm.ps1 -Name pipi -Ziel E:\PDH-VM -Gestoppt -Yes
#>
[CmdletBinding()]
param(
    [string]$Name,
    [string]$Ziel,
    [switch]$Gestoppt,
    [int]$Behalten = 2,
    [switch]$NachherStarten,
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
try { $null = Get-VMHost } catch { Stop-Here "Hyper-V ist nicht erreichbar: $($_.Exception.Message)" }
if ($Behalten -lt 1) { Stop-Here 'Behalten muss mindestens 1 sein.' }

# ---- 2. VM und Ziel -----------------------------------------------------------------
if (-not $Name) {
    $namen = @(Get-VM | Select-Object -ExpandProperty Name)
    if ($namen.Count -gt 0) { Write-Host ('    Vorhandene VMs: ' + ($namen -join ', ')) }
    $Name = Ask 'Name der VM' 'pipi'
}
$vm = Get-VM -Name $Name -ErrorAction SilentlyContinue
if (-not $vm) { Stop-Here "Es gibt keine VM mit dem Namen '$Name'." }
if (@($vm).Count -gt 1) { Stop-Here "Der Name '$Name' ist nicht eindeutig." }

if (-not $Ziel) { $Ziel = Ask 'Zielordner auf dem USB-Laufwerk (z. B. E:\PDH-VM)' '' }
$Ziel = $Ziel.Trim('"').TrimEnd('\')
if ($Ziel -eq '') { Stop-Here 'Es wurde kein Zielordner angegeben.' }
if (-not (Test-Path -LiteralPath $Ziel -PathType Container)) {
    if (AskYesNo "Der Ordner '$Ziel' existiert nicht. Anlegen" $true) {
        New-Item -ItemType Directory -Path $Ziel | Out-Null
    } else { Stop-Here 'Abgebrochen.' }
}
# Beschreibbar? Nur eine eigene, kurzlebige Pruefdatei.
$probe = Join-Path $Ziel ('.pdh-schreibtest-' + [guid]::NewGuid().ToString('N') + '.tmp')
try { Set-Content -LiteralPath $probe -Value 'x'; Remove-Item -LiteralPath $probe -Force }
catch { Stop-Here "In '$Ziel' kann nicht geschrieben werden: $($_.Exception.Message)" }

# Groesse der virtuellen Platten und freier Platz (Platten + 10 %)
$quellPlatten = @()
$bedarf = [int64]0
foreach ($hd in @(Get-VMHardDiskDrive -VMName $Name)) {
    $vhd = Get-VHD -Path $hd.Path
    $quellPlatten += [pscustomobject]@{ Pfad = $hd.Path; Groesse = [int64]$vhd.FileSize }
    $bedarf += [int64]$vhd.FileSize
}
if ($quellPlatten.Count -eq 0) { Stop-Here "Die VM '$Name' hat keine virtuelle Platte." }
$bedarfMit = [int64]($bedarf * 1.1)
$frei = Get-FreeBytes $Ziel
if ($null -ne $frei -and $frei -lt $bedarfMit) {
    Stop-Here ("Zu wenig Platz in '$Ziel': frei " + (Format-GB $frei) + ", gebraucht mindestens " + (Format-GB $bedarfMit) + ' (Platten + 10 %). Es wird nichts veraendert.')
}
if ($null -eq $frei) { Write-Warn 'Der freie Platz im Ziel laesst sich nicht ermitteln (Netzpfad?). Bitte selbst pruefen.' }

# Laeuft die VM? Dann Live-Export nur mit Produktionskontrollpunkt.
$laeuft = ($vm.State -ne 'Off')
if ($laeuft -and -not $Gestoppt) {
    $cp = [string]$vm.CheckpointType
    if ($cp -notin @('Production', 'ProductionOnly')) {
        Stop-Here ("Die VM laeuft und nutzt '$cp' als Kontrollpunkt-Art. Ein Export der laufenden VM ist nur mit Produktionskontrollpunkten sicher " +
            "(Set-VM -Name '$Name' -CheckpointType Production). Fuer einen Umzug besser mit -Gestoppt exportieren (die VM wird vorher heruntergefahren).")
    }
    Write-Warn 'Live-Export: Die Datenbank wird ueber einen Produktionskontrollpunkt gesichert. Fuer einen Umzug lieber mit -Gestoppt.'
}

$zeit = Get-Date
$stempel = $zeit.ToString('yyyyMMdd-HHmmss')
$basis = Join-Path $Ziel $Name
$exportDir = Join-Path $basis $stempel

# ---- 3. Zusammenfassung ---------------------------------------------------------------
Write-Host ''
Write-Info 'Zusammenfassung'
Write-Host "  VM                  : $Name (Zustand: $($vm.State))"
Write-Host ("  Platten             : " + $quellPlatten.Count + ', zusammen ' + (Format-GB $bedarf))
Write-Host "  Exportordner        : $exportDir"
if ($null -ne $frei) { Write-Host ('  Frei im Ziel        : ' + (Format-GB $frei)) }
if ($Gestoppt -and $laeuft) { Write-Host '  Vorher              : die VM wird heruntergefahren (Gast-Herunterfahren, bis zu 10 Minuten)' }
elseif ($Gestoppt) { Write-Host '  Vorher              : die VM ist schon aus' }
else { Write-Host '  Vorher              : die VM laeuft weiter (Live-Export)' }
Write-Host "  Alte Exporte        : die neuesten $Behalten bleiben, aeltere eigene werden nach Anzeige geloescht"
Write-Host '  Sicherheit          : Der Export enthaelt alle Daten und Schluessel. Laufwerk mit BitLocker verschluesseln!'
Write-Host ''
if ($Plan) { Write-Ok 'Planmodus: es wurde nichts veraendert.'; exit 0 }
if (-not $Yes -and -not (AskYesNo 'Export starten' $false)) { Write-Host 'Abgebrochen, nichts veraendert.'; exit 0 }

# ---- 4. Version und Netzwerkkarten merken (solange die VM laeuft) ------------------------
$pdhVersion = ''
if ($laeuft) {
    try {
        $ips = @(Get-VMNetworkAdapter -VMName $Name | ForEach-Object { $_.IPAddresses } | Where-Object { $_ -match '^\d+\.\d+\.\d+\.\d+$' })
        foreach ($ip in $ips) {
            try {
                $h = Invoke-RestMethod -Uri "http://${ip}:8090/health" -TimeoutSec 5
                if ($h -and $h.PSObject.Properties['version']) { $pdhVersion = [string]$h.version; break }
            } catch { }
        }
    } catch { }
}
if ($pdhVersion -eq '') { Write-Warn 'Die PDH-Version konnte nicht aus /health gelesen werden (VM aus oder nicht erreichbar). Das ist nur eine Angabe in export.json.' }
$karten = @()
foreach ($na in @(Get-VMNetworkAdapter -VMName $Name)) {
    $karten += [pscustomobject]@{ Name = [string]$na.Name; Mac = [string]$na.MacAddress }
}

# ---- 5. Herunterfahren ---------------------------------------------------------------
$warLaufend = $laeuft
try {
    if ($Gestoppt -and $laeuft) {
        Write-Info "VM '$Name' herunterfahren"
        Stop-VM -Name $Name -ErrorAction Stop
        $ende = (Get-Date).AddMinutes(10)
        while ((Get-VM -Name $Name).State -ne 'Off' -and (Get-Date) -lt $ende) { Start-Sleep -Seconds 3 }
        if ((Get-VM -Name $Name).State -ne 'Off') { Stop-Here 'Die VM ist nach 10 Minuten noch nicht aus. Es wurde nichts exportiert.' }
        Write-Ok 'VM ist aus.'
    }

    # ---- 6. Export -----------------------------------------------------------------------
    Write-Info "Exportiere nach $exportDir (das dauert je nach Groesse und Laufwerk)"
    New-Item -ItemType Directory -Path $exportDir -Force | Out-Null
    Export-VM -Name $Name -Path $exportDir
    Write-Ok 'Export fertig.'

    # ---- 7. Pruefen und export.json -------------------------------------------------------
    Write-Info 'Dateigroessen und Pruefsummen'
    $dateien = @()
    $exportiert = @(Get-ChildItem -LiteralPath $exportDir -Recurse -File -Include *.vhdx, *.vhd)
    if ($exportiert.Count -ne $quellPlatten.Count) { Stop-Here ("Es wurden " + $exportiert.Count + ' Platten exportiert, erwartet ' + $quellPlatten.Count + '. Der Export ist unvollstaendig.') }
    foreach ($f in $exportiert) {
        if ($f.Length -le 0) { Stop-Here "Die exportierte Datei ist leer: $($f.FullName)" }
        $soll = $quellPlatten | Where-Object { (Split-Path -Leaf $_.Pfad) -eq $f.Name } | Select-Object -First 1
        if ($soll -and $soll.Groesse -ne $f.Length) {
            if ($laeuft -and -not $Gestoppt) { Write-Warn "Groesse von $($f.Name) weicht ab (bei Live-Export moeglich): Quelle $($soll.Groesse), Export $($f.Length)." }
            else { Stop-Here "Groesse von $($f.Name) stimmt nicht: Quelle $($soll.Groesse), Export $($f.Length). Der Export ist unbrauchbar." }
        }
        Write-Host "    Pruefsumme von $($f.Name) ..."
        $hash = (Get-FileHash -LiteralPath $f.FullName -Algorithm SHA256).Hash
        $rel = $f.FullName.Substring($exportDir.Length).TrimStart('\')
        $dateien += [pscustomobject]@{ Datei = $rel; Groesse = [int64]$f.Length; Sha256 = $hash }
    }
    $info = [ordered]@{
        Name       = $Name
        Zeit       = $zeit.ToString('s')
        Rechner    = $env:COMPUTERNAME
        PdhVersion = $pdhVersion
        Gestoppt   = [bool]($Gestoppt -and $warLaufend)
        Netzwerk   = $karten
        Platten    = $dateien
    }
    $json = $info | ConvertTo-Json -Depth 5
    [System.IO.File]::WriteAllText((Join-Path $exportDir 'export.json'), $json, (New-Object System.Text.UTF8Encoding($false)))
    [System.IO.File]::WriteAllText((Join-Path $basis 'letzte-vm-sicherung.txt'), $zeit.ToString('yyyy-MM-dd HH:mm:ss'), (New-Object System.Text.UTF8Encoding($false)))
    Write-Ok "export.json und letzte-vm-sicherung.txt geschrieben ($basis)."
} catch {
    Write-Host "FEHLER beim Export: $($_.Exception.Message)" -ForegroundColor Red
    Write-Host "Der Exportordner '$exportDir' ist moeglicherweise unvollstaendig und wird NICHT automatisch geloescht. Von Hand pruefen und entfernen." -ForegroundColor Yellow
    if ($Gestoppt -and $warLaufend -and (Get-VM -Name $Name).State -eq 'Off') { Write-Warn "Die VM '$Name' ist noch aus. Starten mit: Start-VM -Name '$Name'" }
    exit 1
}

# ---- 8. Alte eigene Exporte aufraeumen ---------------------------------------------------
$alle = @(Get-ChildItem -LiteralPath $basis -Directory | Where-Object {
        $_.Name -match '^\d{8}-\d{6}$' -and (Test-Path -LiteralPath (Join-Path $_.FullName 'export.json'))
    } | Sort-Object Name -Descending)
$weg = @($alle | Select-Object -Skip $Behalten)
if ($weg.Count -gt 0) {
    Write-Host ''
    Write-Info "Aeltere eigene Exporte (es bleiben die neuesten $Behalten)"
    foreach ($w in $weg) { Write-Host "    wird geloescht: $($w.FullName)" }
    if ($Yes -or (AskYesNo 'Diese Ordner jetzt loeschen' $false)) {
        foreach ($w in $weg) {
            # Nur direkte Unterordner von <Ziel>\<Name>, nie etwas anderes.
            if ((Split-Path -Parent $w.FullName) -ne $basis) { Write-Warn "Uebersprungen: $($w.FullName)"; continue }
            Remove-Item -LiteralPath $w.FullName -Recurse -Force
            Write-Ok "geloescht: $($w.FullName)"
        }
    } else { Write-Host '    Nichts geloescht.' }
}

# ---- 9. VM wieder starten? -----------------------------------------------------------
if ($Gestoppt -and $warLaufend) {
    $start = [bool]$NachherStarten
    if (-not $Yes -and -not $NachherStarten) {
        $start = AskYesNo "VM '$Name' jetzt wieder starten (bei einem Umzug NEIN, sonst laufen zwei Server)" $false
    }
    if ($start) { Start-VM -Name $Name; Write-Ok "VM '$Name' gestartet." }
    else { Write-Host "    Die VM '$Name' bleibt aus. Starten mit: Start-VM -Name '$Name'" }
}

Write-Host ''
Write-Info 'Fertig'
Write-Host @"
  Export        : $exportDir
  Einspielen    : auf dem neuen Hyper-V-Server  .\import-pdh-vm.ps1 -Quelle '$exportDir'
  Sicherheit    : Das Laufwerk enthaelt alle Daten und Schluessel - BitLocker, sicher verwahren.
  Umzug         : Die alte VM erst starten, wenn feststeht, dass die neue nicht gebraucht wird.
                  Nie beide VMs mit derselben Adresse und demselben Cloudflare-Tunnel gleichzeitig betreiben.
"@
