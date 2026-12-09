# uninstall.ps1 - remove Trustant from a Windows host.
# Copyright 2025-2026 Nuvolaris Inc
#
# This program is free software: you can redistribute it and/or modify
# it under the terms of the GNU Affero General Public License as published
# by the Free Software Foundation, either version 3 of the License, or
# (at your option) any later version.
#
# This program is distributed in the hope that it will be useful,
# but WITHOUT ANY WARRANTY; without even the implied warranty of
# MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
# GNU Affero General Public License for more details.
#
# You should have received a copy of the GNU Affero General Public License
# along with this program.  If not, see <https://www.gnu.org/licenses/>.
#
# The Windows counterpart of uninstall.sh (see spec/uninstall.md):
#   1. ask for confirmation (type "yes"; -y skips the question)
#   2. .\start.ps1 -k   unregister the WSL distro
#   3. .\start.ps1 -c   unregister the MCP server from the agents
#   4. delete %USERPROFILE%\.local\bin\trumcp.exe and its .old copies
#   5. delete this folder - including workspace\ and workbench\, YOUR APPS
# A failing step is reported and the script goes on: a half-installed setup
# must still be removable.

[CmdletBinding()]
param(
    [Alias('y')][switch]$Yes
)

$Here = $PSScriptRoot

# It ends with a recursive delete of this folder: refuse anything that is not a checkout.
if (-not (Test-Path (Join-Path $Here 'start.ps1')) -or -not (Test-Path -PathType Container (Join-Path $Here 'main'))) {
    Write-Host "ERROR: $Here is not a Trustant folder - nothing was removed"
    exit 1
}

$BinDir = Join-Path $env:USERPROFILE '.local\bin'
Write-Host @"
This removes Trustant from this machine:
  - the Trustant WSL distribution
  - the Trustant MCP server from Claude Code, Claude Desktop and Codex
  - $BinDir\trumcp.exe
  - the folder $Here
    INCLUDING workspace\ and workbench\: ALL YOUR APPS ARE DELETED
"@
if (-not $Yes) {
    $answer = Read-Host 'Type yes to confirm'
    if ($answer -ne 'yes') {
        Write-Host 'Aborted - nothing was removed'
        exit 1
    }
}

# A child PowerShell: start.ps1 ends with `exit` and stops on its own errors,
# neither of which may end this script. TRUSTANT_ASSUME_YES skips -k's own
# "type the distribution name" question - the confirmation was given above.
$Start = Join-Path $Here 'start.ps1'
$env:TRUSTANT_ASSUME_YES = '1'
Write-Host '--- Removing the WSL distribution (.\start.ps1 -k) ---'
& powershell.exe -NoProfile -ExecutionPolicy Bypass -File $Start -k
if ($LASTEXITCODE -ne 0) { Write-Host 'WARNING: .\start.ps1 -k failed - going on' }

Write-Host '--- Removing the MCP server (.\start.ps1 -c) ---'
& powershell.exe -NoProfile -ExecutionPolicy Bypass -File $Start -c
if ($LASTEXITCODE -ne 0) { Write-Host 'WARNING: .\start.ps1 -c failed - going on' }
$env:TRUSTANT_ASSUME_YES = $null

# -c deletes trumcp.exe, or renames it aside when an open agent still runs it.
Get-ChildItem -Path $BinDir -Filter 'trumcp.exe*' -ErrorAction SilentlyContinue | ForEach-Object {
    try {
        Remove-Item -Force $_.FullName -ErrorAction Stop
    } catch {
        Write-Host "WARNING: $($_.TargetObject) is in use - close Claude Code, Claude Desktop and Codex, then delete it"
    }
}

Write-Host "--- Removing $Here ---"
Set-Location (Split-Path -Parent $Here)
try {
    Remove-Item -Recurse -Force $Here -ErrorAction Stop
} catch {
    Write-Host "ERROR: could not remove all of ${Here}: $($_.Exception.Message)"
    Write-Host 'Close the programs using it and delete the folder yourself.'
    exit 1
}
Write-Host 'Trustant has been uninstalled. Restart Claude Code, Claude Desktop or Codex to drop the MCP server.'
