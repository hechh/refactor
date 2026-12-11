[CmdletBinding()]
param(
    [string]$ChangeDir,
    [switch]$BeforePropose,
    [switch]$RequireImplementation
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$failures = [System.Collections.Generic.List[string]]::new()

function Get-Record {
    param([string]$Text, [string]$Key)
    $pattern = '(?m)^<!--[ \t]*' + [regex]::Escape($Key) + ':[ \t]*([^<>\r\n]+?)[ \t]*-->[ \t]*\r?$'
    $records = [regex]::Matches($Text, $pattern)
    if ($records.Count -eq 1) { return $records[0].Groups[1].Value.Trim() }
    return ''
}

function Test-PathContract {
    # The contract is data, not a second list of paths in the checker.
    $sections = @(Get-ChildItem -LiteralPath (Join-Path $root '.agents/rules') -Filter '*.md' -File |
        ForEach-Object {
            $text = Get-Content -LiteralPath $_.FullName -Raw -Encoding UTF8
            [regex]::Matches($text, '(?ms)^<!-- workflow-path-contract -->\r?\n(.*?)^<!-- /workflow-path-contract -->[ \t]*\r?$')
        })
    if ($sections.Count -ne 1) {
        $failures.Add('Expected exactly one bounded workflow path contract.')
        return
    }

    $rows = $sections[0].Groups[1].Value.Trim() -split '\r?\n'
    $required = 0
    foreach ($row in ($rows | Select-Object -Skip 2)) {
        if ($row -notmatch '^\|[^|]+\|([^|]+)\|\s*(required|on-demand|pattern)\s*\|$') {
            $failures.Add("Malformed path contract row: $row")
            continue
        }
        $cell = $Matches[1]
        $mode = $Matches[2]
        $paths = [regex]::Matches($cell, '`([^`]+)`')
        if ($paths.Count -eq 0) { $failures.Add("Missing code-formatted path: $row") }
        foreach ($entry in $paths) {
            $relative = $entry.Groups[1].Value
            if ($mode -eq 'pattern') {
                if ($relative -notmatch '<[^>]+>') { $failures.Add("Missing placeholder: $relative") }
                continue
            }
            if ($relative -notmatch '^[\w.-]+(?:/[\w.-]+)*/?$' -or ($relative -split '/') -contains '..') {
                $failures.Add("Expected a concrete repository-relative path: $relative")
                continue
            }
            if ($mode -eq 'required') {
                $required++
                $type = if ($relative.EndsWith('/')) { 'Container' } else { 'Leaf' }
                if ($RequireImplementation -and !(Test-Path -LiteralPath (Join-Path $root $relative) -PathType $type)) {
                    $failures.Add("Required implementation path missing or wrong type: $relative")
                }
            }
        }
    }
    if ($required -eq 0) { $failures.Add('No required implementation paths declared.') }
}

function Test-ChangeArtifacts {
    param([string]$Directory)
    $baselinePath = Join-Path $Directory '01-requirements-baseline.md'
    $annexPath = Join-Path $Directory '02-ddd-architecture.md'
    $designPath = Join-Path $Directory 'design.md'
    $hasAnnex = Test-Path -LiteralPath $annexPath -PathType Leaf
    $hasDesign = Test-Path -LiteralPath $designPath -PathType Leaf

    if ($BeforePropose) {
        $baseline = if (Test-Path -LiteralPath $baselinePath -PathType Leaf) {
            Get-Content -LiteralPath $baselinePath -Raw -Encoding UTF8
        } else { '' }
        if ((Get-Record $baseline 'req-status') -cne 'confirmed' -or
            !(Get-Record $baseline 'req-start') -or !(Get-Record $baseline 'req-confirmation')) {
            $failures.Add('Confirmed requirements baseline with separate start and confirmation records is required before proposal.')
        }
        $selection = Get-Record $baseline 'ddd-selection'
        if ($selection -cnotin @('enabled', 'disabled')) {
            $failures.Add('Record the DDD selection before proposal: enabled or disabled.')
        } elseif ($selection -ceq 'enabled' -and !$hasAnnex) {
            $failures.Add('DDD was selected but the annex is missing.')
        } elseif ($selection -ceq 'disabled' -and $hasAnnex) {
            $failures.Add('DDD is disabled but an annex exists.')
        }
    }

    # A draft or confirmed annex can precede design; only a confirmed annex can feed it.
    if ($hasAnnex) {
        $annex = Get-Content -LiteralPath $annexPath -Raw -Encoding UTF8
        $state = Get-Record $annex 'ddd-annex-status'
        if ($state -cnotin @('draft', 'confirmed') -or !(Get-Record $annex 'ddd-start')) {
            $failures.Add('DDD annex requires a valid status and an explicit start record.')
        }
        if ($state -ceq 'confirmed') {
            if (!(Get-Record $annex 'ddd-confirmation')) { $failures.Add('DDD annex confirmation record is missing.') }
            foreach ($section in @('domain', 'ports', 'transaction', 'impact')) {
                if ($annex -notmatch ('(?m)^<!-- ddd-annex: ' + $section + ' -->[ \t]*\r?$')) {
                    $failures.Add("DDD annex section missing: $section")
                }
            }
        } elseif ($BeforePropose -or $hasDesign -or
            (Test-Path -LiteralPath (Join-Path $Directory 'proposal.md') -PathType Leaf) -or
            (Test-Path -LiteralPath (Join-Path $Directory 'tasks.md') -PathType Leaf)) {
            $failures.Add('DDD annex is not confirmed; do not generate or use downstream artifacts.')
        }
    }
    # A revision can replace stale design output after its inputs have passed the preflight.
    if ($hasDesign -and !$BeforePropose) {
        $design = Get-Content -LiteralPath $designPath -Raw -Encoding UTF8
        $expected = if ($hasAnnex) { 'enabled' } else { 'disabled' }
        # Status is inline in the design template; reject duplicate and contradictory declarations.
        $statuses = [regex]::Matches($design, '<!--[ \t]*ddd-status:[ \t]*([^<>\r\n]*?)[ \t]*-->')
        if ($statuses.Count -ne 1 -or $statuses[0].Groups[1].Value -cne $expected) {
            $failures.Add("Design must declare exactly one matching DDD status: $expected.")
        }
    }
}

Test-PathContract
if ($BeforePropose -and !$ChangeDir) { $failures.Add('-BeforePropose requires the selected -ChangeDir.') }
if ($ChangeDir) {
    if (Test-Path -LiteralPath $ChangeDir -PathType Container) { Test-ChangeArtifacts $ChangeDir }
    else { $failures.Add("Change directory not found: $ChangeDir") }
}

if ($failures.Count) {
    $failures | ForEach-Object { [Console]::Error.WriteLine($_) }
    exit 1
}
if (!$RequireImplementation) { Write-Output 'Implementation paths not checked; use -RequireImplementation for code candidates.' }
Write-Output 'Workflow structure check: OK. This does not establish authorization or acceptance.'
