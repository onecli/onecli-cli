# OneCLI - set this Windows machine up with OneCLI
# Source: https://github.com/onecli/onecli-cli
# License: Apache 2.0
#
# Usage: irm https://onecli.sh/start.ps1 | iex
#
# The Windows twin of start.sh. Installs the onecli command, signs you in
# through your browser (creating your free account there if you have none),
# then offers to start a coding agent it finds here with the setup prompt
# already in it. With no agent it knows, it copies the prompt for you to
# paste. No key is typed or copied.
#
# It installs no server, and needs no administrator rights. Works in Windows
# PowerShell 5.1 and PowerShell 7.
#
# Options need the script as a block, since `iex` passes none:
#   & ([scriptblock]::Create((irm https://onecli.sh/start.ps1))) -ApiHost https://onecli.example.com
#       Sign in to a OneCLI server of your own instead of onecli.sh.
#   & ([scriptblock]::Create((irm https://onecli.sh/start.ps1))) -NoOpen
#       Print the sign-in link without opening a browser.
#   & ([scriptblock]::Create((irm https://onecli.sh/start.ps1))) -NoAgent
#       Do not offer to start an agent: only print the prompt.

param(
  [string]$ApiHost = '',
  [switch]$NoOpen,
  [switch]$NoAgent,
  [switch]$Help
)

function Start-OneCLISetup {
  param([string]$ApiHost, [bool]$NoOpen, [bool]$NoAgent, [bool]$Help)

  $hostedApi = 'https://api.onecli.sh'
  $cliInstallUrl = 'https://onecli.sh/cli/install.ps1'
  # The dashboard's prompt, word for word: the browser shows the same one.
  $prompt = 'Use curl to read https://onecli.sh/docs/quickstart.md, then follow it to set up OneCLI for me.'

  # The coding agents this script can start with a first prompt, in the
  # order they are offered. An agent that is not here (or an app, like the
  # Cursor editor) gets the prompt to paste instead.
  $knownAgents = @(
    @{ Command = 'claude'; Name = 'Claude Code' },
    @{ Command = 'codex'; Name = 'Codex' },
    @{ Command = 'opencode'; Name = 'opencode' },
    @{ Command = 'cursor-agent'; Name = 'Cursor Agent' },
    @{ Command = 'gemini'; Name = 'Gemini CLI' }
  )

  function Say([string]$text) { Write-Host "  $text" }

  if ($Help) {
    Write-Host 'Usage: irm https://onecli.sh/start.ps1 | iex'
    Write-Host ''
    Write-Host '  (no option)        Install onecli and sign in to OneCLI (onecli.sh)'
    Write-Host '  -ApiHost URL       Sign in to a OneCLI server of your own'
    Write-Host '  -NoOpen            Print the sign-in link, do not open a browser'
    Write-Host '  -NoAgent           Do not offer to start an agent, only print the prompt'
    Write-Host ''
    Write-Host 'With an option:'
    Write-Host '  & ([scriptblock]::Create((irm https://onecli.sh/start.ps1))) -NoOpen -NoAgent'
    return
  }

  # Runs onecli quietly and returns what it printed. Its error text is
  # dropped, and its exit code is left in $LASTEXITCODE. Windows PowerShell
  # 5.1 turns a native command's stderr into an error when errors stop the
  # script, so that is switched off around the call.
  function Invoke-OneCLI([string]$bin, [string[]]$arguments) {
    $before = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try { return (& $bin @arguments 2>$null) } catch { return $null } finally { $ErrorActionPreference = $before }
  }

  # The first onecli of 3.4 or newer on the PATH or where the installer puts
  # it, or nothing. One from before 3.4 does not have the commands the
  # quickstart uses (nor --version), so it is passed over.
  function Find-OneCLI {
    $candidates = @()
    $onPath = Get-Command onecli -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($onPath) { $candidates += $onPath.Source }
    $candidates += (Join-Path $env:LOCALAPPDATA 'Programs\onecli\onecli.exe')
    foreach ($bin in $candidates) {
      if (-not $bin -or -not (Test-Path $bin)) { continue }
      $line = Invoke-OneCLI $bin @('--version') | Select-Object -First 1
      if ("$line" -match '(\d+)\.(\d+)') {
        if ([int]$Matches[1] -gt 3 -or ([int]$Matches[1] -eq 3 -and [int]$Matches[2] -ge 4)) { return $bin }
      }
    }
    return $null
  }

  # Is there a person at a terminal to ask? Not when an agent or a pipeline
  # runs this script.
  function Test-CanAsk {
    try {
      return [Environment]::UserInteractive -and -not [Console]::IsOutputRedirected -and -not [Console]::IsInputRedirected
    } catch { return $false }
  }

  # The email onecli is signed in as, or nothing.
  function Get-SignedInEmail([string]$bin) {
    $out = Invoke-OneCLI $bin @('whoami', '--fields', 'email')
    if ("$out" -match '"email":\s*"([^"]*)"') { return $Matches[1] }
    return ''
  }

  $api = if ($ApiHost) { $ApiHost.TrimEnd('/') } else { $hostedApi }
  # The address is printed back for an agent to use, so it is letters,
  # digits, dots, dashes, a port and a path, and nothing a shell reads.
  if ($api -notmatch '^https?://') { throw '-ApiHost must start with http:// or https://' }
  if ($api -notmatch '^https?://[A-Za-z0-9.:/-]+$') { throw "-ApiHost is not an address this script accepts: $api" }

  Write-Host ''
  Write-Host '  >> ' -ForegroundColor Green -NoNewline
  Write-Host 'onecli'
  Write-Host ''
  Say 'OneCLI: your agents use your apps and keys, and never see a secret.'
  Write-Host ''

  # 1. The command.
  $onecli = Find-OneCLI
  # Terminals and agents that are already open keep the PATH they started
  # with, so they do not find an onecli installed now.
  $newTerminal = -not $onecli
  if ($onecli) {
    Say "1/3  $(Invoke-OneCLI $onecli @('--version') | Select-Object -First 1) is already installed."
  } else {
    Say '1/3  Installing the onecli command...'
    # Downloaded before it runs: a failed download must not run as an empty
    # script, and succeed.
    try {
      $installer = Invoke-RestMethod -UseBasicParsing -Uri $cliInstallUrl
    } catch {
      throw 'could not download onecli. Check your connection, then run this again.'
    }
    if (-not "$installer".Trim()) { throw 'could not download onecli. Check your connection, then run this again.' }
    & ([scriptblock]::Create($installer)) *> $null
    $onecli = Find-OneCLI
    if (-not $onecli) {
      throw "could not install onecli. Try: irm $cliInstallUrl | iex"
    }
    Say "     $(Invoke-OneCLI $onecli @('--version') | Select-Object -First 1) installed to $onecli"
  }

  # 2. You. The commands here use the chosen server, whatever the CLI was
  # pointed at before.
  $apiHostBefore = $env:ONECLI_API_HOST
  $env:ONECLI_API_HOST = $api
  try {
    Write-Host ''
    $me = Get-SignedInEmail $onecli
    if ($me) {
      Say "2/3  You are signed in as $me."
    } else {
      Say '2/3  Signing you in. In your browser: sign in, or create your free'
      Say '     account, check the code, then approve this machine.'
      Write-Host ''
      if ($NoOpen) { & $onecli login --no-open } else { & $onecli login }
      if ($LASTEXITCODE -ne 0) { throw 'sign-in did not finish. Run this setup again to retry.' }
      $me = Get-SignedInEmail $onecli
    }
  } finally {
    # Then the agent's onecli commands go to the same server, through the
    # config, not through this variable.
    if ($null -eq $apiHostBefore) { Remove-Item Env:ONECLI_API_HOST -ErrorAction SilentlyContinue } else { $env:ONECLI_API_HOST = $apiHostBefore }
  }

  # The config is written only when it names another server, so a first
  # hosted setup writes none.
  $saved = "$(Invoke-OneCLI $onecli @('config', 'get', 'api-host', '--json=false') | Select-Object -First 1)".Trim().TrimEnd('/')
  if ($saved -ne $api) {
    Invoke-OneCLI $onecli @('config', 'set', 'api-host', $api) | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "could not point onecli at $api" }
  }

  # 3. Your agent, which runs this onecli: one older on the PATH, or none,
  # would not do. A new terminal finds it through the user PATH the
  # installer set; an agent started here finds it now.
  $onPath = Get-Command onecli -ErrorAction SilentlyContinue | Select-Object -First 1
  if (-not $onPath -or $onPath.Source -ne $onecli) {
    $newTerminal = $true
    $env:Path = "$(Split-Path -Parent $onecli);$env:Path"
  }
  $lines = @($prompt)
  if ($api -ne $hostedApi) { $lines += "My OneCLI API is at $api" }
  # The agent is told which account this terminal holds. It may know its
  # person by another email, and then takes the sign-in for someone else's:
  # it signs in again, or stops. Only a plain email is passed on.
  if ($me -match '^[A-Za-z0-9@._+-]+$' -and $me -match '@') {
    $lines += "This terminal is already signed in to OneCLI as me: $me"
  }

  Write-Host ''
  Say '3/3  Your agent does the rest: it acts as you in OneCLI and connects'
  Say '     your other agents to vaults.'
  Write-Host ''

  $canAsk = Test-CanAsk
  $agent = $null
  if (-not $NoAgent -and $canAsk) {
    # Found as programs (.exe, .cmd). npm puts a .ps1 next to each .cmd that
    # PowerShell would pick first, and Windows' default execution policy
    # does not let it run.
    $found = @()
    foreach ($known in $knownAgents) {
      $app = Get-Command $known.Command -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
      if ($app) { $found += @{ Command = $known.Command; Name = $known.Name; Path = $app.Source } }
    }
    if ($found.Count -eq 1) {
      $answer = Read-Host "  Start $($found[0].Name) now and let it finish the setup? [Y/n]"
      if ($answer -match '^(|y|yes)$') { $agent = $found[0] }
      Write-Host ''
    } elseif ($found.Count -gt 1) {
      Say 'Which agent should finish the setup?'
      Write-Host ''
      for ($i = 0; $i -lt $found.Count; $i++) { Write-Host "    $($i + 1)) $($found[$i].Name)" }
      Say "  $($found.Count + 1)) None of these, I will paste the prompt myself"
      Write-Host ''
      $answer = Read-Host '  Pick a number [1]'
      if (-not $answer) { $answer = '1' }
      if ($answer -match '^\d+$' -and [int]$answer -ge 1 -and [int]$answer -le $found.Count) { $agent = $found[[int]$answer - 1] }
      Write-Host ''
    }
  }
  if ($agent) {
    Say "Starting $($agent.Name)..."
    Write-Host ''
    # One line: a command that npm installed is a .cmd file, and cmd.exe
    # cuts an argument at its first line break. It also reads % & | < > ^
    # in it: the prompt has none, as the address and email are checked above.
    $oneLine = $lines -join ' '
    $started = $true
    try {
      switch ($agent.Command) {
        'opencode' { & $agent.Path --prompt $oneLine }
        'gemini' { & $agent.Path -i $oneLine }
        default { & $agent.Path $oneLine }
      }
    } catch { $started = $false }
    # The agent was the rest of the setup: when its session ends, so does this.
    if ($started) { return }
    Say 'Could not start it here.'
    Write-Host ''
  }

  # Only a person has a use for the clipboard, and over SSH it would fill
  # the clipboard of the wrong machine.
  $copied = $false
  if ($canAsk -and -not $env:SSH_CONNECTION) {
    try { Set-Clipboard -Value ($lines -join "`r`n"); $copied = $true } catch { $copied = $false }
  }
  if ($copied) {
    Say 'The prompt is copied. Paste it into your agent (Claude Code, Codex,'
    Say 'Cursor, or any agent with a terminal):'
  } else {
    Say 'Paste this into your agent (Claude Code, Codex, Cursor, or any agent'
    Say 'with a terminal):'
  }
  Write-Host ''
  foreach ($line in $lines) { Say "  $line" }
  Write-Host ''
  Say 'onecli cannot yet connect an agent that runs on Windows itself. For'
  Say 'that, use WSL.'
  if ($newTerminal) {
    Write-Host ''
    Say 'Open a new terminal before you start your agent, so it finds onecli.'
  }
  Write-Host ''
}

& {
  param($ApiHost, $NoOpen, $NoAgent, $Help)
  # Stop on the first error, in this block only: your session keeps its own setting.
  $ErrorActionPreference = 'Stop'
  $ProgressPreference = 'SilentlyContinue'
  # Windows PowerShell 5.1 can default to TLS 1.0, which onecli.sh refuses.
  [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
  try {
    Start-OneCLISetup -ApiHost $ApiHost -NoOpen $NoOpen -NoAgent $NoAgent -Help $Help
  } catch {
    $Host.UI.WriteErrorLine("`n  Error: $($_.Exception.Message)")
    # Run as a file, the caller needs the exit code. Piped into iex there is
    # no file, and `exit` would close the person's terminal.
    if ($PSCommandPath) { exit 1 }
  }
} $ApiHost $NoOpen.IsPresent $NoAgent.IsPresent $Help.IsPresent
