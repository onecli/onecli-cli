# OneCLI CLI for Windows - give AI agents your apps and keys without handing them the secrets
# Source: https://github.com/onecli/onecli-cli
# License: Apache 2.0
#
# Usage: irm https://onecli.sh/cli/install.ps1 | iex
#        $env:ONECLI_VERSION = "3.6.0"; irm https://onecli.sh/cli/install.ps1 | iex
#
# The Windows twin of install.sh. It downloads the latest onecli.exe (or the
# version named by ONECLI_VERSION) from GitHub Releases, checks it against
# the release's checksums, installs it to %LOCALAPPDATA%\Programs\onecli,
# adds that folder to your user PATH, and verifies the install. onecli then
# keeps itself up to date (onecli update).
#
# Works in Windows PowerShell 5.1 and PowerShell 7. It needs no administrator
# rights. Piped into iex it runs in your own session, so it never calls
# `exit` there and leaves your settings as they were.

function Install-OneCLI {
  $repo = 'onecli/onecli-cli'

  # Detect architecture. A 32-bit PowerShell on 64-bit Windows reports x86
  # for itself and the real one in PROCESSOR_ARCHITEW6432.
  $cpu = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
  switch ($cpu) {
    'AMD64' { $arch = 'amd64' }
    'ARM64' { $arch = 'arm64' }
    default { throw "unsupported architecture: $cpu" }
  }
  Write-Host "Detected: windows/$arch"

  if ($env:ONECLI_VERSION) {
    # A pinned version: digits and dots only, as it goes into a URL.
    $version = $env:ONECLI_VERSION -replace '^v', ''
    if ($version -notmatch '^\d+(\.\d+)*$') { throw 'ONECLI_VERSION must look like 3.2.0' }
    Write-Host "Version: $version (from ONECLI_VERSION)"
  } else {
    # Asked of onecli.sh, as install.sh does: no GitHub API call, so no rate
    # limit, and only a release that has this machine's archive.
    Write-Host 'Fetching latest release...'
    $latest = try { "$(Invoke-RestMethod -UseBasicParsing -Uri "https://onecli.sh/cli/version?os=windows&arch=$arch")" } catch { '' }
    if ($latest -notmatch '^v(\d+(\.\d+)*)\s') { throw 'could not determine latest release' }
    $version = $Matches[1]
    Write-Host "Latest version: $version"
  }

  $archive = "onecli_${version}_windows_${arch}.zip"
  $base = "https://github.com/$repo/releases/download/v$version"
  $tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("onecli-" + [System.Guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory -Path $tmp | Out-Null
  try {
    Write-Host "Downloading $archive..."
    try {
      Invoke-WebRequest -UseBasicParsing -Uri "$base/$archive" -OutFile (Join-Path $tmp $archive)
    } catch {
      throw "failed to download $archive. Check available releases at https://github.com/$repo/releases"
    }

    # Check the archive against the release's checksums.txt
    try {
      Invoke-WebRequest -UseBasicParsing -Uri "$base/checksums.txt" -OutFile (Join-Path $tmp 'checksums.txt')
    } catch {
      throw 'failed to download checksums.txt'
    }
    $want = ''
    foreach ($line in Get-Content (Join-Path $tmp 'checksums.txt')) {
      $parts = $line -split '\s+'
      if ($parts.Count -ge 2 -and $parts[1] -eq $archive) { $want = $parts[0] }
    }
    # Hashed and unpacked with .NET, not Get-FileHash and Expand-Archive: those
    # are script modules, and Windows PowerShell 5.1 cannot load them when it
    # was started from PowerShell 7 (it inherits 7's module path).
    $sha = [System.Security.Cryptography.SHA256]::Create()
    $stream = [System.IO.File]::OpenRead((Join-Path $tmp $archive))
    try {
      $got = -join ($sha.ComputeHash($stream) | ForEach-Object { $_.ToString('x2') })
    } finally {
      $stream.Close()
      $sha.Dispose()
    }
    if (-not $want -or $got -ne $want) {
      throw "$archive does not match its checksum, nothing was installed"
    }
    Write-Host 'Checksum verified'

    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [System.IO.Compression.ZipFile]::ExtractToDirectory((Join-Path $tmp $archive), (Join-Path $tmp 'out'))
    $binary = Join-Path $tmp 'out\onecli.exe'
    if (-not (Test-Path $binary)) { throw "onecli.exe is not in $archive" }

    $installDir = Join-Path $env:LOCALAPPDATA 'Programs\onecli'
    New-Item -ItemType Directory -Path $installDir -Force | Out-Null
    $target = Join-Path $installDir 'onecli.exe'
    try {
      Copy-Item -Path $binary -Destination $target -Force
    } catch {
      throw "could not write $target. Close any running onecli and try again."
    }
  } finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
  }

  Write-Host ''
  Write-Host "onecli $version installed to $target"

  # Ensure the install dir is in PATH: for new terminals (the user PATH) and
  # for this one. The user PATH is read and written as stored, so entries
  # like %USERPROFILE%\... keep their variables: [Environment]'s own Path
  # methods would write them back expanded, for good.
  $pathAdded = $false
  $envKey = 'registry::HKEY_CURRENT_USER\Environment'
  $userPath = (Get-Item -LiteralPath $envKey).GetValue('Path', '', 'DoNotExpandEnvironmentNames')
  if (($userPath -split ';') -notcontains $installDir) {
    Set-ItemProperty -LiteralPath $envKey -Name Path -Type ExpandString -Value ($userPath.TrimEnd(';') + ';' + $installDir).TrimStart(';')
    # Setting a user variable through [Environment] tells Windows the
    # environment changed, so terminals opened from now on see the new PATH.
    [Environment]::SetEnvironmentVariable('ONECLI_INSTALL', '1', 'User')
    [Environment]::SetEnvironmentVariable('ONECLI_INSTALL', [NullString]::Value, 'User')
    $pathAdded = $true
    Write-Host 'PATH configured for your user account'
  }
  if (($env:Path -split ';') -notcontains $installDir) {
    $env:Path = "$installDir;$env:Path"
  }

  # Verify installation
  Write-Host ''
  & $target version
  if ($LASTEXITCODE -ne 0) { throw "the onecli just installed does not run on this machine" }

  Write-Host ''
  Write-Host 'Get started:'
  Write-Host '  Easiest: paste the prompt from your OneCLI dashboard into your agent. It runs the rest.'
  Write-Host ''
  Write-Host '  Or by hand:'
  Write-Host '  onecli login                    # sign in once: it prints a link to approve in your browser'
  Write-Host '  onecli vaults list              # your vaults and their ids'
  Write-Host ''
  Write-Host '  onecli cannot yet connect an agent that runs on Windows itself. For that, use WSL.'

  if ($pathAdded) {
    Write-Host ''
    Write-Host 'Other terminals find onecli after you reopen them.'
  }
}

& {
  # Stop on the first error, in this block only: your session keeps its own setting.
  $ErrorActionPreference = 'Stop'
  $ProgressPreference = 'SilentlyContinue' # the progress bar makes downloads many times slower
  # Windows PowerShell 5.1 can default to TLS 1.0, which GitHub refuses.
  [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
  try {
    Install-OneCLI
  } catch {
    # On stderr, like install.sh: start.ps1 hides this script's other output,
    # and the reason still reaches the person.
    $Host.UI.WriteErrorLine("`nError: $($_.Exception.Message)")
    # Run as a file, the caller needs the exit code. Piped into iex there is
    # no file, and `exit` would close the person's terminal.
    if ($PSCommandPath) { exit 1 }
  }
}
