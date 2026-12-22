#requires -Version 7.0

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
if (-not $IsWindows) {
    throw '実行ファイルの受入確認はWindowsで実行してください。'
}
$executable = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../dist/workscope.exe')).Path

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

# この実行で作った一時領域だけを使用し、利用者のリポジトリは操作しない。
$temporary = [System.IO.Directory]::CreateTempSubdirectory('workscope-acceptance-').FullName
try {
    $emptyHooks = Join-Path $temporary '空のフック'
    $null = [System.IO.Directory]::CreateDirectory($emptyHooks)
    # 文書・ソース・Gitを参照できない場所でも、実行ファイル内の手順を取得できることを確認する。
    $binaryOnly = Join-Path $temporary '実行ファイルのみ'
    $null = [System.IO.Directory]::CreateDirectory($binaryOnly)
    $binaryExecutable = Join-Path $binaryOnly 'workscope.exe'
    Copy-Item -LiteralPath $executable -Destination $binaryExecutable
    $previousPath = $env:PATH
    try {
        $env:PATH = $binaryOnly
        foreach ($arguments in @(@('--help'), @('-h'), @('begin', '--help'), @('begin', '-h'), @('check', '--help'), @('check', '-h'), @('list', '--help'), @('list', '-h'))) {
            $response = Invoke-Captured $binaryExecutable $binaryOnly $arguments
            Assert-Acceptance ($response.Code -eq 0 -and $response.Error -eq '') 'バイナリ単体のヘルプを取得できません。'
            foreach ($needed in @('制限付き実行環境', '実行経路が使える場合だけ', '読み取り専用 check', '編集前の begin', 'status=recorded', 'baseline_id', '既存の開始記録は取り直さず', '停止', '編集後に作った記録で過去の変更を検証済みにしない', 'baseline_missing', 'パス文字列の一致で代用しない')) {
                Assert-Acceptance ($response.Text.Contains($needed)) "バイナリ単体のヘルプに必要な手順がありません: $needed"
            }
            foreach ($needed in @('pwsh -NoProfile -NonInteractive -Command', '$workscopeExit = $LASTEXITCODE', 'exit $workscopeExit', '対話中は $LASTEXITCODE', 'coverage.complete', '標準エラーの診断を捨てず')) {
                Assert-Acceptance ($response.Text.Contains($needed)) "バイナリ単体のヘルプにPowerShellの案内がありません: $needed"
            }
            if ($arguments[0] -ceq 'check') { Assert-HeadChangeAdvice $response.Text }
        }
        Assert-Acceptance (@(Get-ChildItem -LiteralPath $binaryOnly -Force).Count -eq 1) 'ヘルプが実行ファイル以外の状態を作成しました。'
    }
    finally { $env:PATH = $previousPath }

    # アクセス制御は変更せず、共有を許さないハンドルで参照不能を再現する。
    Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;
public static class WorkscopeTrustAcceptance {
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true, ExactSpelling = true)]
    public static extern SafeFileHandle CreateFileW(string name, uint access, uint share, IntPtr security, uint creation, uint flags, IntPtr template);
}
'@
    # 起動用コマンドを介さず、実行ファイル自身のGit失敗時の終了コードを確認する。
    $outsideGit = Join-Path $temporary 'Git外'
    $null = [System.IO.Directory]::CreateDirectory($outsideGit)
    foreach ($arguments in @(@('begin', '--allow', 'new.txt'), @('check'))) {
        $unknown = Invoke-JSON $outsideGit $arguments 2 'unknown'
        $message = $unknown.Data.issues[0].message
        Assert-Acceptance ($unknown.Data.issues[0].code -ceq 'git_not_repository' -and
            $message.Contains('失敗したGit操作: git rev-parse --show-toplevel') -and
            $message.Contains('原因:') -and $message.Contains('次の対処:') -and
            -not $unknown.Data.issues[0].ContainsKey('details') -and
            -not $message.Contains('パスSHA-256')) 'Git診断の分類または要約が不正です。'
        $verbose = Invoke-JSON $outsideGit ($arguments + @('--verbose')) 2 'unknown'
        Assert-Acceptance ($verbose.Data.issues[0].details.Contains('Gitの終了コード: 128') -and
            $verbose.Data.issues[0].details.Contains('not a git repository') -and
            $verbose.Data.issues[0].details.Contains('パスSHA-256')) '指定したGit診断の詳細がありません。'
        $summary = Invoke-Summary $outsideGit $arguments 2 'unknown'
        Assert-Acceptance ($null -eq $summary.Data.counts.preexisting_changes -and
            $summary.Data.issues[0].code -ceq 'git_not_repository') 'Git外の要約の件数・問題が不正です。'
    }
    Assert-Acceptance (-not (Test-Path -LiteralPath (Join-Path $outsideGit '.workscope'))) 'Git外で状態保存先を作成しました。'
    foreach ($mode in @('通常', 'worktree')) {
        $primary = Join-Path $temporary "$mode/主 作業"
        $null = [System.IO.Directory]::CreateDirectory($primary)
        $null = Invoke-FixtureGit $primary @('init', '-q', '--initial-branch=main', "--template=$emptyHooks")
        $null = Invoke-FixtureGit $primary @('config', 'core.autocrlf', 'false')
        $null = Invoke-FixtureGit $primary @('config', 'core.hooksPath', $emptyHooks)
        foreach ($name in @('config.toml', 'Src/変更 日本語.txt', 'Src/削除.txt', 'Src2/別.txt', 'index-only.txt')) {
            Write-Fixture $primary $name '開始時の本文'
        }
        Write-Fixture $primary '.gitignore' "ignored/`n"
        $null = Invoke-FixtureGit $primary @('add', '.')
        $commit = @('-c', 'user.name=workscope-test', '-c', 'user.email=test@example.invalid', '-c', 'commit.gpgsign=false', 'commit', '-qm', '受入確認')
        $null = Invoke-FixtureGit $primary $commit
        $directory = $primary
        if ($mode -eq 'worktree') {
            $directory = Join-Path $temporary "$mode/追加 作業ツリー"
            $null = Invoke-FixtureGit $primary @('worktree', 'add', '--detach', '-q', $directory)
        }
        $subdirectory = Join-Path $directory 'Src'
        Write-Fixture $directory 'config.toml' '開始前の変更'
        Write-Fixture $directory '未追跡 空白.txt' '開始前の未追跡'
        Write-Fixture $directory 'ignored/hidden.txt' '照合しない本文'
        $before = Get-ProtectedState $directory $false
        $emptyList = Invoke-Captured $executable $subdirectory @('list', '--json')
        $emptyData = ConvertFrom-Json -InputObject $emptyList.Text -AsHashtable
        Assert-Acceptance ($emptyList.Code -eq 0 -and $emptyList.Error -eq '' -and $emptyData.status -ceq 'listed' -and $emptyData.records.Count -eq 0 -and
            -not (Test-Path -LiteralPath (Join-Path $directory '.workscope'))) "$mode の記録前の一覧が不正です。"
        $lockedTrust = Join-Path $temporary "$mode/非公開の信頼先"
        $null = [System.IO.Directory]::CreateDirectory($lockedTrust)
        $trustLock = [WorkscopeTrustAcceptance]::CreateFileW($lockedTrust, [uint32]2147483648, 0, [IntPtr]::Zero, 3, 0x02000000, [IntPtr]::Zero)
        try {
            Assert-Acceptance (-not $trustLock.IsInvalid) '参照不能を再現するハンドルを取得できません。'
            foreach ($command in @('begin', 'check', 'list')) {
                $modes = if ($command -eq 'list') { @('', '--json') } else { @('', '--json', '--json-summary') }
                foreach ($outputMode in $modes) {
                    foreach ($verbose in @($false, $true)) {
                        $arguments = @($command, '--trust-repository', $lockedTrust)
                        if ($command -eq 'begin') { $arguments += @('--allow', 'Src') }
                        if ($command -ne 'list') { $arguments += '--no-progress' }
                        if ($outputMode -ne '') { $arguments += $outputMode }
                        if ($verbose) { $arguments += '--verbose' }
                        $response = Invoke-Captured $binaryExecutable $subdirectory $arguments
                        Assert-Acceptance ($response.Code -eq 2) "$mode の信頼先参照不能が終了コード2ではありません: $command $outputMode verbose=$verbose、実際=$($response.Code)"
                        if ($outputMode -eq '') {
                            $message = $response.Text + $response.Error
                        } else {
                            $document = [System.Text.Json.JsonDocument]::Parse($response.Text)
                            try {
                                Assert-Acceptance ($document.RootElement.ValueKind -eq [System.Text.Json.JsonValueKind]::Object) '診断が単一JSONではありません。'
                            }
                            finally { $document.Dispose() }
                            $data = ConvertFrom-Json -InputObject $response.Text -AsHashtable
                            Assert-Acceptance ((Test-CommandStderr $response.Error 2) -and $data.status -ceq 'unknown' -and $data.issues.Count -eq 1 -and
                                $data.issues[0].code -ceq 'trust_repository_unreadable' -and $data.issues[0].ContainsKey('details') -eq $verbose) '参照不能のJSON・詳細指定が不正です。'
                            $message = $data.issues[0].message
                        }
                        Assert-TrustRecoveryAdvice $message
                        Assert-Acceptance (-not ($response.Text + $response.Error).Contains('非公開の信頼先')) '信頼先の生のパスが診断に漏れました。'
                    }
                }
            }
        }
        finally { $trustLock.Dispose() }
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory $false) -and
            -not (Test-Path -LiteralPath (Join-Path $directory '.workscope'))) "$mode の参照不能の案内が記録・対象・Git状態を変更しました。"
        # 信頼先の誤りを分離し、記録・Git状態を変更しないことを実行ファイルで確認する。
        foreach ($case in @(
            @{ Trust = 'relative'; Code = 'invalid_trust_repository'; Stage = '引数の形式確認' },
            @{ Trust = (Join-Path $directory '存在しない信頼先'); Code = 'trust_repository_not_found'; Stage = '指定先の実体解決' },
            @{ Trust = (Join-Path $directory 'config.toml'); Code = 'trust_repository_not_directory'; Stage = '指定先の種類確認' },
            @{ Trust = $subdirectory; Code = 'trust_repository_mismatch'; Stage = 'Gitルートとの実体照合' }
        )) {
            foreach ($command in @('begin', 'check')) {
                $arguments = @($command, '--trust-repository', $case.Trust)
                if ($command -eq 'begin') { $arguments += @('--allow', 'Src', '--replace') }
                $diagnostic = Invoke-JSON $subdirectory $arguments 64 'invalid_arguments'
                Assert-Acceptance ($diagnostic.Data.issues.Count -eq 1 -and
                    $diagnostic.Data.issues[0].code -ceq $case.Code -and
                    -not $diagnostic.Data.issues[0].ContainsKey('details')) "$mode の信頼先の通常診断が不正です。"
                $detail = Invoke-Summary $subdirectory ($arguments + @('--verbose')) 64 'invalid_arguments'
                Assert-Acceptance ($detail.Data.issues[0].code -ceq $case.Code -and
                    $detail.Data.issues[0].details.Contains($case.Stage) -and
                    $detail.Data.issues[0].details.Contains('原因区分:') -and
                    -not $detail.Text.Contains($directory) -and
                    -not $detail.Text.Contains($directory.Replace('\', '/'))) "$mode の信頼先の詳細・伏字が不正です。"
                $text = Invoke-Captured $executable $subdirectory ($arguments + @('--verbose'))
                Assert-Acceptance ($text.Code -eq 64 -and $text.Text -eq '' -and
                    $text.Error.Contains($diagnostic.Data.issues[0].message) -and
                    $text.Error.Contains($case.Stage)) "$mode の信頼先の通常表示とJSONが一致しません。"
            }
        }
        $acceptedTrust = Invoke-Summary $subdirectory @('check', '--task', '信頼先確認用の未記録名', '--trust-repository', $directory, '--verbose') 2 'unknown'
        Assert-Acceptance ($acceptedTrust.Data.issues[0].code -ceq 'baseline_missing' -and
            $acceptedTrust.Data.root -ne '') "$mode の正しい信頼先が受理されませんでした。"
        Assert-Acceptance (-not (Test-Path -LiteralPath (Join-Path $directory '.workscope')) -and
            $before -ceq (Get-ProtectedState $directory $false)) "$mode の信頼先診断が状態を変更しました。"
        # 読み取り専用の確認は空の保存先を保持し、beginは追加指定なしで利用する。
        $statePath = Join-Path $directory '.workscope'
        $null = [System.IO.Directory]::CreateDirectory($statePath)
        $arguments = @('check', '--task', '復旧確認', '--trust-repository', $directory)
        foreach ($verbose in @($false, $true)) {
            $diagnosticArgs = if ($verbose) { $arguments + @('--verbose') } else { $arguments }
            $unknown = Invoke-JSON $subdirectory $diagnosticArgs 2 'unknown'
            Assert-Acceptance ($unknown.Data.issues.Count -eq 1 -and
                $unknown.Data.issues[0].code -ceq 'foreign_state' -and
                $unknown.Data.issues[0].path -ceq '.workscope' -and
                -not $unknown.Data.coverage.complete) "$mode の空の保存先の判定が不正です。"
            $message = $unknown.Data.issues[0].message
            foreach ($phrase in @('既存の .workscope は空', '保存先は変更していません', '通常の空ディレクトリ', 'begin --allow <対象>', '次の編集前に begin', '過去の変更を検証済みにしない')) {
                Assert-Acceptance ($message.Contains($phrase)) "$mode の空の保存先の診断に $phrase がありません。"
            }
            $text = Invoke-Captured $executable $subdirectory $diagnosticArgs
            Assert-Acceptance ($text.Code -eq 2) "$mode の空の保存先の通常表示で終了コードが不正です。"
            Assert-Acceptance ($text.Text.Contains($message) -and (Test-CommandStderr $text.Error 2)) "$mode の読み取り専用コマンドの診断がJSONと一致しません。"
            Assert-Acceptance (@(Get-ChildItem -LiteralPath $statePath -Force -ErrorAction Stop).Count -eq 0) "$mode の拒否した空の保存先に書き込みました。"
        }
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory $false)) "$mode の空の保存先の拒否で対象・Git状態が変化しました。"
        $emptyList = Invoke-Captured $executable $subdirectory @('list', '--json')
        $emptyData = ConvertFrom-Json -InputObject $emptyList.Text -AsHashtable
        Assert-Acceptance ($emptyList.Code -eq 2 -and $emptyData.status -ceq 'unknown' -and
            $emptyData.records.Count -eq 0 -and $emptyData.issues[0].code -ceq 'foreign_state') "$mode の空の保存先の一覧が不正です。"
        Assert-Acceptance (@(Get-ChildItem -LiteralPath $statePath -Force -ErrorAction Stop).Count -eq 0) "$mode の空の保存先の一覧が記録しました。"
        foreach ($format in @('text', 'summary')) {
            $emptyArguments = @('begin', '--task', '空の保存先', '--allow', 'Src', '--no-progress')
            if ($format -eq 'summary') {
                $started = Invoke-Summary $subdirectory $emptyArguments 0 'recorded'
                Assert-Acceptance ($started.Data.task -ceq '空の保存先' -and $started.Data.coverage.complete) "$mode の空の保存先の要約が不正です。"
            } else {
                $started = Invoke-Captured $executable $subdirectory $emptyArguments
                Assert-Acceptance ($started.Code -eq 0 -and $started.Error -eq '' -and
                    $started.Text.Contains('開始記録を保存しました')) "$mode の空の保存先の通常表示が不正です。"
            }
            $checked = Invoke-Summary $subdirectory @('check', '--task', '空の保存先', '--no-progress') 0 'within_scope'
            Assert-Acceptance ($checked.Data.counts.changes_since_begin -eq 0 -and
                $before -ceq (Get-ProtectedState $directory $false)) "$mode の空の保存先の開始点か対象の保持が不正です。"
            $createdRecords = @(Get-ChildItem -LiteralPath $statePath -Force -ErrorAction Stop)
            Assert-Acceptance ($createdRecords.Count -eq 1 -and $createdRecords[0].Name -cmatch '^task-[a-f0-9]{64}\.json$') "$mode の空の保存先に開始記録以外が残りました。"
            # この検査が一時リポジトリ内に作った記録だけを除き、再び空で確認する。
            Remove-Item -LiteralPath $createdRecords[0].FullName -ErrorAction Stop
        }
        $recorded = Invoke-JSON $subdirectory @('begin', '--allow', 'src\', '--allow', 'SRC', '--allow', '新規\配下', '--trust-repository', $directory) 0 'recorded'
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory $false)) "$mode のbeginが対象・Git状態を変更しました。"
        Assert-Acceptance ($recorded.Data.coverage.complete -and $recorded.Data.preexisting_changes.Count -eq 2) "$mode の開始前の変更または照合範囲が不正です。"
        $before = Get-ProtectedState $directory
        $unchanged = Invoke-JSON $subdirectory @('check') 0 'within_scope'
        $recordPath = Join-Path $directory '.workscope/baseline.json'
        Invoke-WithDeniedAccess $statePath 'CreateFiles' {
            # 作成だけを拒否した状態で、読み取りと begin の保存を区別する。
            $denied = Invoke-Summary $subdirectory @('begin', '--task', '書込不可', '--allow', 'Src') 2 'unknown'
            $issue = $denied.Data.issues[0]
            Assert-Acceptance ($issue.code -ceq 'save_failed' -and $issue.operation -ceq 'create_lock' -and
                $issue.cause -ceq 'access_denied' -and $issue.os_error -eq 5) "$mode の書き込み拒否を区別できません。"
            Invoke-WithDeniedAccess $statePath 'ReadExtendedAttributes' {
                Invoke-WithDeniedAccess $recordPath 'ReadExtendedAttributes' {
                    $listing = Invoke-Captured $executable $subdirectory @('list', '--json')
                    $data = ConvertFrom-Json -InputObject $listing.Text -AsHashtable
                    Assert-Acceptance ($listing.Code -eq 0 -and $data.status -ceq 'listed' -and $data.records.Count -eq 1 -and
                        $data.records[0].baseline_id -ceq $recorded.Data.baseline_id) "$mode で拡張属性を要求せずに一覧を取得できません。"
                    $checked = Invoke-Summary $subdirectory @('check', '--no-progress') 0 'within_scope'
                    Assert-Acceptance ($checked.Data.baseline_id -ceq $recorded.Data.baseline_id) "$mode で別の記録を照合しました。"
                }
            }
        }
        Invoke-WithDeniedAccess $statePath 'ListDirectory' {
            $listing = Invoke-Captured $executable $subdirectory @('list', '--json')
            $data = ConvertFrom-Json -InputObject $listing.Text -AsHashtable
            $issue = $data.issues[0]
            Assert-Acceptance ($listing.Code -eq 2 -and $data.status -ceq 'unknown' -and $data.records.Count -eq 0 -and
                $issue.code -ceq 'state_unreadable' -and $issue.operation -ceq 'open_state' -and
                $issue.cause -ceq 'access_denied' -and $issue.os_error -eq 5 -and -not $issue.ContainsKey('details')) "$mode の列挙拒否の診断が不正です。"
            $text = Invoke-Captured $executable $subdirectory @('list', '--verbose')
            Assert-Acceptance ($text.Code -eq 2 -and $text.Error.Contains('open_state') -and $text.Error.Contains('アクセス拒否') -and
                $text.Error.Contains('OSエラー番号: 5') -and -not $text.Error.Contains($directory)) "$mode の詳細表示が不正です。"
        }
        Invoke-WithDeniedAccess $recordPath 'ReadData' {
            $denied = Invoke-JSON $subdirectory @('check', '--verbose') 2 'unknown'
            $issue = $denied.Data.issues[0]
            Assert-Acceptance (-not $denied.Data.coverage.complete -and $issue.operation -ceq 'open_record' -and
                $issue.cause -ceq 'access_denied' -and $issue.os_error -eq 5 -and $issue.details.Contains('open_record') -and
                -not $issue.details.Contains($directory)) "$mode の記録読取拒否の診断が不正です。"
        }
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory) -and
            @(Get-ChildItem -LiteralPath $statePath -Force).Count -eq 1) "$mode の制限下の操作が状態を変更しました。"
        Assert-PowerShellExit $subdirectory @('check', '--json-summary', '--no-progress') 0 'within_scope'
        Assert-PowerShellExit $subdirectory @('check', '--task', 'PowerShell確認用の未記録名', '--json-summary', '--no-progress') 2 'unknown'
        Assert-PowerShellExit $subdirectory @('check', '--json', '--json-summary', '--no-progress') 64 'invalid_arguments'
        Assert-Acceptance ($unchanged.Data.changes_since_begin.Count -eq 0 -and $unchanged.Data.index_changes.Count -eq 0) "$mode の開始前の変更を開始後の変更と扱いました。"
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory)) "$mode の変更なしの照合が既存状態を変更しました。"

        $before = Get-ProtectedState $directory
        foreach ($argument in @('--help', '--version')) {
            $response = Invoke-Captured $executable $subdirectory @($argument)
            Assert-Acceptance ($response.Code -eq 0 -and $response.Error -eq '' -and $response.Text.Length -gt 0) "$argument の表示に失敗しました。"
        }
        foreach ($command in @('begin', 'check')) {
            foreach ($flag in @('--help', '-h')) {
                $response = Invoke-Captured $executable $subdirectory @($command, $flag)
                Assert-Acceptance ($response.Code -eq 0 -and $response.Error -eq '' -and $response.Text.Contains('使用例:')) "$command $flag の表示に失敗しました。"
            }
        }
        $null = Invoke-JSON $subdirectory @('begin', '--allow', 'Src') 2 'unknown'
        $null = Invoke-JSON $subdirectory @('begin', '--allow', '../範囲外') 64 'invalid_arguments'
        $null = Invoke-Summary $subdirectory @('begin', '--allow', 'Src') 2 'unknown'
        $null = Invoke-Summary $subdirectory @('begin', '--allow', 'Src', '--json') 64 'invalid_arguments'
        $null = Invoke-Summary $subdirectory @('check', '--replace') 64 'invalid_arguments'
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory)) "$mode の表示・拒否したbeginが既存状態を変更しました。"

        # 記録の読取を許したまま置換を拒否し、保存失敗時の終了コードを直接確認する。
        $recordHandle = [System.IO.File]::Open($recordPath, [System.IO.FileMode]::Open,
            [System.IO.FileAccess]::Read, [System.IO.FileShare]::Read)
        try {
            $failedSave = Invoke-JSON $subdirectory @('begin', '--replace', '--allow', 'Src') 2 'unknown'
            Assert-Acceptance ($failedSave.Data.issues[0].code -ceq 'save_failed') "$mode の保存失敗を再現できませんでした。"
            $failedSummary = Invoke-Summary $subdirectory @('begin', '--replace', '--allow', 'Src') 2 'unknown'
            Assert-Acceptance ($failedSummary.Data.issues[0].code -ceq 'save_failed' -and
                $null -eq $failedSummary.Data.counts.preexisting_changes) "$mode の保存失敗の要約が不正です。"
            $failedText = Invoke-Captured $executable $subdirectory @('begin', '--replace', '--allow', 'Src')
            Assert-Acceptance ($failedText.Code -eq 2 -and $failedText.Text -eq '' -and
                $failedText.Error.Contains('開始記録の置換に失敗')) "$mode の保存失敗時の通常表示または終了コードが不正です。"
        }
        finally { $recordHandle.Dispose() }
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory)) "$mode の保存失敗で既存状態が変わりました。"

        $null = Invoke-JSON $subdirectory @('check', '--trust-repository', $directory) 0 'within_scope'
        $null = Invoke-JSON $subdirectory @('check', '--trust-repository', $subdirectory) 64 'invalid_arguments'
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory)) "$mode の信頼指定が既存状態を変更しました。"

        Write-Fixture $directory 'Src/変更 日本語.txt' '範囲内の変更'
        Write-Fixture $directory 'Src/追加 日本語.txt' '範囲内の追加'
        Remove-Item -LiteralPath (Join-Path $directory 'Src/削除.txt')
        Write-Fixture $directory '新規/配下/追加.txt' '未作成パスの配下'
        $before = Get-ProtectedState $directory
        $within = Invoke-JSON $subdirectory @('check') 0 'within_scope'
        Assert-Acceptance ($within.Data.changes_since_begin.Count -eq 4 -and $within.Data.out_of_scope_changes.Count -eq 0) "$mode の範囲内の追加・変更・削除を判定できません。"
        $withinSummary = Invoke-Summary $subdirectory @('check') 0 'within_scope'
        Assert-Acceptance ($withinSummary.Data.counts.preexisting_changes -eq 2 -and
            $withinSummary.Data.counts.changes_since_begin -eq 4 -and
            $withinSummary.Data.counts.index_changes -eq 0 -and
            $withinSummary.Data.counts.out_of_scope_changes -eq 0) "$mode の範囲内の要約件数が不正です。"
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory)) "$mode の範囲内照合が既存状態を変更しました。"

        Write-Fixture $directory 'config.toml' '開始後の再編集'
        Write-Fixture $directory 'Src2/別.txt' '似た名前の範囲外'
        Write-Fixture $directory 'index-only.txt' 'インデックスだけに残す本文'
        $null = Invoke-FixtureGit $directory @('add', 'config.toml', 'index-only.txt')
        Write-Fixture $directory 'index-only.txt' '開始時の本文'
        Write-Fixture $directory 'ignored/hidden.txt' '対象外の追加編集'
        $before = Get-ProtectedState $directory
        $outside = Invoke-JSON $subdirectory @('check') 1 'out_of_scope'
        $again = Invoke-JSON $subdirectory @('check') 1 'out_of_scope'
        Assert-Acceptance ($outside.Text -ceq $again.Text) "$mode の同一条件でJSONの並び順が変化しました。"
        Assert-Acceptance ($outside.Data.changes_since_begin.Count -eq 6 -and $outside.Data.index_changes.Count -eq 2 -and $outside.Data.out_of_scope_changes.Count -eq 4) "$mode の再編集・範囲外・インデックスの集計が不正です。"
        $outsideSummary = Invoke-Summary $subdirectory @('check') 1 'out_of_scope'
        Assert-PowerShellExit $subdirectory @('check', '--json-summary', '--no-progress') 1 'out_of_scope'
        Assert-Acceptance ($outsideSummary.Data.baseline_id -ceq $outside.Data.baseline_id -and
            $outsideSummary.Data.counts.changes_since_begin -eq 6 -and
            $outsideSummary.Data.counts.index_changes -eq 2 -and
            $outsideSummary.Data.counts.out_of_scope_changes -eq 4) "$mode の範囲外の要約件数が不正です。"
        $expected = @('Src/追加 日本語.txt', 'Src/削除.txt', 'Src/変更 日本語.txt', '新規/配下/追加.txt')
        foreach ($change in $outside.Data.changes_since_begin) {
            Assert-Acceptance ($change.within_scope -eq ($expected -ccontains $change.path) -and -not $change.path.Contains('\')) "許容範囲またはパス区切りが不正です: $($change.path)"
        }
        $response = Invoke-Captured $executable $subdirectory @('check')
        Assert-Acceptance ($response.Code -eq 1 -and (Test-Progress $response.Error) -and $response.Text.Contains('範囲外の変更: 4件') -and $response.Text.Contains('開始前からあった変更: 2件')) "$mode の日本語表示が不正です。"
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory)) "$mode の照合が対象・Git状態・開始記録を変更しました。"

        $headBeforeCommit = Invoke-FixtureGit $directory @('rev-parse', '--verify', 'HEAD')
        $null = Invoke-FixtureGit $directory $commit
        $headAfterCommit = Invoke-FixtureGit $directory @('rev-parse', '--verify', 'HEAD')
        Assert-Acceptance ($headBeforeCommit -cne $headAfterCommit) "$mode のHEAD変更を準備できませんでした。"
        $before = Get-ProtectedState $directory
        foreach ($noProgress in @($false, $true)) {
            $headArguments = @('check')
            if ($noProgress) { $headArguments += '--no-progress' }
            $unknown = Invoke-JSON $subdirectory $headArguments 2 'unknown'
            $headIssue = $unknown.Data.issues | Where-Object code -CEQ 'head_changed'
            Assert-Acceptance (-not $unknown.Data.coverage.complete -and 'head_changed' -cin $unknown.Data.issues.code -and $unknown.Data.out_of_scope_changes.Count -gt 0 -and
                -not $headIssue.ContainsKey('details') -and -not $unknown.Text.Contains($headBeforeCommit) -and -not $unknown.Text.Contains($headAfterCommit)) "$mode の判定不能と範囲外の併記が不正です。"
            Assert-HeadChangeAdvice $headIssue.message
            $unknownSummary = Invoke-Summary $subdirectory $headArguments 2 'unknown'
            $summaryHeadIssue = $unknownSummary.Data.issues | Where-Object code -CEQ 'head_changed'
            Assert-Acceptance ('head_changed' -cin $unknownSummary.Data.issues.code -and
                -not $summaryHeadIssue.ContainsKey('details') -and
                -not $unknownSummary.Text.Contains($headBeforeCommit) -and -not $unknownSummary.Text.Contains($headAfterCommit) -and
                $unknownSummary.Data.counts.preexisting_changes -eq 2 -and
                $unknownSummary.Data.observed_counts.changes_since_begin -eq $unknown.Data.changes_since_begin.Count -and
                $unknownSummary.Data.observed_counts.index_changes -eq $unknown.Data.index_changes.Count -and
                $unknownSummary.Data.observed_counts.out_of_scope_changes -eq $unknown.Data.out_of_scope_changes.Count) "$mode の判定不能の要約で検出済みの件数が失われました。"
            Assert-HeadChangeAdvice $summaryHeadIssue.message
            $headText = Invoke-Captured $executable $subdirectory $headArguments
            Assert-Acceptance ($headText.Code -eq 2 -and (Test-CommandStderr $headText.Error 2) -and
                -not ($headText.Text + $headText.Error).Contains($headBeforeCommit) -and -not ($headText.Text + $headText.Error).Contains($headAfterCommit)) "$mode のHEAD変更時の通常表示が不正です。"
            Assert-HeadChangeAdvice ($headText.Text + $headText.Error)
            $wantHeadDetails = "開始時のHEAD: $headBeforeCommit`n  照合時のHEAD: $headAfterCommit"
            $verboseUnknown = Invoke-JSON $subdirectory ($headArguments + @('--verbose')) 2 'unknown'
            $verboseHeadIssue = $verboseUnknown.Data.issues | Where-Object code -CEQ 'head_changed'
            Assert-Acceptance ($verboseHeadIssue.details -ceq $wantHeadDetails -and -not $verboseHeadIssue.details.Contains('受入確認')) "$mode のHEAD変更の詳細JSONが不正です。"
            $verboseSummary = Invoke-Summary $subdirectory ($headArguments + @('--verbose')) 2 'unknown'
            $verboseSummaryHeadIssue = $verboseSummary.Data.issues | Where-Object code -CEQ 'head_changed'
            Assert-Acceptance ($verboseSummaryHeadIssue.details -ceq $wantHeadDetails) "$mode のHEAD変更の要約詳細JSONが不正です。"
            $verboseText = Invoke-Captured $executable $subdirectory ($headArguments + @('--verbose'))
            Assert-Acceptance ($verboseText.Code -eq 2 -and (Test-CommandStderr $verboseText.Error 2) -and
                $verboseText.Text.Contains("開始時のHEAD: $headBeforeCommit") -and $verboseText.Text.Contains("照合時のHEAD: $headAfterCommit")) "$mode のHEAD変更時の詳細通常表示が不正です。"
            if ($noProgress) {
                Assert-Acceptance (-not $headText.Error.Contains('進捗:') -and -not $verboseText.Error.Contains('進捗:')) "$mode の進捗省略が反映されません。"
            }
        }
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory)) "$mode の判定不能時に既存状態を変更しました。"

        $before = Get-ProtectedState $directory $false
        $replacement = Invoke-JSON $subdirectory @('begin', '--replace', '--allow', 'Src') 0 'recorded'
        Assert-Acceptance ($replacement.Data.baseline_id -cne $recorded.Data.baseline_id) "$mode の明示的な取り直しが反映されません。"
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory $false)) "$mode の明示的な取り直しが対象・Git状態を変更しました。"

        # 異なる開始時点と許容範囲を持つタスクを、従来の記録と併存させる。
        $defaultPath = Join-Path $directory '.workscope/baseline.json'
        $defaultHash = (Get-FileHash -LiteralPath $defaultPath -Algorithm SHA256).Hash
        $before = Get-ProtectedState $directory $false
        $taskA = Invoke-Summary $subdirectory @('begin', '--task', '日本語 作業A', '--allow', 'Src', '--no-progress') 0 'recorded'
        Assert-Acceptance ($taskA.Data.task -ceq '日本語 作業A' -and $taskA.Data.baseline_id -cne $replacement.Data.baseline_id) "$mode のタスクの記録が不正です。"
        Assert-Acceptance ($taskA.Data.counts.changes_since_begin -eq 0 -and
            $taskA.Data.counts.index_changes -eq 0 -and $taskA.Data.counts.out_of_scope_changes -eq 0) "$mode の記録成功の要約件数が不正です。"
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory $false)) "$mode のタスク記録が対象・Git状態を変更しました。"
        Write-Fixture $directory 'config.toml' 'タスクA開始後の変更'
        $before = Get-ProtectedState $directory $false
        $taskB = Invoke-JSON $subdirectory @('begin', '--task=日本語 作業a', '--allow', 'config.toml') 0 'recorded'
        Assert-Acceptance ($taskB.Data.task -ceq '日本語 作業a' -and $taskB.Data.baseline_id -cne $taskA.Data.baseline_id) "$mode の大小文字が異なるタスクを区別できません。"
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory $false)) "$mode の別タスクの追加が対象・Git状態を変更しました。"
        Assert-Acceptance ($defaultHash -ceq (Get-FileHash -LiteralPath $defaultPath -Algorithm SHA256).Hash) "$mode のタスク追加が従来の記録を変更しました。"

        $before = Get-ProtectedState $directory
        $checkedA = Invoke-JSON $subdirectory @('check', '--task=日本語 作業A') 1 'out_of_scope'
        $checkedB = Invoke-JSON $subdirectory @('check', '--task', '日本語 作業a') 0 'within_scope'
        Assert-Acceptance ($checkedA.Data.baseline_id -ceq $taskA.Data.baseline_id -and $checkedA.Data.changes_since_begin.Count -eq 1 -and $checkedA.Data.out_of_scope_changes[0].path -ceq 'config.toml') "$mode のタスクAの開始時点・許容範囲が不正です。"
        Assert-Acceptance ($checkedB.Data.baseline_id -ceq $taskB.Data.baseline_id -and $checkedB.Data.changes_since_begin.Count -eq 0) "$mode のタスクBの開始時点が不正です。"
        $listing = Invoke-Captured $executable $subdirectory @('list', '--json', '--trust-repository', $directory)
        $listDocument = [System.Text.Json.JsonDocument]::Parse($listing.Text)
        $listDocument.Dispose()
        $listData = ConvertFrom-Json -InputObject $listing.Text -AsHashtable
        Assert-Acceptance ($listing.Code -eq 0 -and $listing.Error -eq '' -and $listData.status -ceq 'listed' -and
            $listData.command -ceq 'list' -and $listData.records.Count -eq 3 -and $listData.records[0].default -and
            $listData.records[0].baseline_id -ceq $replacement.Data.baseline_id -and
            $listData.records[1].task -ceq '日本語 作業A' -and $listData.records[2].task -ceq '日本語 作業a' -and
            $listData.records[1].allow_count -eq 1) "$mode の一覧の順序・記録情報が不正です。"
        foreach ($arguments in @(
            @('check', '--task=日本語 作業A', '--json'),
            @('check', '--task=日本語 作業a', '--json-summary'),
            @('check', '--task=未記録', '--json'),
            @('begin', '--task=日本語 作業A', '--allow', 'Src', '--json-summary'),
            @('check', '--task=日本語 作業A')
        )) {
            $normal = Invoke-Captured $executable $subdirectory $arguments
            $quiet = Invoke-Captured $executable $subdirectory ($arguments + @('--no-progress'))
            Assert-Acceptance ($normal.Code -eq $quiet.Code -and $normal.Text -ceq $quiet.Text -and $quiet.Error -notmatch '進捗:') "$mode の進捗抑制が結果・終了コードを変更しました。"
        }
        $missing = Invoke-JSON $subdirectory @('check', '--task', '未記録') 2 'unknown'
        Assert-Acceptance ($missing.Data.baseline_id -ceq '' -and $missing.Data.issues[0].code -ceq 'baseline_missing') "$mode の未記録名で別の開始記録を使いました。"
        $null = Invoke-JSON $subdirectory @('begin', '--task', '日本語 作業A', '--allow', 'Src') 2 'unknown'
        $null = Invoke-JSON $subdirectory @('check', '--task=') 64 'invalid_arguments'
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory)) "$mode の照合・拒否したタスク操作が既存状態を変更しました。"

        # 選んだタスクだけを取り直し、他の開始時点が維持されることを確かめる。
        $before = Get-ProtectedState $directory $false
        $taskReplacement = Invoke-JSON $subdirectory @('begin', '--replace', '--task', '日本語 作業a', '--allow', 'config.toml') 0 'recorded'
        Assert-Acceptance ($taskReplacement.Data.baseline_id -cne $taskB.Data.baseline_id -and $taskReplacement.Data.task -ceq '日本語 作業a') "$mode の選んだタスクを取り直せません。"
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory $false) -and $defaultHash -ceq (Get-FileHash -LiteralPath $defaultPath -Algorithm SHA256).Hash) "$mode のタスクの取り直しが対象・Git状態・従来の記録を変更しました。"
        $before = Get-ProtectedState $directory
        $againA = Invoke-JSON $subdirectory @('check', '--task', '日本語 作業A') 1 'out_of_scope'
        Assert-Acceptance ($againA.Text -ceq $checkedA.Text) "$mode の別タスクの取り直しでタスクAの記録が変化しました。"
        $againB = Invoke-JSON $subdirectory @('check', '--task', '日本語 作業a') 0 'within_scope'
        Assert-Acceptance ($againB.Data.baseline_id -ceq $taskReplacement.Data.baseline_id) "$mode の取り直したタスクを選べません。"
        $defaultCheck = Invoke-JSON $subdirectory @('check') 1 'out_of_scope'
        Assert-Acceptance ($defaultCheck.Data.baseline_id -ceq $replacement.Data.baseline_id -and -not $defaultCheck.Data.ContainsKey('task')) "$mode のタスク省略時に従来の記録を使いませんでした。"
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory)) "$mode のタスク照合が既存状態を変更しました。"

        # 元の開始状態を保持して許容範囲を追加し、後から加わった許可を明示する。
        $taskHash = [Convert]::ToHexString([System.Security.Cryptography.SHA256]::HashData(
            [System.Text.Encoding]::UTF8.GetBytes('日本語 作業A'))).ToLowerInvariant()
        $extensionPath = Join-Path $directory ".workscope/task-$taskHash.json"
        $originalRecord = ConvertFrom-Json -InputObject ([System.IO.File]::ReadAllText($extensionPath)) -AsHashtable
        $before = Get-ProtectedState $directory
        $recordHandle = [System.IO.File]::Open($extensionPath, [System.IO.FileMode]::Open,
            [System.IO.FileAccess]::Read, [System.IO.FileShare]::Read)
        try {
            $failed = Invoke-JSON $subdirectory @('begin', '--extend', '--task', '日本語 作業A',
                '--allow', '追加許容', '--reason', '追加依頼', '--no-progress') 2 'unknown'
            Assert-Acceptance ($failed.Data.issues[0].code -ceq 'save_failed') "$mode の範囲追加の保存失敗を再現できません。"
        }
        finally { $recordHandle.Dispose() }
        $null = Invoke-JSON $subdirectory @('begin', '--extend', '--replace', '--allow', 'config.toml', '--reason', '追加') 64 'invalid_arguments'
        # --allow のパス参照不能を引数誤り(64)と区別し、begin と begin --extend の両方で2・unreadable_pathにする。
        $lockedAllowDir = Join-Path $directory 'Src2'
        $allowLock = [WorkscopeTrustAcceptance]::CreateFileW($lockedAllowDir, [uint32]2147483648, 0, [IntPtr]::Zero, 3, 0x02000000, [IntPtr]::Zero)
        try {
            Assert-Acceptance (-not $allowLock.IsInvalid) "$mode の許容対象の参照不能を再現するハンドルを取得できません。"
            foreach ($baseArgs in @(
                @('begin', '--task', '参照不能確認', '--allow', 'Src2/別.txt', '--no-progress'),
                @('begin', '--extend', '--task', '日本語 作業A', '--allow', 'Src2/別.txt', '--reason', '追加依頼', '--no-progress')
            )) {
                foreach ($verbose in @($false, $true)) {
                    $runArgs = if ($verbose) { $baseArgs + @('--verbose') } else { $baseArgs }
                    $detail = Invoke-JSON $subdirectory $runArgs 2 'unknown'
                    $summary = Invoke-Summary $subdirectory $runArgs 2 'unknown'
                    foreach ($result in @($detail.Data, $summary.Data)) {
                        Assert-Acceptance (-not $result.coverage.complete -and $result.issues.Count -eq 1 -and
                            $result.issues[0].code -ceq 'unreadable_path' -and
                            ($result.issues[0].path -ceq 'Src2' -or $result.issues[0].path -ceq 'Src2/別.txt') -and
                            $result.issues[0].ContainsKey('details') -eq $verbose) "$mode の --allow 参照不能のJSON診断が不正です。"
                        $combined = $result.issues[0].message + $(if ($verbose) { $result.issues[0].details } else { '' })
                        Assert-Acceptance (-not $combined.Contains($directory) -and -not $combined.Contains($directory.Replace('\', '/'))) "$mode の --allow 参照不能の診断に絶対パスが漏れました。"
                        if ($verbose) {
                            Assert-Acceptance ($result.issues[0].details.Contains('失敗した確認段階:') -and
                                $result.issues[0].details.Contains('原因区分:') -and
                                $result.issues[0].details.Contains('対象要素:')) "$mode の --allow 参照不能の詳細が不足しています。"
                        }
                    }
                    $text = Invoke-Captured $executable $subdirectory $runArgs
                    Assert-Acceptance ($text.Code -eq 2 -and $text.Text -eq '' -and
                        $text.Error.Contains('許容対象のパスを確認できません') -and
                        $text.Error.Contains('("Src2') -and
                        $text.Error.Contains('workscope自身の終了コード: 2') -and
                        $text.Error.Contains('失敗した確認段階:') -eq $verbose -and
                        -not $text.Error.Contains($directory) -and
                        -not $text.Error.Contains($directory.Replace('\', '/'))) "$mode の --allow 参照不能の通常表示が不正です。"
                }
            }
            $invalidAllow = Invoke-JSON $subdirectory @('begin', '--task', '参照不能確認', '--allow', '../outside', '--no-progress') 64 'invalid_arguments'
            Assert-Acceptance ($invalidAllow.Data.issues[0].code -ceq 'invalid_allow') "$mode の形式不正が invalid_allow ではありません。"
        }
        finally { $allowLock.Dispose() }
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory)) "$mode の拒否した範囲追加・許容対象参照不能が既存状態を変更しました。"

        $before = Get-ProtectedState $directory $false
        $extended = Invoke-JSON $subdirectory @('begin', '--extend', '--task', '日本語 作業A',
            '--allow', '追加許容', '--reason', '未編集の追加対象', '--no-progress') 0 'extended'
        Assert-Acceptance ($extended.Data.baseline_id -ceq $taskA.Data.baseline_id -and
            $extended.Data.scope_extensions.Count -eq 1 -and
            $extended.Data.scope_extensions[0].changed_paths.Count -eq 0 -and
            $before -ceq (Get-ProtectedState $directory $false)) "$mode の範囲追加が開始点か対象を変更しました。"
        Write-Fixture $directory '追加許容/追加.txt' '許容追加後の編集'
        Write-Fixture $directory 'index-only.txt' '範囲外に残す編集'
        $extendedSummary = Invoke-Summary $subdirectory @('begin', '--extend', '--task', '日本語 作業A',
            '--allow', 'config.toml', '--reason', '設定変更の追加依頼', '--no-progress') 0 'extended'
        Assert-Acceptance ($extendedSummary.Data.scope_extensions.Count -eq 2 -and
            $extendedSummary.Data.scope_extensions[1].changed_path_count -eq 1 -and
            -not $extendedSummary.Data.scope_extensions[1].ContainsKey('changed_paths')) "$mode の追加前の編集か要約が不正です。"
        $updatedRecord = ConvertFrom-Json -InputObject ([System.IO.File]::ReadAllText($extensionPath)) -AsHashtable
        foreach ($field in @('baseline_id', 'created_at', 'head', 'files', 'index', 'preexisting_changes')) {
            Assert-Acceptance ((ConvertTo-Json -InputObject $originalRecord[$field] -Depth 100 -Compress) -ceq
                (ConvertTo-Json -InputObject $updatedRecord[$field] -Depth 100 -Compress)) "$mode の範囲追加で開始時の $field が変わりました。"
        }
        Assert-Acceptance ($updatedRecord.initial_allow.Count -eq 1 -and
            $updatedRecord.scope_extensions[1].changed_paths[0] -ceq 'config.toml' -and
            $defaultHash -ceq (Get-FileHash -LiteralPath $defaultPath -Algorithm SHA256).Hash) "$mode の当初の範囲・追加前の編集・別記録の保持が不正です。"
        $before = Get-ProtectedState $directory
        $extendedCheck = Invoke-JSON $subdirectory @('check', '--task', '日本語 作業A', '--no-progress') 1 'out_of_scope'
        $extendedCheckSummary = Invoke-Summary $subdirectory @('check', '--task', '日本語 作業A', '--no-progress') 1 'out_of_scope'
        Assert-Acceptance ($extendedCheck.Data.baseline_id -ceq $taskA.Data.baseline_id -and
            $extendedCheck.Data.scope_extensions.Count -eq 2 -and
            $extendedCheck.Data.out_of_scope_changes.Count -eq 1 -and
            $extendedCheck.Data.out_of_scope_changes[0].path -ceq 'index-only.txt' -and
            $extendedCheckSummary.Data.scope_extensions[1].changed_path_count -eq 1) "$mode の範囲追加後の照合が不正です。"
        $response = Invoke-Captured $executable $subdirectory @('check', '--task', '日本語 作業A', '--no-progress')
        Assert-Acceptance ($response.Code -eq 1 -and $response.Text.Contains('許容範囲の追加履歴: 2件') -and
            $response.Text.Contains('追加時にすでに変更があったパス: 1件') -and
            $before -ceq (Get-ProtectedState $directory)) "$mode の履歴表示か照合の非破壊性が不正です。"

        # 開始後に除外した既知ファイルだけを、開始記録を保って再照合する。
        Write-Fixture $directory '.playwright-mcp/first.log' '開始時のログ'
        Write-Fixture $directory '.playwright-mcp/second.log' '開始時のログ'
        $ignoreTask = '除外設定の照合'
        $ignoredStart = Invoke-JSON $subdirectory @('begin', '--task', $ignoreTask, '--allow', '.gitignore',
            '--allow', '.playwright-mcp/first.log', '--no-progress') 0 'recorded'
        $ignoreText = [System.IO.File]::ReadAllText((Join-Path $directory '.gitignore'))
        Write-Fixture $directory '.gitignore' ($ignoreText + "`n/.playwright-mcp/`n")
        $null = Invoke-FixtureGit $directory @('add', '.gitignore')
        Write-Fixture $directory '.playwright-mcp/new.secret' '開始記録にない無視対象'
        $before = Get-ProtectedState $directory
        $ignoredDefault = Invoke-Summary $subdirectory @('check', '--task', $ignoreTask, '--no-progress') 2 'unknown'
        Assert-Acceptance ($ignoredDefault.Data.issues.Count -eq 2 -and
            $ignoredDefault.Data.issues[0].code -ceq 'coverage_changed' -and
            $ignoredDefault.Data.issues[0].message.Contains('check --include-ignored') -and
            $ignoredDefault.Data.issues[0].message.Contains('workscope check --help')) "$mode の既定の保護か再照合の案内がありません。"
        $partial = Invoke-JSON $subdirectory @('check', '--task', $ignoreTask, '--include-ignored',
            '.playwright-mcp/first.log', '--no-progress') 2 'unknown'
        Assert-Acceptance ($partial.Data.issues.Count -eq 1 -and
            $partial.Data.issues[0].path -ceq '.playwright-mcp/second.log') "$mode で未指定の既知ファイルを読み取りました。"
        $ignoredArguments = @('check', '--task', $ignoreTask, '--include-ignored', '.playwright-mcp/first.log',
            '--include-ignored=.playwright-mcp/second.log', '--no-progress')
        $newLock = [System.IO.File]::Open((Join-Path $directory '.playwright-mcp/new.secret'), 'Open', 'Read', 'None')
        try {
            $included = Invoke-JSON $subdirectory $ignoredArguments 0 'within_scope'
            $includedSummary = Invoke-Summary $subdirectory $ignoredArguments 0 'within_scope'
        }
        finally { $newLock.Dispose() }
        Assert-Acceptance ($included.Data.baseline_id -ceq $ignoredStart.Data.baseline_id -and
            $included.Data.coverage.ignored_baseline_paths.Count -eq 2 -and
            $included.Data.changes_since_begin.Count -eq 1 -and $included.Data.index_changes.Count -eq 1 -and
            $includedSummary.Data.counts.out_of_scope_changes -eq 0 -and
            $before -ceq (Get-ProtectedState $directory)) "$mode の不変な除外済みファイルの照合か状態保持が不正です。"
        $includedText = Invoke-Captured $executable $subdirectory $ignoredArguments
        Assert-Acceptance ($includedText.Code -eq 0 -and $includedText.Error -eq '' -and
            $includedText.Text.Contains('明示指定で照合に含める記録済みパス: 2件')) "$mode の通常表示に明示した範囲がありません。"
        Write-Fixture $directory '.playwright-mcp/first.log' '許容範囲内の変更'
        $changedIgnored = Invoke-JSON $subdirectory $ignoredArguments 0 'within_scope'
        Assert-Acceptance ($changedIgnored.Data.changes_since_begin.Count -eq 2 -and
            $changedIgnored.Data.changes_since_begin[1].path -ceq '.playwright-mcp/first.log' -and
            $changedIgnored.Data.changes_since_begin[1].kind -ceq 'modified') "$mode の除外後の内容変更を検出できません。"
        Write-Fixture $directory '.playwright-mcp/second.log' '許容外の変更'
        $before = Get-ProtectedState $directory
        $outsideIgnored = Invoke-JSON $subdirectory $ignoredArguments 1 'out_of_scope'
        Assert-Acceptance ($outsideIgnored.Data.out_of_scope_changes.Count -eq 1 -and
            $outsideIgnored.Data.out_of_scope_changes[0].path -ceq '.playwright-mcp/second.log') "$mode の許容外の既知ファイルの変更を隠しました。"
        $knownLock = [System.IO.File]::Open((Join-Path $directory '.playwright-mcp/first.log'), 'Open', 'Read', 'None')
        try {
            $unreadableIgnored = Invoke-Summary $subdirectory $ignoredArguments 2 'unknown'
            Assert-Acceptance ($unreadableIgnored.Data.issues[0].code -ceq 'unreadable_path' -and
                $unreadableIgnored.Data.observed_counts.out_of_scope_changes -eq 1) "$mode の読取不能か別の範囲外変更の保持が不正です。"
        }
        finally { $knownLock.Dispose() }
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory)) "$mode の明示照合が開始記録やGit状態を変更しました。"
        Remove-Item -LiteralPath (Join-Path $directory '.playwright-mcp/first.log')
        Write-Fixture $directory '.playwright-mcp/first.log/new.secret' '種類変更で生じた配下は対象外'
        $typedIgnored = Invoke-JSON $subdirectory $ignoredArguments 1 'out_of_scope'
        Assert-Acceptance ($typedIgnored.Data.changes_since_begin.Count -eq 3 -and
            $typedIgnored.Data.changes_since_begin[1].kind -ceq 'type_changed' -and
            $typedIgnored.Data.changes_since_begin[1].after_kind -ceq 'directory') "$mode の種類変更で対象を配下へ広げました。"
        foreach ($invalidIgnored in @('.playwright-mcp', '.playwright-mcp/new.secret', '.git/HEAD')) {
            $null = Invoke-JSON $subdirectory @('check', '--task', $ignoreTask, '--include-ignored', $invalidIgnored, '--no-progress') 64 'invalid_arguments'
        }
        $ignoredHelp = Invoke-Captured $binaryExecutable $binaryOnly @('check', '--help')
        Assert-Acceptance ($ignoredHelp.Code -eq 0 -and $ignoredHelp.Text.Contains('--include-ignored') -and
            $ignoredHelp.Text.Contains('ディレクトリ全体・未記録の対象') -and
            $ignoredHelp.Text.Contains('角括弧 [] を含むパス') -and
            $ignoredHelp.Text.Contains('開始記録のID・日時・ハッシュ・許容範囲は保持')) '実行ファイルだけで明示照合の手順と制約を取得できません。'

        # Windowsの大小文字のみの改名を検出し、許容パス入力の表記揺れとは区別する（Issue #18）。
        Write-Fixture $directory 'casecheck/Widget.ts' 'export const id = 1'
        $caseOutsideTask = '大小文字改名-範囲外'
        $caseInsideTask = '大小文字改名-範囲内'
        $null = Invoke-JSON $subdirectory @('begin', '--task', $caseOutsideTask, '--allow', 'other.md', '--no-progress') 0 'recorded'
        $null = Invoke-JSON $subdirectory @('begin', '--task', $caseInsideTask, '--allow', 'CASECHECK/WIDGET.TS', '--no-progress') 0 'recorded'
        $caseUnchanged = Invoke-JSON $subdirectory @('check', '--task', $caseInsideTask, '--no-progress') 0 'within_scope'
        Assert-Acceptance ($caseUnchanged.Data.changes_since_begin.Count -eq 0) "$mode で実名不変なのに --allow の大小文字違いで差分が出ました。"
        Rename-Item -LiteralPath (Join-Path $directory 'casecheck/Widget.ts') -NewName 'widget.ts'
        $caseOutside = Invoke-JSON $subdirectory @('check', '--task', $caseOutsideTask, '--no-progress') 1 'out_of_scope'
        Assert-Acceptance ($caseOutside.Data.out_of_scope_changes.Count -eq 2 -and
            $caseOutside.Data.out_of_scope_changes[0].path -ceq 'casecheck/Widget.ts' -and
            $caseOutside.Data.out_of_scope_changes[0].kind -ceq 'deleted' -and
            $caseOutside.Data.out_of_scope_changes[1].path -ceq 'casecheck/widget.ts' -and
            $caseOutside.Data.out_of_scope_changes[1].kind -ceq 'added') "$mode で範囲外の大小文字改名を検出できません。"
        $caseInside = Invoke-JSON $subdirectory @('check', '--task', $caseInsideTask, '--no-progress') 0 'within_scope'
        Assert-Acceptance ($caseInside.Data.changes_since_begin.Count -eq 2 -and
            $caseInside.Data.out_of_scope_changes.Count -eq 0) "$mode で範囲内の大小文字改名の扱いが不正です。"

        # 角括弧を含む実在パスをパターン展開せず --allow / --extend / --include-ignored で個別指定する（Issue #19）。
        Write-Fixture $directory 'app/[id]/page.ts' 'sample'
        Write-Fixture $directory 'app/i/page.ts' 'other'
        $bracketTask = '角括弧パス'
        $bracketExtendTask = '角括弧パス-拡張'
        $null = Invoke-JSON $subdirectory @('begin', '--task', $bracketTask, '--allow', 'app/[id]/page.ts', '--no-progress') 0 'recorded'
        $null = Invoke-JSON $subdirectory @('begin', '--task', $bracketExtendTask, '--allow', '.gitignore', '--no-progress') 0 'recorded'
        $bracketExtended = Invoke-JSON $subdirectory @('begin', '--extend', '--task', $bracketExtendTask, '--allow', 'app/[id]/page.ts', '--reason', '対象を追加', '--no-progress') 0 'extended'
        Assert-Acceptance ($bracketExtended.Data.scope_extensions.Count -eq 1 -and
            $bracketExtended.Data.scope_extensions[0].allow[0].path -ceq 'app/[id]/page.ts') "$mode で角括弧パスの --extend に失敗しました。"
        Write-Fixture $directory 'app/[id]/page.ts' 'updated'
        $bracketInside = Invoke-JSON $subdirectory @('check', '--task', $bracketTask, '--no-progress') 0 'within_scope'
        Assert-Acceptance ($bracketInside.Data.changes_since_begin.Count -eq 1 -and
            $bracketInside.Data.out_of_scope_changes.Count -eq 0) "$mode で角括弧パスの範囲内変更を判定できません。"
        Write-Fixture $directory 'app/i/page.ts' 'outside'
        $bracketOutside = Invoke-JSON $subdirectory @('check', '--task', $bracketTask, '--no-progress') 1 'out_of_scope'
        Assert-Acceptance ($bracketOutside.Data.out_of_scope_changes.Count -eq 1 -and
            $bracketOutside.Data.out_of_scope_changes[0].path -ceq 'app/i/page.ts') "$mode で角括弧がパターン展開されました。"
        $ignoreText = [System.IO.File]::ReadAllText((Join-Path $directory '.gitignore'))
        Write-Fixture $directory '.gitignore' ($ignoreText + "`n/app/`n")
        $before = Get-ProtectedState $directory
        $bracketCoverage = Invoke-JSON $subdirectory @('check', '--task', $bracketExtendTask, '--no-progress') 2 'unknown'
        Assert-Acceptance ($bracketCoverage.Data.issues[0].code -ceq 'coverage_changed') "$mode で角括弧パスの無視変化を検出できません。"
        $bracketRecheck = Invoke-JSON $subdirectory @('check', '--task', $bracketExtendTask,
            '--include-ignored', 'app/[id]/page.ts', '--include-ignored', 'app/i/page.ts', '--no-progress') 1 'out_of_scope'
        Assert-Acceptance ($bracketRecheck.Data.out_of_scope_changes.Count -eq 1 -and
            $bracketRecheck.Data.out_of_scope_changes[0].path -ceq 'app/i/page.ts' -and
            $before -ceq (Get-ProtectedState $directory)) "$mode で角括弧パスの --include-ignored 再照合か状態保持が不正です。"
        foreach ($badWildcard in @('app/[id]/*.ts', 'app/[id]/?.ts')) {
            $null = Invoke-JSON $subdirectory @('begin', '--task', '角括弧拒否確認', '--allow', $badWildcard, '--no-progress') 64 'invalid_arguments'
            $null = Invoke-JSON $subdirectory @('check', '--task', $bracketExtendTask, '--include-ignored', $badWildcard, '--no-progress') 64 'invalid_arguments'
        }

        Write-Fixture $directory '.workscope/baseline.json' '{'
        $before = Get-ProtectedState $directory
        $null = Invoke-JSON $subdirectory @('check') 2 'unknown'
        $null = Invoke-JSON $subdirectory @('begin', '--replace', '--allow', 'Src') 2 'unknown'
        $brokenList = Invoke-Captured $executable $subdirectory @('list', '--json')
        $brokenData = ConvertFrom-Json -InputObject $brokenList.Text -AsHashtable
        Assert-Acceptance ($brokenList.Code -eq 2 -and $brokenData.status -ceq 'unknown' -and $brokenData.issues.Count -gt 0) "$mode の破損を正常な空一覧にしました。"
        Assert-Acceptance ($before -ceq (Get-ProtectedState $directory)) "$mode の破損した開始記録を変更しました。"
        Write-Output "受入確認に成功しました: $mode （終了コード0・1・2・64、JSON、日本語表示、タスク別記録、非破壊性）"
    }
}
finally {
    # 作成した絶対パスと一時領域の境界を確認してから、自分の検証データだけを除去する。
    $resolved = [System.IO.Path]::GetFullPath($temporary)
    $tempRoot = [System.IO.Path]::GetFullPath([System.IO.Path]::GetTempPath()).TrimEnd('\') + '\'
    if (-not $resolved.StartsWith($tempRoot, [System.StringComparison]::OrdinalIgnoreCase) -or
        -not [System.IO.Path]::GetFileName($resolved).StartsWith('workscope-acceptance-', [System.StringComparison]::Ordinal)) {
        throw '受入確認用の一時領域を安全に特定できません。'
    }
    Remove-Item -LiteralPath $resolved -Recurse -Force
}
