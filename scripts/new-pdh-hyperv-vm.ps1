<#
.SYNOPSIS
  Legt eine Hyper-V-VM fuer das PDH an (Ubuntu, Generation 2) und fragt die wichtigen Werte ab.

.DESCRIPTION
  Gedacht fuer die Probe der Neuinstallation von 10.10.0.202 und fuer spaetere Produktiv-VMs.
  Das Skript prueft Host, Speicherplatz, Arbeitsspeicher und ISO, fragt Name, Groesse, Netzwerk usw.,
  zeigt eine Zusammenfassung und legt erst nach Bestaetigung etwas an. Es loescht und ueberschreibt nichts.

  Aufruf (PowerShell als Administrator):
    powershell -ExecutionPolicy Bypass -File .\new-pdh-hyperv-vm.ps1
    powershell -ExecutionPolicy Bypass -File .\new-pdh-hyperv-vm.ps1 -Plan     nur anzeigen, nichts anlegen

  Alle Werte lassen sich auch als Parameter uebergeben (dann wird nicht gefragt), z. B.:
    .\new-pdh-hyperv-vm.ps1 -Name PDH-Probe -IsoPath D:\iso\ubuntu-26.04-live-server-amd64.iso `
        -DiskGB 300 -MemoryGB 16 -CpuCount 4 -SwitchName 'PDH-Probe-isoliert' -Yes

  Nach dem Anlegen: VM starten, Ubuntu installieren (Server, OpenSSH, feste IP), dann die
  Erstinstallation oder die Wiederherstellung (scripts/pdh-restore.sh) ausfuehren.
#>
[CmdletBinding()]
param(
    [string]$Name,
    [string]$IsoPath,
    [string]$VmPath,
    [int]$DiskGB = 0,
    [int]$MemoryGB = 0,
    [int]$CpuCount = 0,
    [string]$SwitchName,
    [int]$VlanId = -1,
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

# ---- 1. Voraussetzungen -------------------------------------------------------------
$id = [Security.Principal.WindowsIdentity]::GetCurrent()
if (-not (New-Object Security.Principal.WindowsPrincipal($id)).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Stop-Here 'Bitte PowerShell als Administrator starten (Rechtsklick > Als Administrator ausfuehren).'
}
if (-not (Get-Command Get-VMHost -ErrorAction SilentlyContinue)) {
    Stop-Here 'Das Hyper-V-PowerShell-Modul fehlt. Hyper-V aktivieren: Windows-Features > Hyper-V (inkl. Verwaltungstools), danach neu starten.'
}
try { $vmHost = Get-VMHost } catch { Stop-Here "Hyper-V ist nicht erreichbar: $($_.Exception.Message)" }

$hostRamGB = [math]::Round((Get-CimInstance Win32_ComputerSystem).TotalPhysicalMemory / 1GB)
$hostCpu = (Get-CimInstance Win32_ComputerSystem).NumberOfLogicalProcessors
Write-Info "Hyper-V-Host: $env:COMPUTERNAME, $hostRamGB GB RAM, $hostCpu Prozessoren"
$freeRam = [math]::Round((Get-CimInstance Win32_OperatingSystem).FreePhysicalMemory / 1MB, 1)
Write-Host "    Davon frei: $freeRam GB"

# ---- 2. Name ------------------------------------------------------------------------
if (-not $Name) { $Name = Ask 'Name der VM' 'PDH-Probe' }
if ($Name -notmatch '^[A-Za-z0-9][A-Za-z0-9 ._-]{0,62}$') { Stop-Here 'Der Name darf nur Buchstaben, Ziffern, Leerzeichen, Punkt, Strich und Unterstrich enthalten.' }
if (Get-VM -Name $Name -ErrorAction SilentlyContinue) { Stop-Here "Es gibt schon eine VM mit dem Namen '$Name'. Es wird nichts veraendert." }

# ---- 3. ISO -------------------------------------------------------------------------
if (-not $IsoPath) {
    Write-Host '    Das Ubuntu-ISO (Server, 26.04 LTS wie der Testverbund) vorher herunterladen: https://ubuntu.com/download/server'
    $IsoPath = Ask 'Pfad zum Ubuntu-ISO' ''
}
$IsoPath = $IsoPath.Trim('"')
if (-not (Test-Path -LiteralPath $IsoPath -PathType Leaf)) { Stop-Here "Das ISO wurde nicht gefunden: $IsoPath" }
if ($IsoPath -notmatch '\.iso$') { Stop-Here 'Die Datei muss auf .iso enden.' }
if ($IsoPath -notmatch 'ubuntu|debian') { Write-Warn 'Der Dateiname sieht nicht nach Ubuntu oder Debian aus - Secure Boot kann dann scheitern.' }

# ---- 4. Speicherort und Plattengroesse -----------------------------------------------
if (-not $VmPath) { $VmPath = Ask 'Ordner fuer die VM und die virtuelle Platte' ($vmHost.VirtualMachinePath) }
if (-not (Test-Path -LiteralPath $VmPath)) {
    if (AskYesNo "Der Ordner '$VmPath' existiert nicht. Anlegen" $true) { New-Item -ItemType Directory -Path $VmPath | Out-Null } else { Stop-Here 'Abgebrochen.' }
}
$drive = (Get-Item -LiteralPath $VmPath).PSDrive
$freeGB = 0
if ($drive -and $null -ne $drive.Free) { $freeGB = [math]::Floor($drive.Free / 1GB) }
Write-Host "    Frei auf ${drive}: $freeGB GB"

if ($DiskGB -le 0) { $DiskGB = AskInt 'Groesse der virtuellen Platte in GB (202 belegt heute ca. 139 GB; mindestens 200 empfohlen)' 300 40 4000 }
if ($DiskGB -gt $freeGB) { Write-Warn "Die Platte waechst dynamisch. Sie darf aber den freien Platz ($freeGB GB) nicht ueberschreiten." }
if ($DiskGB -lt 200) { Write-Warn 'Fuer die Probe mit den Daten von 202 sind 200 GB oder mehr sinnvoll.' }

# ---- 5. Arbeitsspeicher und Prozessoren ----------------------------------------------
if ($MemoryGB -le 0) { $MemoryGB = AskInt 'Arbeitsspeicher in GB (fest zugewiesen; 202 hat 15 GB)' 12 2 ([math]::Max(2, $hostRamGB - 4)) }
if ($MemoryGB -gt ($hostRamGB - 4)) { Write-Warn 'Das laesst dem Host weniger als 4 GB. Besser kleiner waehlen.' }
if ($MemoryGB -gt $freeRam) { Write-Warn "Zur Zeit sind nur $freeRam GB frei. Die VM startet nur, wenn der Speicher beim Start frei ist." }
if ($CpuCount -le 0) { $CpuCount = AskInt 'Anzahl virtueller Prozessoren (202 hat 4)' 4 1 ([math]::Max(1, $hostCpu)) }

# ---- 6. Netzwerk --------------------------------------------------------------------
$switches = @(Get-VMSwitch -ErrorAction SilentlyContinue)
if (-not $SwitchName) {
    Write-Host ''
    Write-Host '    Netzwerk der VM:'
    $i = 1
    foreach ($s in $switches) { Write-Host ("      {0}) vorhandener Switch: {1} ({2})" -f $i, $s.Name, $s.SwitchType); $i++ }
    $optInt = $i
    $optPriv = $i + 1
    Write-Host ("      {0}) NEU: interner Switch 'PDH-Probe-intern' (die VM erreicht nur diesen Rechner, z. B. die Freigabe mit den Daten; sonst kein Netz)" -f $optInt)
    Write-Host ("      {0}) NEU: privater Switch 'PDH-Probe-isoliert' (die VM erreicht gar nichts, auch diesen Rechner nicht)" -f $optPriv)
    Write-Host '    Hinweis: Ein Switch mit Verbindung zum Firmennetz erlaubt der VM, echte Mails zu senden und echte Systeme'
    Write-Host '    (UniFi, SSO, Nextcloud, Cloudflare) anzusprechen, sobald eine Kopie von 202 darin laeuft.'
    $wahl = AskInt 'Auswahl' $optInt 1 $optPriv
    if ($wahl -eq $optInt) { $SwitchName = 'PDH-Probe-intern' }
    elseif ($wahl -eq $optPriv) { $SwitchName = 'PDH-Probe-isoliert' }
    else { $SwitchName = $switches[$wahl - 1].Name }
}
$HostIp = '192.168.77.1'
$VmIp = '192.168.77.2'
$existing = @($switches | Where-Object { $_.Name -eq $SwitchName }) | Select-Object -First 1
$createSwitch = ($null -eq $existing)
$netType = 'Private'
if ($createSwitch -and $SwitchName -match 'intern$') { $netType = 'Internal' }
if ($existing) { $netType = [string]$existing.SwitchType }
if ($existing -and $netType -eq 'External') {
    Write-Warn "Der Switch '$SwitchName' ist nicht isoliert ($netType). Vor dem ersten Start einer Kopie von 202 die Anbindungen (Mail, UniFi, SSO, Nextcloud-Abgleich, Tunnel) ausschalten."
}
if ($VlanId -lt 0) {
    $VlanId = 0
    if ($existing -and $netType -eq 'External') {
        if (AskYesNo 'Soll die VM in ein VLAN?' $false) { $VlanId = AskInt 'VLAN-ID' 1 1 4094 }
    }
}

# ---- 7. Zusammenfassung ---------------------------------------------------------------
$vhdx = Join-Path $VmPath "$Name\$Name.vhdx"
Write-Host ''
Write-Info 'Zusammenfassung'
Write-Host "  Name                : $Name"
Write-Host "  Generation          : 2 (UEFI), Secure Boot mit Vorlage 'Microsoft UEFI-Zertifizierungsstelle'"
Write-Host "  Arbeitsspeicher     : $MemoryGB GB fest (kein dynamischer Speicher)"
Write-Host "  Prozessoren         : $CpuCount"
Write-Host "  Virtuelle Platte    : $DiskGB GB dynamisch, $vhdx"
if ($createSwitch -and $netType -eq 'Internal') { $swText = "$SwitchName (wird neu angelegt, intern: dieser Rechner $HostIp, VM $VmIp)" }
elseif ($createSwitch) { $swText = "$SwitchName (wird neu angelegt, privat)" } else { $swText = "$SwitchName ($netType)" }
Write-Host "  Netzwerk            : $swText"
if ($VlanId -gt 0) { Write-Host "  VLAN                : $VlanId" }
Write-Host "  Installationsmedium : $IsoPath"
Write-Host '  Pruefpunkte         : aus (fuer die Datenbank keine Snapshots verwenden)'
Write-Host '  Zeit-Synchronisation: Hyper-V-Dienst aus (in der VM laeuft NTP)'
Write-Host '  Automatischer Start : nicht mit dem Host'
Write-Host ''
if ($Plan) { Write-Ok 'Planmodus: es wurde nichts angelegt.'; exit 0 }
if (-not $Yes -and -not (AskYesNo 'So anlegen' $false)) { Write-Host 'Abgebrochen, nichts angelegt.'; exit 0 }

# ---- 8. Anlegen ----------------------------------------------------------------------
try {
    if ($createSwitch) {
        if ($netType -eq 'Internal') {
            Write-Info "Internen Switch '$SwitchName' anlegen (dieser Rechner: $HostIp)"
            New-VMSwitch -Name $SwitchName -SwitchType Internal | Out-Null
            $nic = "vEthernet ($SwitchName)"
            Start-Sleep -Seconds 3
            New-NetIPAddress -InterfaceAlias $nic -IPAddress $HostIp -PrefixLength 24 | Out-Null
            try { Set-NetConnectionProfile -InterfaceAlias $nic -NetworkCategory Private -ErrorAction Stop } catch { Write-Warn "Netzwerkprofil von '$nic' bitte auf 'Privat' stellen, sonst blockt die Windows-Firewall die Freigabe." }
        } else {
            Write-Info "Privaten Switch '$SwitchName' anlegen"
            New-VMSwitch -Name $SwitchName -SwitchType Private | Out-Null
        }
    }
    Write-Info 'VM anlegen'
    New-VM -Name $Name -Generation 2 -MemoryStartupBytes ($MemoryGB * 1GB) -NewVHDPath $vhdx -NewVHDSizeBytes ($DiskGB * 1GB) -Path $VmPath -SwitchName $SwitchName | Out-Null
    Set-VM -Name $Name -StaticMemory -ProcessorCount $CpuCount -CheckpointType Disabled -AutomaticStartAction Nothing -AutomaticStopAction ShutDown
    Set-VMFirmware -VMName $Name -EnableSecureBoot On -SecureBootTemplate 'MicrosoftUEFICertificateAuthority'
    Get-VMIntegrationService -VMName $Name | Where-Object { $_.Name -match 'Zeit|Time' } | Disable-VMIntegrationService
    if ($VlanId -gt 0) { Set-VMNetworkAdapterVlan -VMName $Name -Access -VlanId $VlanId }

    Write-Info 'ISO einlegen und Startreihenfolge setzen'
    Add-VMDvdDrive -VMName $Name -Path $IsoPath
    $dvd = Get-VMDvdDrive -VMName $Name | Select-Object -First 1
    Set-VMFirmware -VMName $Name -FirstBootDevice $dvd
    Write-Ok "VM '$Name' ist angelegt, aber noch nicht gestartet."
    if ($netType -eq 'Internal') {
        Write-Host ''
        Write-Info 'In der VM nach der Installation (Netzwerk und Freigabe):'
        Write-Host "  Adresse der VM : $VmIp/24, kein Gateway, kein DNS (Netplan mit match: macaddress)"
        Write-Host "  Dieser Rechner : $HostIp, Freigabe z. B. //$HostIp/pdh-nas-sync"
        Write-Host "  Einhaengen     : sudo mount -t cifs //$HostIp/pdh-nas-sync /mnt/sicherung -o credentials=/root/.pdhsync/cred,vers=3.0,ro"
    }
} catch {
    Write-Host "FEHLER beim Anlegen: $($_.Exception.Message)" -ForegroundColor Red
    Write-Host "Die VM '$Name' ist moeglicherweise halb angelegt. Pruefen mit Get-VM; mit Remove-VM '$Name' entfernen (die Platte danach von Hand loeschen)." -ForegroundColor Yellow
    exit 1
}

Write-Host ''
Write-Info 'Naechste Schritte'
Write-Host @"
  1. VM starten:   Start-VM -Name '$Name'      Konsole: vmconnect.exe localhost '$Name'
  2. Ubuntu Server installieren: OpenSSH-Server anhaken, feste IP (nicht die von 10.10.0.202 vergeben, solange 202 laeuft).
  3. Nach der Installation das ISO auswerfen:  Get-VMDvdDrive -VMName '$Name' | Remove-VMDvdDrive
  4. Probe mit Daten von 202: scripts/pdh-restore.sh (siehe Kopfzeile dort). Bei einer Kopie der echten Daten
     Mail, UniFi, SSO, Nextcloud-Abgleich und Tunnel vor dem ersten Dienststart ausschalten.
"@
