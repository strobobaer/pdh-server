<#
.SYNOPSIS
  Richtet einen Windows Server nur fuer die PDH-VM (Hyper-V) und pdhnas (vier Freigaben) ein.

.DESCRIPTION
  Gedacht fuer den neuen Server (Windows Server, Testversion 180 Tage oder lizenziert), der nur die
  PDH-VM und pdhnas bereitstellt. Das Skript installiert Windows NICHT selbst.

  pdhnas = Ordner E:\pdhnas mit vier Unterordnern und gleichnamigen SMB-Freigaben:
    Datensicherung    Ausfallschutz des PDH (Benutzer pdhsync), hartes Kontingent (-DatensicherungGB, Vorgabe 500)
    Import_Export     Import-/Export-Verbindungen des PDH (Benutzer pdhsync)
    Daten             fuer die Anwender (lokale Gruppe PDH-Nutzer)
    Dokumentenablage  fuer die Anwender (lokale Gruppe PDH-Nutzer)
  Rechte: nur das genannte Konto (Aendern) und Administratoren (Vollzugriff); Jeder/Benutzer sind entfernt.
  Alle Freigaben: SMB 3 mit Verschluesselung, kein Gastzugriff, zugriffsbasierte Aufzaehlung.
  Die Mitglieder der Gruppe PDH-Nutzer traegst du selbst ein.

  Es prueft zuerst alles (Windows Server, Administrator, Laufwerke, Virtualisierung), zeigt dann einen Plan
  mit allen Aenderungen und aendert erst nach deiner Bestaetigung etwas. Was schon richtig eingestellt ist,
  wird nicht angefasst - ein zweiter Lauf aendert also nichts. Es loescht und entfernt nichts.

  Plattenaufteilung (bei der Windows-Installation): C: 150 GB System, D: 450 GB VM-Speicher,
  E: Rest (ca. 1,3 TB) fuer pdhnas (Datensicherung 500 GB hart begrenzt, der Rest fuer die anderen Freigaben).

  Aufruf (PowerShell als Administrator):
    powershell -ExecutionPolicy Bypass -File .\setup-pdh-server.ps1 -Plan     nur anzeigen, nichts aendern
    powershell -ExecutionPolicy Bypass -File .\setup-pdh-server.ps1           Plan zeigen, nach Bestaetigung einrichten
    powershell -ExecutionPolicy Bypass -File .\setup-pdh-server.ps1 -Yes      ohne Rueckfrage zum Plan

  Das Kennwort fuer den Benutzer pdhsync wird nur abgefragt, wenn der Benutzer noch fehlt (verdeckt, wird nie
  angezeigt oder gespeichert).

  Nach der Hyper-V-Rolle ist ein Neustart noetig. Danach das Skript noch einmal starten: Es setzt dann die
  Schritte fort, die Hyper-V brauchen (Pfade, Start der VM mit dem Server).
#>
[CmdletBinding()]
param(
    [string]$VmLaufwerk = 'D',
    [string]$NasLaufwerk = 'E',
    [string]$NasName = 'pdhnas',
    [string]$NutzerGruppe = 'PDH-Nutzer',
    [int]$DatensicherungGB = 500,
    [string]$SyncBenutzer = 'pdhsync',
    [string[]]$LanNetze = @('10.10.0.0/24', '10.10.10.0/24', '10.10.20.0/24'),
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

# ---- 1. Voraussetzungen -------------------------------------------------------------
$id = [Security.Principal.WindowsIdentity]::GetCurrent()
if (-not (New-Object Security.Principal.WindowsPrincipal($id)).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Stop-Here 'Bitte PowerShell als Administrator starten (Rechtsklick > Als Administrator ausfuehren).'
}
$os = Get-CimInstance Win32_OperatingSystem
if ([int]$os.ProductType -eq 1) {
    Stop-Here "Dies ist kein Windows Server ($($os.Caption)). Das Skript ist nur fuer Windows Server gedacht. Es wird nichts veraendert."
}
Write-Info "Rechner: $env:COMPUTERNAME, $($os.Caption)"

$VmLaufwerk = $VmLaufwerk.Trim().TrimEnd(':').ToUpper()
$NasLaufwerk = $NasLaufwerk.Trim().TrimEnd(':').ToUpper()
if ($VmLaufwerk -notmatch '^[A-Z]$' -or $NasLaufwerk -notmatch '^[A-Z]$') { Stop-Here 'Die Laufwerke bitte als einzelnen Buchstaben angeben (z. B. D und E).' }
if ($VmLaufwerk -eq $NasLaufwerk) { Stop-Here 'VM-Laufwerk und NAS-Laufwerk muessen verschieden sein.' }
if ($SyncBenutzer -notmatch '^[A-Za-z][A-Za-z0-9._-]{0,19}$') { Stop-Here 'Der Benutzername darf nur Buchstaben, Ziffern, Punkt, Strich und Unterstrich enthalten (hoechstens 20 Zeichen).' }
if ($NasName -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,79}$') { Stop-Here 'Der Ordnername enthaelt unzulaessige Zeichen.' }
if ($NutzerGruppe -notmatch '^[A-Za-z][A-Za-z0-9._-]{0,59}$') { Stop-Here 'Der Gruppenname enthaelt unzulaessige Zeichen.' }
if ($DatensicherungGB -lt 10 -or $DatensicherungGB -gt 100000) { Stop-Here 'Das Kontingent -DatensicherungGB muss zwischen 10 und 100000 GB liegen.' }
foreach ($n in $LanNetze) { if ($n -notmatch '^\d{1,3}(\.\d{1,3}){3}/\d{1,2}$') { Stop-Here "Ungueltiges Netz '$n' (erwartet z. B. 10.10.0.0/24)." } }

foreach ($lw in @($VmLaufwerk, $NasLaufwerk)) {
    $vol = Get-Volume -DriveLetter $lw -ErrorAction SilentlyContinue
    if (-not $vol) { Stop-Here "Laufwerk ${lw}: fehlt. Bei der Windows-Installation C: 150 GB, D: 450 GB, E: Rest anlegen (oder mit -VmLaufwerk / -NasLaufwerk andere Buchstaben angeben)." }
    if ($vol.FileSystem -notin @('NTFS', 'ReFS')) { Stop-Here "Laufwerk ${lw}: ist $($vol.FileSystem). Benoetigt wird NTFS oder ReFS." }
    $frei = [math]::Round($vol.SizeRemaining / 1GB)
    $gesamt = [math]::Round($vol.Size / 1GB)
    Write-Host "    Laufwerk ${lw}: $gesamt GB, frei $frei GB ($($vol.FileSystem))"
}

$cs = Get-CimInstance Win32_ComputerSystem
$hvPresent = $false
try { $hvPresent = [bool]$cs.HypervisorPresent } catch { $hvPresent = $false }
if (-not $hvPresent) {
    $fwOk = $true
    foreach ($cpu in @(Get-CimInstance Win32_Processor)) {
        $prop = $cpu.PSObject.Properties['VirtualizationFirmwareEnabled']
        if ($prop -and $prop.Value -eq $false) { $fwOk = $false }
    }
    if (-not $fwOk) { Stop-Here 'Die Virtualisierung ist in der Firmware (BIOS/UEFI) ausgeschaltet. Bitte Intel VT-x / AMD-V (und ggf. VT-d) einschalten und neu starten.' }
}
Write-Ok 'Voraussetzungen erfuellt.'

# ---- 2. Werte -----------------------------------------------------------------------
$VmRoot = "${VmLaufwerk}:\Hyper-V"
$VmDir = "$VmRoot\VM"
$DiskDir = "$VmRoot\Disks"
$NasDir = "${NasLaufwerk}:\$NasName"
$InfoFile = 'C:\pdh-server-info.txt'
$WarnDir = 'C:\ProgramData\PDH'
$WarnScript = "$WarnDir\testversion-warnung.ps1"
$WarnTask = 'PDH-Testversion-Warnung'
$EventSource = 'PDH-Server'
$AdminKonto = (New-Object Security.Principal.SecurityIdentifier 'S-1-5-32-544').Translate([Security.Principal.NTAccount]).Value
# Vier Freigaben: Name, Konto mit Aendern-Recht, Beschreibung
$Freigaben = @(
    @{ N = 'Datensicherung'; Konto = $SyncBenutzer; T = 'PDH-Ausfallschutz (Sicherung), hartes Kontingent' },
    @{ N = 'Daten'; Konto = $NutzerGruppe; T = 'Daten fuer die Anwender' },
    @{ N = 'Dokumentenablage'; Konto = $NutzerGruppe; T = 'Dokumentenablage fuer die Anwender' },
    @{ N = 'Import_Export'; Konto = $SyncBenutzer; T = 'Import und Export des PDH' }
)
$LicAppId = '55c92734-d682-4d71-983e-d6ec3f16059f'
$script:RebootNeeded = $false
$script:NoVm = $false

# ---- 3. Hilfsfunktionen ---------------------------------------------------------------
function Test-HyperVReady {
    try {
        if (-not (Get-Command Get-VMHost -ErrorAction SilentlyContinue)) { return $false }
        $f = Get-WindowsFeature -Name Hyper-V
        if (-not $f -or -not $f.Installed) { return $false }
        $null = Get-VMHost
        return $true
    } catch { return $false }
}

function Convert-Net([string]$n) {
    if ($n -match '^([0-9.]+)/(\d+)$') { return $n }
    if ($n -match '^([0-9.]+)/([0-9.]+)$') {
        $bits = 0
        foreach ($o in $Matches[2].Split('.')) { $v = [int]$o; while ($v -gt 0) { $bits += ($v -band 1); $v = $v -shr 1 } }
        return "$($Matches[1])/$bits"
    }
    return $n
}

function Test-FwRule([string]$RuleName) {
    $r = Get-NetFirewallRule -Name $RuleName -ErrorAction Stop
    if ([string]$r.Enabled -ne 'True') { return $false }
    $f = $r | Get-NetFirewallAddressFilter
    $cur = (@($f.RemoteAddress) | ForEach-Object { Convert-Net ([string]$_) } | Sort-Object) -join ','
    $want = ($LanNetze | Sort-Object) -join ','
    return ($cur -eq $want)
}

function Get-TrialExpiry {
    try {
        $p = @(Get-CimInstance SoftwareLicensingProduct -Filter "ApplicationId='$LicAppId' AND PartialProductKey IS NOT NULL" |
            Where-Object { $_.GracePeriodRemaining -gt 0 } | Sort-Object GracePeriodRemaining)
        if ($p.Count -gt 0) { return (Get-Date).AddMinutes([double]$p[0].GracePeriodRemaining).Date }
    } catch { }
    return $null
}

function Read-InfoExpiry {
    if (-not (Test-Path -LiteralPath $InfoFile)) { return 'fehlt' }
    $line = Get-Content -LiteralPath $InfoFile | Where-Object { $_ -like 'Ablauf:*' } | Select-Object -First 1
    if (-not $line) { return 'fehlt' }
    return ($line -replace '^Ablauf:\s*', '').Trim()
}

$script:Steps = New-Object System.Collections.ArrayList
function Add-Step([string]$Name, [string]$Detail, [bool]$NeedsHyperV, [scriptblock]$Test, [scriptblock]$Apply) {
    [void]$script:Steps.Add(@{ Name = $Name; Detail = $Detail; Hv = $NeedsHyperV; Test = $Test; Apply = $Apply })
}

# ---- 4. Schritte ------------------------------------------------------------------------
Add-Step 'Hyper-V-Rolle' 'Rolle Hyper-V samt Verwaltungstools installieren (danach Neustart)' $false {
    $f = Get-WindowsFeature -Name Hyper-V
    return [bool]($f -and $f.Installed)
} {
    $r = Install-WindowsFeature -Name Hyper-V -IncludeManagementTools
    if ($r.RestartNeeded -ne 'No') { $script:RebootNeeded = $true }
    if (-not $r.Success) { throw 'Die Installation der Hyper-V-Rolle meldet einen Fehler.' }
}

Add-Step 'Hyper-V-Ordner und Standardpfade' "$VmDir und $DiskDir anlegen, als Standardpfade festlegen" $true {
    if (-not (Test-Path -LiteralPath $VmDir) -or -not (Test-Path -LiteralPath $DiskDir)) { return $false }
    $h = Get-VMHost
    return (($h.VirtualMachinePath.TrimEnd('\') -eq $VmDir) -and ($h.VirtualHardDiskPath.TrimEnd('\') -eq $DiskDir))
} {
    foreach ($d in @($VmDir, $DiskDir)) { if (-not (Test-Path -LiteralPath $d)) { New-Item -ItemType Directory -Path $d -Force | Out-Null } }
    Set-VMHost -VirtualMachinePath $VmDir -VirtualHardDiskPath $DiskDir
}

Add-Step 'Benutzer fuer die Freigabe' "lokalen Benutzer '$SyncBenutzer' anlegen, fuer Datensicherung und Import_Export (Kennwort wird verdeckt abgefragt)" $false {
    $u = Get-LocalUser -Name $SyncBenutzer -ErrorAction SilentlyContinue
    return [bool]($u -and $u.Enabled)
} {
    $u = Get-LocalUser -Name $SyncBenutzer -ErrorAction SilentlyContinue
    if ($u) {
        Enable-LocalUser -Name $SyncBenutzer
        return
    }
    $sec = $null
    while ($true) {
        $p1 = Read-Host "Kennwort fuer '$SyncBenutzer' (mindestens 12 Zeichen, wird nicht angezeigt)" -AsSecureString
        $p2 = Read-Host 'Kennwort wiederholen' -AsSecureString
        $b1 = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($p1)
        $b2 = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($p2)
        try {
            $s1 = [Runtime.InteropServices.Marshal]::PtrToStringBSTR($b1)
            $s2 = [Runtime.InteropServices.Marshal]::PtrToStringBSTR($b2)
            $gleich = ($s1 -ceq $s2)
            $lang = ($s1.Length -ge 12)
        } finally {
            [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($b1)
            [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($b2)
            $s1 = $null; $s2 = $null
        }
        if (-not $gleich) { Write-Warn 'Die Eingaben stimmen nicht ueberein.'; continue }
        if (-not $lang) { Write-Warn 'Das Kennwort ist zu kurz (mindestens 12 Zeichen).'; continue }
        $sec = $p1
        break
    }
    New-LocalUser -Name $SyncBenutzer -Password $sec -PasswordNeverExpires -UserCannotChangePassword -AccountNeverExpires `
        -Description 'Zugriff auf die PDH-Freigabe (Sicherung)' | Out-Null
}

Add-Step "Gruppe $NutzerGruppe" "lokale Gruppe '$NutzerGruppe' anlegen (die Mitglieder traegst du selbst ein)" $false {
    return [bool](Get-LocalGroup -Name $NutzerGruppe -ErrorAction SilentlyContinue)
} {
    New-LocalGroup -Name $NutzerGruppe -Description 'Anwender mit Zugriff auf die Freigaben Daten und Dokumentenablage' | Out-Null
}

Add-Step 'Ordner und Rechte (NTFS)' "$NasDir mit den Unterordnern $(($Freigaben | ForEach-Object { $_.N }) -join ', '); Rechte nur fuer die genannten Konten und Administratoren" $false {
    foreach ($d in @($NasDir) + @($Freigaben | ForEach-Object { "$NasDir\$($_.N)" })) { if (-not (Test-Path -LiteralPath $d)) { return $false } }
    foreach ($f in $Freigaben) {
        $acl = Get-Acl -LiteralPath "$NasDir\$($f.N)"
        if (-not $acl.AreAccessRulesProtected) { return $false }
        $hatKonto = $false
        foreach ($a in $acl.Access) {
            $sid = ''
            try { $sid = $a.IdentityReference.Translate([Security.Principal.SecurityIdentifier]).Value } catch { $sid = [string]$a.IdentityReference }
            if ($sid -in @('S-1-1-0', 'S-1-5-32-545', 'S-1-5-11')) { return $false }
            if ($a.AccessControlType -eq 'Allow' -and ([string]$a.IdentityReference) -like "*\$($f.Konto)" -and
                (($a.FileSystemRights -band [Security.AccessControl.FileSystemRights]::Modify) -eq [Security.AccessControl.FileSystemRights]::Modify)) { $hatKonto = $true }
        }
        if (-not $hatKonto) { return $false }
    }
    return $true
} {
    foreach ($d in @($NasDir) + @($Freigaben | ForEach-Object { "$NasDir\$($_.N)" })) { if (-not (Test-Path -LiteralPath $d)) { New-Item -ItemType Directory -Path $d -Force | Out-Null } }
    $out = & icacls.exe $NasDir /inheritance:r /grant:r '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-18:(OI)(CI)F' 2>&1
    if ($LASTEXITCODE -ne 0) { throw "icacls meldet einen Fehler: $out" }
    foreach ($f in $Freigaben) {
        $p = "$NasDir\$($f.N)"
        $out = & icacls.exe $p /inheritance:r /grant:r '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-18:(OI)(CI)F' "$($env:COMPUTERNAME)\$($f.Konto):(OI)(CI)M" 2>&1
        if ($LASTEXITCODE -ne 0) { throw "icacls meldet einen Fehler bei ${p}: $out" }
    }
}

Add-Step 'SMB-Freigaben' "vier Freigaben ($(($Freigaben | ForEach-Object { $_.N }) -join ', ')): Verschluesselung an, zugriffsbasierte Aufzaehlung, kein Jeder-Zugriff" $false {
    foreach ($f in $Freigaben) {
        $s = Get-SmbShare -Name $f.N -ErrorAction SilentlyContinue
        if (-not $s) { return $false }
        if ($s.Path.TrimEnd('\') -ne "$NasDir\$($f.N)") { throw "Die Freigabe '$($f.N)' zeigt auf '$($s.Path)' statt auf '$NasDir\$($f.N)'. Bitte von Hand pruefen; das Skript aendert das nicht." }
        if (-not $s.EncryptData) { return $false }
        if ([string]$s.FolderEnumerationMode -ne 'AccessBased') { return $false }
        $kontoOk = $false; $adminOk = $false
        foreach ($a in @(Get-SmbShareAccess -Name $f.N)) {
            if ([string]$a.AccessControlType -ne 'Allow') { return $false }
            if ($a.AccountName -like "*\$($f.Konto)" -and [string]$a.AccessRight -eq 'Change') { $kontoOk = $true }
            elseif ($a.AccountName -eq $AdminKonto -and [string]$a.AccessRight -eq 'Full') { $adminOk = $true }
            else { return $false }
        }
        if (-not ($kontoOk -and $adminOk)) { return $false }
    }
    return $true
} {
    foreach ($f in $Freigaben) {
        $konto = "$($env:COMPUTERNAME)\$($f.Konto)"
        $s = Get-SmbShare -Name $f.N -ErrorAction SilentlyContinue
        if (-not $s) {
            New-SmbShare -Name $f.N -Path "$NasDir\$($f.N)" -FullAccess $AdminKonto -ChangeAccess $konto -EncryptData $true `
                -FolderEnumerationMode AccessBased -Description $f.T | Out-Null
            continue
        }
        if (-not $s.EncryptData) { Set-SmbShare -Name $f.N -EncryptData $true -Force }
        if ([string]$s.FolderEnumerationMode -ne 'AccessBased') { Set-SmbShare -Name $f.N -FolderEnumerationMode AccessBased -Force }
        foreach ($a in @(Get-SmbShareAccess -Name $f.N)) {
            if (-not ($a.AccountName -like "*\$($f.Konto)" -and [string]$a.AccessRight -eq 'Change') -and
                -not ($a.AccountName -eq $AdminKonto -and [string]$a.AccessRight -eq 'Full')) {
                Revoke-SmbShareAccess -Name $f.N -AccountName $a.AccountName -Force | Out-Null
            }
        }
        $acc = @(Get-SmbShareAccess -Name $f.N)
        if (@($acc | Where-Object { $_.AccountName -eq $AdminKonto -and [string]$_.AccessRight -eq 'Full' }).Count -eq 0) { Grant-SmbShareAccess -Name $f.N -AccountName $AdminKonto -AccessRight Full -Force | Out-Null }
        if (@($acc | Where-Object { $_.AccountName -like "*\$($f.Konto)" -and [string]$_.AccessRight -eq 'Change' }).Count -eq 0) { Grant-SmbShareAccess -Name $f.N -AccountName $konto -AccessRight Change -Force | Out-Null }
    }
}

Add-Step "Kontingent Datensicherung ($DatensicherungGB GB)" "FSRM-Rolle installieren und hartes Kontingent von $DatensicherungGB GB nur auf $NasDir\Datensicherung setzen (ohne Rolle: nur Hinweis)" $false {
    $f = Get-WindowsFeature -Name FS-Resource-Manager
    if (-not $f -or -not $f.Installed) { return $false }
    $q = Get-FsrmQuota -Path "$NasDir\Datensicherung" -ErrorAction SilentlyContinue
    return [bool]($q -and $q.Size -eq ([int64]$DatensicherungGB * 1GB) -and -not $q.SoftLimit)
} {
    try {
        $f = Get-WindowsFeature -Name FS-Resource-Manager
        if (-not $f.Installed) { Install-WindowsFeature -Name FS-Resource-Manager -IncludeManagementTools | Out-Null }
        $path = "$NasDir\Datensicherung"
        $size = [int64]$DatensicherungGB * 1GB
        $q = Get-FsrmQuota -Path $path -ErrorAction SilentlyContinue
        if (-not $q) { New-FsrmQuota -Path $path -Size $size -Description 'Datensicherung (hartes Kontingent)' | Out-Null }
        else { Set-FsrmQuota -Path $path -Size $size -SoftLimit:$false | Out-Null }
    } catch {
        Write-Warn "Das Kontingent konnte nicht gesetzt werden: $($_.Exception.Message) Die Freigaben funktionieren trotzdem. Rolle 'Dateiserver-Ressourcen-Manager' und Kontingent bitte von Hand anlegen."
    }
}

Add-Step 'SMB nur Version 2/3, Gastzugriff aus' 'SMB 1 ausschalten, Gastkonto deaktivieren' $false {
    $c = Get-SmbServerConfiguration
    if ($c.EnableSMB1Protocol) { return $false }
    $g = @(Get-LocalUser | Where-Object { $_.SID.Value -like 'S-1-5-21-*-501' })
    foreach ($x in $g) { if ($x.Enabled) { return $false } }
    return $true
} {
    $c = Get-SmbServerConfiguration
    if ($c.EnableSMB1Protocol) { Set-SmbServerConfiguration -EnableSMB1Protocol $false -Force }
    foreach ($x in @(Get-LocalUser | Where-Object { $_.SID.Value -like 'S-1-5-21-*-501' })) { if ($x.Enabled) { Disable-LocalUser -SID $x.SID } }
}

Add-Step 'Remotedesktop einschalten' 'Remotedesktop mit Anmeldung auf Netzwerkebene (NLA) einschalten' $false {
    $ts = Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\Terminal Server'
    $nla = Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\Terminal Server\WinStations\RDP-Tcp'
    return (($ts.fDenyTSConnections -eq 0) -and ($nla.UserAuthentication -eq 1))
} {
    Set-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\Terminal Server' -Name fDenyTSConnections -Value 0
    Set-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\Terminal Server\WinStations\RDP-Tcp' -Name UserAuthentication -Value 1
}

$fwRules = @('FPS-SMB-In-TCP', 'RemoteDesktop-UserMode-In-TCP', 'RemoteDesktop-UserMode-In-UDP')
Add-Step 'Firewall nur fuer die Firmennetze' "SMB und Remotedesktop einschalten, Quelle nur: $($LanNetze -join ', ')" $false {
    foreach ($rn in $fwRules) {
        if (-not (Get-NetFirewallRule -Name $rn -ErrorAction SilentlyContinue)) { throw "Die Firewall-Regel '$rn' wurde nicht gefunden. Bitte von Hand pruefen." }
        if (-not (Test-FwRule $rn)) { return $false }
    }
    return $true
} {
    foreach ($rn in $fwRules) {
        if (-not (Test-FwRule $rn)) { Set-NetFirewallRule -Name $rn -Enabled True -RemoteAddress $LanNetze }
    }
}
Add-Step 'Energieplan Hoechstleistung' 'Energieplan Hoechstleistung aktivieren' $false {
    $o = (& powercfg.exe /getactivescheme) -join ' '
    return ($o -match '8c5e7fda-e8bf-4a96-9a85-a6e23a8c635c')
} {
    & powercfg.exe /setactive 8c5e7fda-e8bf-4a96-9a85-a6e23a8c635c
    if ($LASTEXITCODE -ne 0) { throw 'powercfg konnte den Energieplan nicht aktivieren.' }
}

Add-Step 'Festplatte nie abschalten' 'Zeit bis zum Abschalten der Festplatte auf "nie" (Netz und Akku)' $false {
    $o = @(& powercfg.exe /q SCHEME_CURRENT SUB_DISK DISKIDLE)
    $hex = @()
    foreach ($l in $o) { if ($l -match '0x([0-9a-fA-F]{8})\s*$') { $hex += [Convert]::ToInt64($Matches[1], 16) } }
    if ($hex.Count -lt 2) { return $false }
    return (($hex[$hex.Count - 2] -eq 0) -and ($hex[$hex.Count - 1] -eq 0))
} {
    & powercfg.exe /change disk-timeout-ac 0
    & powercfg.exe /change disk-timeout-dc 0
}

Add-Step 'Netzwerkkarten ohne Energiesparen' 'Windows darf die Netzwerkkarten nicht ausschalten' $false {
    foreach ($a in @(Get-NetAdapter -Physical -ErrorAction SilentlyContinue)) {
        $pm = Get-NetAdapterPowerManagement -Name $a.Name -ErrorAction SilentlyContinue
        if ($pm -and [string]$pm.AllowComputerToTurnOffDevice -eq 'Enabled') { return $false }
    }
    return $true
} {
    foreach ($a in @(Get-NetAdapter -Physical -ErrorAction SilentlyContinue)) {
        $pm = Get-NetAdapterPowerManagement -Name $a.Name -ErrorAction SilentlyContinue
        if ($pm -and [string]$pm.AllowComputerToTurnOffDevice -eq 'Enabled') {
            try { Disable-NetAdapterPowerManagement -Name $a.Name -NoRestart } catch { Write-Warn "Energiesparen der Karte '$($a.Name)' liess sich nicht ausschalten: $($_.Exception.Message)" }
        }
    }
}

Add-Step 'Defender-Ausnahmen fuer Hyper-V' "Ordner $VmRoot und Prozesse vmms.exe, vmwp.exe vom Echtzeitscan ausnehmen" $false {
    $p = Get-MpPreference
    $paths = @($p.ExclusionPath) | Where-Object { $_ }
    $procs = @($p.ExclusionProcess) | Where-Object { $_ }
    $okPath = @($paths | Where-Object { $_.TrimEnd('\') -ieq $VmRoot }).Count -gt 0
    $okVmms = @($procs | Where-Object { $_ -ieq 'vmms.exe' -or $_ -ieq "$env:SystemRoot\System32\vmms.exe" }).Count -gt 0
    $okVmwp = @($procs | Where-Object { $_ -ieq 'vmwp.exe' -or $_ -ieq "$env:SystemRoot\System32\vmwp.exe" }).Count -gt 0
    return ($okPath -and $okVmms -and $okVmwp)
} {
    if (-not (Test-Path -LiteralPath $VmRoot)) { New-Item -ItemType Directory -Path $VmRoot -Force | Out-Null }
    $p = Get-MpPreference
    $paths = @($p.ExclusionPath) | Where-Object { $_ }
    $procs = @($p.ExclusionProcess) | Where-Object { $_ }
    if (@($paths | Where-Object { $_.TrimEnd('\') -ieq $VmRoot }).Count -eq 0) { Add-MpPreference -ExclusionPath $VmRoot }
    foreach ($pn in @('vmms.exe', 'vmwp.exe')) {
        if (@($procs | Where-Object { $_ -ieq $pn -or $_ -ieq "$env:SystemRoot\System32\$pn" }).Count -eq 0) { Add-MpPreference -ExclusionProcess $pn }
    }
}

Add-Step 'VM startet und stoppt mit dem Server' 'Jede VM: automatischer Start mit dem Server, beim Herunterfahren sauber herunterfahren' $true {
    $vms = @(Get-VM)
    if ($vms.Count -eq 0) { $script:NoVm = $true; return $true }
    foreach ($v in $vms) {
        if ([string]$v.AutomaticStartAction -ne 'Start' -or [string]$v.AutomaticStopAction -ne 'Shutdown') { return $false }
    }
    return $true
} {
    foreach ($v in @(Get-VM)) {
        if ([string]$v.AutomaticStartAction -ne 'Start' -or [string]$v.AutomaticStopAction -ne 'Shutdown') {
            Set-VM -Name $v.Name -AutomaticStartAction Start -AutomaticStopAction Shutdown
        }
    }
}

Add-Step 'Ablauf der Testversion notieren' "Ablaufdatum in $InfoFile festhalten" $false {
    $exp = Get-TrialExpiry
    $stand = Read-InfoExpiry
    if (-not $exp) { return ($stand -ne 'fehlt') }
    if ($stand -eq 'fehlt') { return $false }
    $d = [datetime]::MinValue
    if (-not [datetime]::TryParseExact($stand, 'yyyy-MM-dd', [Globalization.CultureInfo]::InvariantCulture, [Globalization.DateTimeStyles]::None, [ref]$d)) { return $false }
    return ([math]::Abs(($d - $exp).TotalDays) -le 1)
} {
    $exp = Get-TrialExpiry
    if ($exp) { $ablauf = $exp.ToString('yyyy-MM-dd'); $lic = 'Testversion' } else { $ablauf = 'kein Ablauf erkannt (lizenziert)'; $lic = 'lizenziert oder unbekannt' }
    $txt = @(
        'PDH-Server (Windows Server fuer die PDH-VM und pdhnas)',
        "Rechner: $env:COMPUTERNAME",
        "System: $($os.Caption)",
        "Lizenz: $lic",
        "Ablauf: $ablauf",
        "Freigaben unter $NasDir : $(($Freigaben | ForEach-Object { $_.N }) -join ', ')",
        "Benutzer $SyncBenutzer (Datensicherung, Import_Export), Gruppe $NutzerGruppe (Daten, Dokumentenablage)",
        "Kontingent Datensicherung: $DatensicherungGB GB (FSRM)",
        "VM-Ordner: $VmDir",
        "Eingerichtet am: $((Get-Date).ToString('yyyy-MM-dd HH:mm'))",
        'Genaue Angaben zur Lizenz: slmgr /dlv'
    )
    Set-Content -LiteralPath $InfoFile -Value $txt -Encoding ASCII
}

Add-Step 'Warnung 30 Tage vor Ablauf' "Aufgabe '$WarnTask' (taeglich 08:00) schreibt eine Warnung ins Ereignisprotokoll (Anwendung, Quelle $EventSource, Ereignis 4101)" $false {
    if (-not (Get-TrialExpiry)) { return $true }
    if (-not [System.Diagnostics.EventLog]::SourceExists($EventSource)) { return $false }
    if (-not (Test-Path -LiteralPath $WarnScript)) { return $false }
    if (-not (Get-ScheduledTask -TaskName $WarnTask -ErrorAction SilentlyContinue)) { return $false }
    return $true
} {
    if (-not [System.Diagnostics.EventLog]::SourceExists($EventSource)) { New-EventLog -LogName Application -Source $EventSource }
    if (-not (Test-Path -LiteralPath $WarnDir)) { New-Item -ItemType Directory -Path $WarnDir -Force | Out-Null }
    $code = @'
$p = @(Get-CimInstance SoftwareLicensingProduct -Filter "ApplicationId='55c92734-d682-4d71-983e-d6ec3f16059f' AND PartialProductKey IS NOT NULL" |
    Where-Object { $_.GracePeriodRemaining -gt 0 } | Sort-Object GracePeriodRemaining)
if ($p.Count -gt 0) {
    $tage = [math]::Floor($p[0].GracePeriodRemaining / 1440)
    if ($tage -le 30) {
        Write-EventLog -LogName Application -Source 'PDH-Server' -EventId 4101 -EntryType Warning -Message "Die Testversion von Windows Server laeuft in etwa $tage Tagen ab. Bitte einen Schluessel eintragen (slmgr /ipk) und aktivieren."
    }
}
'@
    Set-Content -LiteralPath $WarnScript -Value $code -Encoding ASCII
    if (-not (Get-ScheduledTask -TaskName $WarnTask -ErrorAction SilentlyContinue)) {
        $act = New-ScheduledTaskAction -Execute 'powershell.exe' -Argument "-NoProfile -ExecutionPolicy Bypass -File `"$WarnScript`""
        $trg = New-ScheduledTaskTrigger -Daily -At '08:00'
        $pri = New-ScheduledTaskPrincipal -UserId 'SYSTEM' -LogonType ServiceAccount -RunLevel Highest
        Register-ScheduledTask -TaskName $WarnTask -Action $act -Trigger $trg -Principal $pri -Description 'Warnt vor dem Ablauf der Testversion von Windows Server' | Out-Null
    }
}

# ---- 5. Plan ------------------------------------------------------------------------------
Write-Host ''
Write-Info 'Plan'
$hvReady = Test-HyperVReady
$todo = New-Object System.Collections.ArrayList
$problems = 0
foreach ($s in $script:Steps) {
    $erfuellt = $false
    $hinweis = ''
    if ($s.Hv -and -not $hvReady) {
        $erfuellt = $false
        $hinweis = ' (erst nach Installation der Hyper-V-Rolle und Neustart moeglich)'
    } else {
        try { $erfuellt = [bool](& $s.Test) } catch {
            $erfuellt = $true
            $problems++
            Write-Warn "$($s.Name): $($_.Exception.Message)"
            $hinweis = ' (nicht geprueft)'
        }
    }
    if ($erfuellt) {
        Write-Host ("  [ok]       {0}{1}" -f $s.Name, $hinweis)
    } else {
        Write-Host ("  [aendern]  {0}{1}" -f $s.Name, $hinweis) -ForegroundColor Yellow
        Write-Host ("             {0}" -f $s.Detail)
        [void]$todo.Add($s)
    }
}
Write-Host ''

if ($todo.Count -eq 0) {
    Write-Ok 'Alles ist schon eingerichtet. Es wird nichts geaendert.'
} elseif ($Plan) {
    Write-Ok 'Planmodus: es wurde nichts veraendert.'
    $todo = @()
} else {
    if (-not $Yes -and -not (AskYesNo 'So einrichten' $false)) { Write-Host 'Abgebrochen, nichts veraendert.'; exit 0 }
    $fehler = 0
    $uebersprungen = 0
    foreach ($s in $todo) {
        if ($s.Hv -and -not (Test-HyperVReady)) {
            Write-Warn "$($s.Name): uebersprungen - Hyper-V ist noch nicht bereit. Nach dem Neustart das Skript noch einmal starten."
            $uebersprungen++
            continue
        }
        Write-Info $s.Name
        try {
            & $s.Apply
            Write-Ok $s.Name
        } catch {
            $fehler++
            Write-Host "FEHLER bei '$($s.Name)': $($_.Exception.Message)" -ForegroundColor Red
        }
    }
    if ($fehler -gt 0) {
        Write-Host ''
        Write-Warn "$fehler Schritt(e) sind fehlgeschlagen. Meldungen oben lesen, Ursache beheben, Skript noch einmal starten (es macht nur Fehlendes)."
    }
    if ($script:RebootNeeded) {
        Write-Host ''
        Write-Warn 'NEUSTART NOETIG: Die Hyper-V-Rolle wird erst nach einem Neustart aktiv. Danach das Skript noch einmal starten (setzt Pfade und Start der VM).'
    }
    if ($fehler -gt 0) { exit 1 }
}

# ---- 6. Checkliste ------------------------------------------------------------------------
Write-Host ''
Write-Info 'Checkliste (von Hand)'
$ziel = "\\$env:COMPUTERNAME\$NasName"
Write-Host @"
  1. Falls eben die Hyper-V-Rolle installiert wurde: Neustart, danach dieses Skript noch einmal starten.
  2. VM einspielen:  powershell -ExecutionPolicy Bypass -File .\import-pdh-vm.ps1 -Quelle <Export-Ordner> -Plan
     (erst ansehen, dann ohne -Plan). Danach dieses Skript noch einmal starten, damit die VM mit dem Server startet.
  3. Im PDH unter Ausfallschutz das Netzlaufwerk umstellen: neues Ziel $ziel\Datensicherung, Benutzer $SyncBenutzer.
     Einen Sicherungslauf anstossen und das Ergebnis pruefen. Import-/Export-Verbindungen des PDH zeigen auf
     $ziel\Import_Export (ebenfalls Benutzer $SyncBenutzer).
  4. Gruppe $NutzerGruppe : die Anwender selbst eintragen (lusrmgr.msc oder Add-LocalGroupMember). Sie nutzen
     $ziel\Daten und $ziel\Dokumentenablage.
  5. Probe-Wiederherstellung: eine Sicherung von der Freigabe Datensicherung testweise zurueckspielen (z. B. auf einem anderen Rechner).
  6. Zweites Sicherungsziel behalten: VM und Sicherung liegen im selben Geraet. MiniWin und/oder das
     USB-Laufwerk (export-pdh-vm.ps1) bleiben Pflicht. Das Laufwerk mit BitLocker verschluesseln.
  7. Testversion: Ablauf steht in $InfoFile. Vor dem Ablauf einen Schluessel eintragen (slmgr /ipk, dann slmgr /ato).
  8. Windows-Updates einspielen und in Ruhe neu starten (die VM faehrt dabei sauber herunter und mit dem Server wieder hoch).
"@
if ($script:NoVm) { Write-Warn 'Es gibt noch keine VM auf diesem Server. Nach dem Import das Skript noch einmal starten.' }
