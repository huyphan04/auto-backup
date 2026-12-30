param(
  [Parameter(Mandatory)][string]$Name,
  [Parameter(Mandatory)][string]$Command,
  [string]$Container = "abverify"
)
# Evidence wrapper: runs a command in the verify container, writes
# command + timestamp + exit code + output to .audit/verify-backup-naming/NN-<name>.log
$dir = "E:\job\auto-backup\.audit\verify-backup-naming"
$existing = @(Get-ChildItem $dir -Filter "*.log" -ErrorAction SilentlyContinue).Count
$nn = "{0:D2}" -f ($existing + 1)
$log = Join-Path $dir "$nn-$Name.log"
$hdr = "=== $nn $Name ===`nstarted : $(Get-Date -Format o)`ncontainer: $Container`ncommand : $Command"
Set-Content -Path $log -Value $hdr
$out = docker exec $Container bash -c $Command 2>&1 | Out-String
$code = $LASTEXITCODE
Add-Content -Path $log -Value "--- output ---`n$out--- exit: $code | finished: $(Get-Date -Format o)"
Write-Host "[$nn] $Name exit=$code"
Write-Host $out.Trim()