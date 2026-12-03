# OneCLI CLI for Windows - manage agents, secrets, and configuration from the terminal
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
    # The tag the "latest" release link redirects to: no GitHub API call, so
    # no rate limit.
    Write-Host 'Fetching latest release...'
    $request = [System.Net.WebRequest]::Create("https://github.com/$repo/releases/latest")
    $request.Method = 'HEAD'
    $request.AllowAutoRedirect = $false
    $response = $request.GetResponse()
    $location = $response.Headers['Location']
    $response.Close()
    if ($location -notmatch '/tag/v(\d+(\.\d+)*)$') { throw 'could not determine latest release' }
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
  # for this one.
  $pathAdded = $false
  $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
  if (-not $userPath) { $userPath = '' }
  if (($userPath -split ';') -notcontains $installDir) {
    [Environment]::SetEnvironmentVariable('Path', ($userPath.TrimEnd(';') + ';' + $installDir).TrimStart(';'), 'User')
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
  Write-Host '  onecli items                    # what an agent can use'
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
    Write-Host ''
    Write-Host "Error: $($_.Exception.Message)" -ForegroundColor Red
    # Run as a file, the caller needs the exit code. Piped into iex there is
    # no file, and `exit` would close the person's terminal.
    if ($PSCommandPath) { exit 1 }
  }
}
