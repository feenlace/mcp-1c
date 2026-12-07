@echo off
setlocal EnableExtensions DisableDelayedExpansion
if not defined LOCALAPPDATA (
    >&2 echo mcp-1c: LOCALAPPDATA is required
    exit /b 1
)
"%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoLogo -NoProfile -NonInteractive -Command ^
    "$ErrorActionPreference = 'Stop'; $temp = $null;" ^
    "function Confirm-Binary($path) {" ^
    "  $file = Get-Item -LiteralPath $path -Force;" ^
    "  if ($file.PSIsContainer -or ($file.Attributes -band [IO.FileAttributes]::ReparsePoint) -or" ^
    "      (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash -ne '97beb17e01dd10fc7287d8c121d7b43492167cb499348575ae881c0a44ec9588') {" ^
    "    throw ('Cached executable is invalid: ' + $path + '. Remove that file and restart the client.');" ^
    "  }" ^
    "}" ^
    "try {" ^
    "  $cache = Join-Path $env:LOCALAPPDATA 'Feenlace\mcp-1c\v1.25.1';" ^
    "  if ($cache -notmatch '^(?:[A-Za-z]:[\\/]|\\\\)') { throw 'LOCALAPPDATA must be absolute.'; }" ^
    "  $binary = Join-Path $cache 'mcp-1c-windows-arm64.exe';" ^
    "  if (Test-Path -LiteralPath $binary) { Confirm-Binary $binary; exit 0; }" ^
    "  [void][IO.Directory]::CreateDirectory($cache);" ^
    "  $temp = Join-Path $cache ('.mcp-1c-windows-arm64.exe.' + [Guid]::NewGuid().ToString('N'));" ^
    "  $curl = Join-Path $env:SystemRoot 'System32\curl.exe';" ^
    "  & $curl --disable --fail --silent --location --proto '=https' --proto-redir '=https'" ^
    "    --connect-timeout 15 --max-time 100 --output $temp 'https://github.com/feenlace/mcp-1c/releases/download/v1.25.1/mcp-1c-windows-arm64.exe' 2>$null;" ^
    "  if ($LASTEXITCODE -ne 0) { throw ('Download failed for mcp-1c-windows-arm64.exe (v1.25.1), curl exit ' + $LASTEXITCODE); }" ^
    "  if ((Get-FileHash -LiteralPath $temp -Algorithm SHA256).Hash -ne '97beb17e01dd10fc7287d8c121d7b43492167cb499348575ae881c0a44ec9588') {" ^
    "    throw 'Download SHA-256 mismatch for mcp-1c-windows-arm64.exe (v1.25.1).';" ^
    "  }" ^
    "  try { [IO.File]::Move($temp, $binary); } catch [IO.IOException] {" ^
    "    if (-not (Test-Path -LiteralPath $binary)) { throw; }" ^
    "    Confirm-Binary $binary;" ^
    "  }" ^
    "} catch {" ^
    "  [Console]::Error.WriteLine('mcp-1c: ' + $_.Exception.Message); exit 1;" ^
    "} finally {" ^
    "  if ($temp -and [IO.File]::Exists($temp)) { [IO.File]::Delete($temp); }" ^
    "}"
if errorlevel 1 exit /b %errorlevel%
"%LOCALAPPDATA%\Feenlace\mcp-1c\v1.25.1\mcp-1c-windows-arm64.exe" %*
exit /b %errorlevel%
