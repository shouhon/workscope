#requires -Version 7.0

# 呼び出し元とモード別の実行空間で同じ検査を使う。
function Assert-Acceptance([bool] $Condition, [string] $Message) {
    if (-not $Condition) { throw $Message }
}

# 一時リポジトリの指定した一項目だけを制限する。子や既存の作業ツリーへ継承しない。
function Invoke-WithDeniedAccess([string] $Path, [System.Security.AccessControl.FileSystemRights] $Rights, [scriptblock] $Action) {
    $original = Get-Acl -LiteralPath $Path
    $restricted = Get-Acl -LiteralPath $Path
    $sid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User
    $restricted.AddAccessRule([System.Security.AccessControl.FileSystemAccessRule]::new($sid, $Rights, 'Deny'))
    try {
        Set-Acl -LiteralPath $Path -AclObject $restricted
        & $Action
    }
    finally { Set-Acl -LiteralPath $Path -AclObject $original }
}

function Assert-TrustRecoveryAdvice([string] $Text) {
    foreach ($needed in @('実行環境が承認', '読み取り専用 check', '編集前の begin', '停止', '既存の開始記録は取り直さず', '編集後に作った記録で過去の変更を検証済みにしない', 'workscope --help')) {
        Assert-Acceptance ($Text.Contains($needed)) "バイナリの診断に必要な案内がありません: $needed"
    }
}

function Assert-HeadChangeAdvice([string] $Text) {
    foreach ($needed in @('完全な照合には開始時と同じHEADが必要', 'コミット前に最終の check', '開始記録を保持', '以前の照合結果を現在の状態の成功結果として扱わ', 'コミットと対象差分を別途確認', 'この実行では完全照合できていない', '編集後の begin --replace', '--verbose')) {
        Assert-Acceptance ($Text.Contains($needed)) "HEAD変更時の案内がありません: $needed"
    }
}

function Invoke-Captured([string] $File, [string] $Directory, [string[]] $Arguments) {
    $start = [System.Diagnostics.ProcessStartInfo]::new()
    $start.FileName = $File
    $start.WorkingDirectory = $Directory
    $start.UseShellExecute = $false
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $start.StandardOutputEncoding = [System.Text.Encoding]::UTF8
    $start.StandardErrorEncoding = [System.Text.Encoding]::UTF8
    foreach ($argument in $Arguments) { $start.ArgumentList.Add($argument) }
    # 呼出元のGit設定用環境変数を、一時リポジトリへ持ち込まない。
    foreach ($key in @($start.Environment.Keys)) {
        if ($key.StartsWith('GIT_', [System.StringComparison]::OrdinalIgnoreCase)) {
            $null = $start.Environment.Remove($key)
        }
    }
    $start.Environment['GIT_OPTIONAL_LOCKS'] = '0'
    $start.Environment['GIT_TERMINAL_PROMPT'] = '0'
    # 診断語句の確認を、利用者のGitの表示言語に依存させない。
    $start.Environment['LC_ALL'] = 'C'
    $start.Environment['LANGUAGE'] = 'C'
    $process = [System.Diagnostics.Process]::new()
    $process.StartInfo = $start
    try {
        $null = $process.Start()
        $stdout = $process.StandardOutput.ReadToEndAsync()
        $stderr = $process.StandardError.ReadToEndAsync()
        $process.WaitForExit()
        return @{ Code = $process.ExitCode; Text = $stdout.GetAwaiter().GetResult(); Error = $stderr.GetAwaiter().GetResult() }
    }
    finally { $process.Dispose() }
}

function Invoke-FixtureGit([string] $Directory, [string[]] $Arguments) {
    $response = Invoke-Captured 'git' $Directory (@('--no-optional-locks', '-C', $Directory, '-c', 'core.fsmonitor=false', '-c', 'core.untrackedCache=false') + $Arguments)
    Assert-Acceptance ($response.Code -eq 0) "一時リポジトリのGit操作に失敗しました: $($response.Error)"
    return $response.Text.TrimEnd("`r", "`n")
}

function Write-Fixture([string] $Directory, [string] $Name, [string] $Text) {
    $path = Join-Path $Directory $Name
    $null = [System.IO.Directory]::CreateDirectory([System.IO.Path]::GetDirectoryName($path))
    [System.IO.File]::WriteAllText($path, $Text, [System.Text.UTF8Encoding]::new($false))
}

function Test-Progress([string] $Text) {
    if ($Text -eq '') { return $true }
    $pattern = '^進捗: (Git待ち: git [A-Za-z0-9 =<>_./伏字-]+|処理の準備|Git作業場所の確認|許容範囲の確認|開始記録の確認|ファイル走査|許容範囲の再確認|開始記録の保存|開始後の変更の照合|開始記録の再確認|処理終了) \| 確認済みファイル: [0-9]+件 \| 取得: [0-2]/2回目 \| 経過: [0-9]+\.[0-9]秒$'
    foreach ($line in $Text.TrimEnd("`r", "`n").Split("`n")) {
        if ($line.TrimEnd("`r") -cnotmatch $pattern) { return $false }
    }
    return $true
}

function Test-CommandStderr([string] $Text, [int] $Code) {
    if ($Code -eq 2) {
        $advice = @(
            'workscope自身の終了コード: 2（判定不能）。1（範囲外の変更あり）とは区別してください。',
            'pwsh -Command の外側では1になることがあります。非対話実行ではCLI直後に $workscopeExit = $LASTEXITCODE を保持し、最後に exit $workscopeExit で返してください。',
            '対話中は $LASTEXITCODE を確認してください。exit はシェルを終了します。実行例: workscope check --help',
            ''
        ) -join "`n"
        if (-not $Text.EndsWith($advice, [System.StringComparison]::Ordinal)) { return $false }
        $Text = $Text.Substring(0, $Text.Length - $advice.Length)
    }
    return (Test-Progress $Text)
}

function Assert-PowerShellExit([string] $Directory, [string[]] $Arguments, [int] $Code, [string] $Status) {
    $pwsh = Join-Path $PSHOME 'pwsh.exe'
    $quotedFile = "'" + $executable.Replace("'", "''") + "'"
    $quotedArguments = @($Arguments | ForEach-Object { "'" + $_.Replace("'", "''") + "'" }) -join ' '
    $call = "& $quotedFile $quotedArguments"
    $forward = $call + '; $workscopeExit = $LASTEXITCODE; exit $workscopeExit'
    $processJSON = '$text = ' + $call + '; $workscopeExit = $LASTEXITCODE; $result = $text | ConvertFrom-Json; $result | Select-Object status, coverage, counts | ConvertTo-Json -Depth 5'
    foreach ($command in @($forward, ($processJSON + '; exit $workscopeExit'))) {
        $response = Invoke-Captured $pwsh $Directory @('-NoProfile', '-NonInteractive', '-Command', $command)
        Assert-Acceptance ($response.Code -eq $Code -and (Test-CommandStderr $response.Error $Code)) "PowerShellへ終了コード${Code}を引き継げません: $($response.Code) $($response.Error)"
        $data = ConvertFrom-Json -InputObject $response.Text -AsHashtable
        Assert-Acceptance ($data.status -ceq $Status -and $data.coverage.complete -eq ($Code -in @(0, 1))) 'PowerShell経由で判定または照合の完全性が変わりました。'
    }
    if ($Code -eq 2) {
        # 案内を省いた呼び出しとの差を、同じ判定不能の入力で再現する。
        foreach ($case in @(@{ Command = $call; Code = 1 }, @{ Command = $processJSON; Code = 0 })) {
            $response = Invoke-Captured $pwsh $Directory @('-NoProfile', '-NonInteractive', '-Command', $case.Command)
            $data = ConvertFrom-Json -InputObject $response.Text -AsHashtable
            Assert-Acceptance ($response.Code -eq $case.Code -and $data.status -ceq 'unknown' -and
                -not $data.coverage.complete -and (Test-CommandStderr $response.Error 2)) '引き継ぎがない場合のPowerShellの変換と、CLI自身の終了コード2の案内を確認できません。'
        }
    }
}

function Invoke-JSON([string] $Directory, [string[]] $Arguments, [int] $Code, [string] $Status) {
    $response = Invoke-Captured $executable $Directory ($Arguments + @('--json'))
    Assert-Acceptance ($response.Code -eq $Code -and (Test-CommandStderr $response.Error $Code)) "終了コードまたは標準エラーが不正です: $($response.Code) $($response.Error) $($response.Text)"
    # Parseは後続のJSONや診断文も拒否する。ConvertFrom-Jsonだけで件数を判断しない。
    $document = [System.Text.Json.JsonDocument]::Parse($response.Text)
    try {
        Assert-Acceptance ($document.RootElement.ValueKind -eq [System.Text.Json.JsonValueKind]::Object) 'JSONがオブジェクト1件ではありません。'
    }
    finally { $document.Dispose() }
    $data = ConvertFrom-Json -InputObject $response.Text -AsHashtable
    foreach ($field in @('schema_version', 'tool', 'command', 'status', 'baseline_id', 'root', 'coverage', 'preexisting_changes', 'changes_since_begin', 'index_changes', 'out_of_scope_changes', 'issues')) {
        Assert-Acceptance ($data.ContainsKey($field)) "JSONの固定項目 $field がありません。"
    }
    Assert-Acceptance ($data.schema_version -eq 1 -and $data.tool -ceq 'workscope' -and $data.command -ceq $Arguments[0] -and $data.status -ceq $Status) 'JSONの識別情報または状態が不正です。'
    foreach ($field in @('preexisting_changes', 'changes_since_begin', 'index_changes', 'out_of_scope_changes', 'issues')) {
        Assert-Acceptance ($data[$field] -is [array]) "$field が配列ではありません。"
    }
    return @{ Data = $data; Text = $response.Text }
}

function Invoke-Summary([string] $Directory, [string[]] $Arguments, [int] $Code, [string] $Status) {
    $response = Invoke-Captured $executable $Directory ($Arguments + @('--json-summary'))
    Assert-Acceptance ($response.Code -eq $Code -and (Test-CommandStderr $response.Error $Code)) "要約の終了コードまたは標準エラーが不正です: $($response.Code) $($response.Error) $($response.Text)"
    $document = [System.Text.Json.JsonDocument]::Parse($response.Text)
    try {
        Assert-Acceptance ($document.RootElement.ValueKind -eq [System.Text.Json.JsonValueKind]::Object) '要約がJSONオブジェクト1件ではありません。'
    }
    finally { $document.Dispose() }
    $data = ConvertFrom-Json -InputObject $response.Text -AsHashtable
    foreach ($field in @('schema_version', 'tool', 'command', 'status', 'baseline_id', 'root', 'coverage', 'counts', 'issues')) {
        Assert-Acceptance ($data.ContainsKey($field)) "要約の固定項目 $field がありません。"
    }
    Assert-Acceptance ($data.schema_version -eq 1 -and $data.tool -ceq 'workscope' -and $data.command -ceq $Arguments[0] -and $data.status -ceq $Status) '要約の識別情報または状態が不正です。'
    foreach ($field in @('preexisting_changes', 'changes_since_begin', 'index_changes', 'out_of_scope_changes')) {
        Assert-Acceptance (-not $data.ContainsKey($field) -and $data.counts.ContainsKey($field)) "要約に明細があるか、件数 $field がありません。"
    }
    Assert-Acceptance ($data.issues -is [array] -and $data.counts.issues -eq $data.issues.Count) '要約の問題一覧・件数が不正です。'
    if ($data.coverage.complete) {
        Assert-Acceptance (-not $data.ContainsKey('observed_counts')) '完全な照合に下限の件数があります。'
    } else {
        Assert-Acceptance ($data.ContainsKey('observed_counts')) '不完全な照合に検出済みの件数がありません。'
        foreach ($field in @('changes_since_begin', 'index_changes', 'out_of_scope_changes')) {
            Assert-Acceptance ($null -eq $data.counts[$field]) "不完全な照合の総件数 $field がnullではありません。"
        }
    }
    return @{ Data = $data; Text = $response.Text }
}

function Get-ProtectedState([string] $Directory, [bool] $IncludeBaseline = $true) {
    $paths = @('config.toml', '.gitignore', 'Src/変更 日本語.txt', 'Src/削除.txt', 'Src/追加 日本語.txt', 'Src2/別.txt', 'index-only.txt', '未追跡 空白.txt', '新規/配下/追加.txt', 'ignored/hidden.txt', '.playwright-mcp/first.log', '.playwright-mcp/second.log', '.playwright-mcp/new.secret', '.git') |
        ForEach-Object { Join-Path $Directory $_ }
    $index = Invoke-FixtureGit $Directory @('rev-parse', '--path-format=absolute', '--git-path', 'index')
    $gitDirectory = Invoke-FixtureGit $Directory @('rev-parse', '--absolute-git-dir')
    $commonDirectory = Invoke-FixtureGit $Directory @('rev-parse', '--path-format=absolute', '--git-common-dir')
    $config = Join-Path $commonDirectory 'config'
    Assert-Acceptance ((Test-Path -LiteralPath $index -PathType Leaf) -and (Test-Path -LiteralPath $config -PathType Leaf)) '比較対象のインデックスまたは共通Git設定が見つかりません。'
    $paths += @($index, $config, (Join-Path $gitDirectory 'HEAD'), (Join-Path $gitDirectory 'config.worktree'))
    if ($IncludeBaseline) {
        $paths += Join-Path $Directory '.workscope/baseline.json'
        $paths += @(Get-ChildItem -LiteralPath (Join-Path $Directory '.workscope') -Filter 'task-*.json' -File |
            Sort-Object Name | Select-Object -ExpandProperty FullName)
    }
    $hashes = [ordered]@{}
    foreach ($path in $paths) {
        $hashes[$path] = if (Test-Path -LiteralPath $path -PathType Leaf) {
            (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash
        } elseif (Test-Path -LiteralPath $path -PathType Container) { 'directory' } else { 'missing' }
    }
    return ConvertTo-Json -InputObject $hashes -Compress
}
