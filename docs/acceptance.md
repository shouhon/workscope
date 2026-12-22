# Windowsでの受入確認

[要件定義書の受入条件](requirements.md#6-受入条件)を、Goの自動テストとビルド済み実行ファイルの確認へ対応付ける。要件文書は元の定義を保持し、開発状況は[開発計画](development-plan.md)で管理する。

## 受入確認とCLIテストの並列化（2026-12-22）

Windows、Go 1.27.5、論理プロセッサ16個の同じ端末で、ビルドキャッシュを残し、テスト結果のキャッシュを使わずに [必須検証](../scripts/verify.ps1) を変更前後で各1回実行した。変更前はコミット `81de67e`。時間はこの端末での実測値で、合格の基準にはしない。

| 工程 | 変更前 | 変更後 |
| --- | ---: | ---: |
| CLIパッケージのテスト | 32.10秒 | 15.50秒 |
| 通常とworktreeの受入確認 | 42.01秒 | 27.26秒 |
| 必須検証全体 | 77.64秒 | 47.40秒 |

- [受入確認](../scripts/acceptance.ps1)は、環境変数を一時的に変更する共通検査を終えてから、モード別に独立したリポジトリで同じ検査を並列実行する。両方の終了を待ち、両方の成功を確認する。検査用の一時コピーで片方を失敗させ、他方の完了、失敗理由、非ゼロ終了、一時領域の除去を確認した。
- CLIテストは作業場所を個別に渡し、遅いGitの検査は環境変数を子プロセスに限定した。プロセス全体の環境を変更するテストは直列で行う。変更前後で最上位45件が合格し、スキップはなかった。`go test -race -shuffle=on ./internal/cli` と照合のミューテーションテスト6件も通過した。

## 制限付き環境での開始記録の読み取り（2026-12-22、Issue #26）

Windowsの一時リポジトリで、[開始記録の読み取りと診断](requirements.md#21-追加要件制限付き環境での開始記録の読み取りと診断)を確認した。

- Codex CLIの読み取り専用環境では、旧版も通常の保存先を読めた。模擬記録と保存先の拡張属性の読み取り、保存先へのファイル作成を拒否すると、PowerShellでは列挙できても旧版の `list` は保存先の参照で停止した。修正版では同じ記録を `list` で取得でき、`check` も同じ記録IDで成功した。Issueの報告は参照後に `OpenRoot` で停止したもので、当時のOSエラーと原因は未確認。
- `scripts/acceptance.ps1` では通常の作業ディレクトリとworktreeの両方で、一時データにだけ継承なしのアクセス制限を設定し、検査後に復元する。保存先の列挙、記録の読み取り、保存先へのファイル作成を個別に拒否すると、順に `open_state`、`open_record`、`create_lock` で停止する。いずれも `access_denied`、OSエラー5、終了コード2となり、開始記録・対象・Git状態は変わらない。
- Goテストでは他プロセスの占有による共有違反（OSエラー32）、記録や保存先のリンク・ジャンクション、同じ内容を持つ別ディレクトリへの照合中の差し替えを確認する。確認不能を成功扱いせず、診断に絶対パスやOSのエラー本文を出さない。

## 残存ボトルネックのプロファイル調査と非破壊な高速化（2026-12-20、Issue #25）

[Issue #25](https://github.com/shouhon/workscope/issues/25)を採用し、既存の判定・終了コード（0・1・2・64）・JSON出力スキーマ・全件内容ハッシュ・2回取得の整合性契約・大小文字改名検出（#18）・角括弧パス個別指定（#19）・無視対象既知ファイル照合（#11）・`head_changed` の `--verbose` 詳細（#24）を一切損なわずに高速化した。互換性を維持する性能改善としてCLI版を `0.14.1` から `0.14.2` へ更新した。

- 基点は `230c5948cc3d61091ed7456c0345e117406e80a0`。必須検証 `pwsh -NoProfile -File ./scripts/verify.ps1`、ミューテーションテスト `pwsh -NoProfile -File ./scripts/test-mutation.ps1`（変異6件すべて検出）、並列化経路への `go test -race` を実行し、すべて成功した。
- 整形、`go vet`、全Goテスト（`internal/baseline`・`internal/cli`）、Windowsビルド、版表示（`workscope 0.14.2`）、総合・個別ヘルプ、通常・worktreeの実行ファイル受入確認、Release判定・公開保護の検査が成功した。ローカル実行ファイル `dist/workscope.exe` のSHA-256は `9727A202410C0C42300E3E21F19343ADCC2EE08385CC0D144037CC4B7B3865A3`。
- 合成リポジトリ（追跡済み 1,434件・無視対象 3,420件・`.workscope` 117件 / 計 40.1MB・深さ4階層、Windows 11・16論理コア）での `workscope check --json-summary --no-progress` 実測は、変更前（`0.14.1`）の `6.130秒`（内訳：直列ファイル読取＋ハッシュ 1.53秒、BFS走査＋`check-ignore` 1.46秒、基本 `git` 10回 0.99秒、`safeParents` 0.72秒、`exactRelPath` 0.50秒、`.workscope` 117件×2回 約0.60秒、`openRepository` 0.28秒）から、変更後（`0.14.2`）の `0.833〜0.937秒`（5回実測：0.937s / 0.853s / 0.837s / 0.860s / 0.833s、約86%短縮・約7.2倍高速化）へ短縮され、JSON出力と終了コード0が完全一致した。
- 新規追加の `TestPersistentCheckIgnoreHandlesEscapedBangAndLargeBatches` と `TestReadStateCacheDetectsTamperedSiblingRecord` で、常駐 `check-ignore` における否定ルール・エスケープ感嘆符 `\\!bang.txt`・300件超バッチの非デッドロック、および並列 `readState` と再確認ダイジェストキャッシュにおける別タスク破損の検出を確認した。
- 未確認事項：Issue #25 記載の実リポジトリ実体での直接再計測、および配布公開後の Scoop 更新確認。外部依存は追加していない。

## HEAD変更診断での開始時・照合時HEADの表示（2026-12-19、Issue #24）

[Issue #24](https://github.com/shouhon/workscope/issues/24)を採用し、`check` および `begin --extend` の `head_changed` 診断で、`--verbose` 指定時のみ比較に使った開始時と照合時の完全なHEADコミットIDを確認できるようにした。診断表示の改善としてCLI版を `0.14.0` から `0.14.1` へ更新した。保存・JSON形式（`schema_version: 1`）、`--verbose` なしの通常出力・`details` 省略、判定・終了コード2・件数の扱い、既存記録とGit状態の非破壊性は維持する。

- 基点は `40899e328be9e6b9d194a65d141ec2eaaadea766`。必須検証 `pwsh -NoProfile -File ./scripts/verify.ps1` とミューテーションテスト `pwsh -NoProfile -File ./scripts/test-mutation.ps1`（変異6件すべて検出）を実行し、成功した。
- 整形、`go vet`、全Goテスト（`internal/baseline`・`internal/cli`）、Windowsビルド、版表示（`workscope 0.14.1`）、総合・個別ヘルプ、通常・worktreeの実行ファイル受入確認、Release判定・公開保護の検査が成功した。ローカル実行ファイル `dist/workscope.exe` のSHA-256は `B2164EB17C525E04EFF08D2EEF51E4243A8BDDA71A295C939DD01DC699112F68`。
- `TestFormatDiagnosticHeadAndDetails`、`TestCheckHeadChangedDetailsAndUnbornTransitions`、`TestExtendHeadChangedIncludesDetails` で、SHA-1（40桁）・SHA-256（64桁）・初回コミット前（未作成）・形式外値（未取得）の区別、別ファイルコミット・初回コミット前からの遷移・未作成HEADブランチへの切替、`begin --extend` 時の `head_changed` 詳細、ブランチ名・コミット本文・リモートURL・ファイル内容の非漏洩、開始記録・インデックス・Git設定の不変を確認した。
- `TestCLIHeadChangedVerboseDetailsAndDefaultOutputPreserved`、`TestCLIHeadChangedFromUnbornRepo`、`TestHelpMentionsHeadChangedVerboseDetails`、`scripts/acceptance.ps1`（通常・worktree）で、通常表示・`--json`・`--json-summary` × `--verbose` 有無・`--no-progress` における `--verbose` 時の両HEAD表示と非 `--verbose` 時の非表示、終了コード2・`unknown`・`coverage.complete=false`・要約件数 `null`、バイナリ単体ヘルプの案内、全状態ファイルの不変を確認した。
- 外部依存は追加していない。

## 大小文字のみの改名検出と角括弧を含むパスの個別指定（2026-12-13、Issue #18・#19）

[Issue #18](https://github.com/shouhon/workscope/issues/18)と[Issue #19](https://github.com/shouhon/workscope/issues/19)を採用し、Windowsでの大小文字だけの改名を削除と追加として検出し、`--allow` と `--include-ignored` で角括弧 `[]` を含むパスをパターン展開せずに個別指定できるようにした。機能追加としてCLI版を `0.13.3` から `0.14.0` へ更新した。保存・JSON形式（`schema_version: 1`）、既存の保護境界、`*`・`?` の拒否は維持する。

- 基点は `5ce9ec927713e2c7c5d0fe5d9d8ecc1f2202af3b`。必須検証 `pwsh -NoProfile -File ./scripts/verify.ps1` とミューテーションテスト `pwsh -NoProfile -File ./scripts/test-mutation.ps1`（変異6件すべて検出）を実行し、成功した。
- 整形、`go vet`、全Goテスト（`internal/baseline`・`internal/cli`）、Windowsビルド、版表示（`workscope 0.14.0`）、総合・個別ヘルプ、通常・worktreeの実行ファイル受入確認、Release判定・公開保護の検査が成功した。ローカル実行ファイル `dist/workscope.exe` のSHA-256は `C6DDEEAB5CAA3CFA24A245A8EB41674BB8CE8C5E17A62E2118C5E53AD1085525`。
- `TestWindowsUntrackedCaseOnlyRenameDetected`、`TestWindowsParentDirectoryAndTrackedCaseOnlyRenameDetected`、`TestWindowsDanglingSymlinkAndIgnoredCaseRename`、`TestCLIWindowsCaseOnlyRenameDetected`、`scripts/acceptance.ps1`（通常・worktree）で、範囲外未追跡ファイルの大小文字改名（`out_of_scope`・1）、範囲内改名（`within_scope`・0、変更一覧に削除と追加を保持）、実名不変時の `--allow` 表記揺れでの非誤検出、親ディレクトリ・追跡済みファイル（`git mv` と作業ツリーのみ）・壊れたシンボリックリンク・`--include-ignored` での改名検出を確認した。
- `TestBracketPathsAllowedLiterallyWithoutPatternExpansion`、`TestBracketPathsWorkWithExtendAndIncludeIgnored`、`TestCLIBracketPathsInBeginExtendAndIncludeIgnored`、`TestHelpMentionsBracketPathsAndWildcardRestrictions`、`scripts/acceptance.ps1`（通常・worktree）で、`app/[id]/page.ts` に対する `begin --allow`、`begin --extend`、`check --include-ignored` の成功、`app/i/page.ts` がパターン展開されず範囲外になること、`*`・`?`・未記録ファイル・ディレクトリ・ルート外・管理領域の64拒否、開始記録の保持とヘルプ表示を確認した。
- 外部依存は追加していない。

## 許容パスの参照失敗と引数誤りの分離（2026-11-19、Issue #13）

[Issue #13](https://github.com/shouhon/workscope/issues/13)を採用し、`begin`・`begin --extend` の `--allow` 確認で、形式不正・禁止領域・リンクやファイル配下（`invalid_allow`・64）と、`Lstat`（`fs.ErrNotExist` 以外）・実名取得の参照失敗（`unreadable_path`・2）を分離した。機械判定用コードと終了コードの分類変更により、CLI版を `0.12.1` から `0.13.0` へ更新した。保存・JSON形式（`schema_version: 1`）と未作成パス（`future`）の扱い、既存記録と保護境界は維持する。

- 基点は `27934035a85661a6c4ad96d5d92fbe0a80d44b23`。`checkstamp` で入力を記録して `pwsh -NoProfile -File ./scripts/package.ps1` を実行し、成功した。実行IDは `2cca308d43f8f74bf051a8f5fd577f3f`。入力は `cmd`、`internal`、`scripts`、`go.mod`、`.github`、`AGENTS.md`、`.gitignore`、`README.md`、`docs/requirements.md`、`docs/usage.md`、`docs/architecture.md`。結果採用直前の同じ作業ディレクトリでの `checkstamp status` は `valid`・終了コード0・実行前後および現在の入力の差分0件だった。この受入結果と開発計画の文書は検証入力に含めず、差分と参照を別に確認した。
- 必須検証の整形、`go vet`、全Goテスト、Windowsビルド、版表示、総合・個別ヘルプ、通常・worktreeの受入確認、Release判定・公開保護の検査が成功した。ローカルのZIP、Scoop定義、SHA-256一覧を作成し、版表示が正本と同じ `workscope 0.13.0` であることを確認した。ローカル実行ファイルのSHA-256は `0CDEF7CF15B97430FC22EEEA772495476619470D984B2FBAB45C28BF83E2FD7F`。
- `TestUnreadableAllowFailuresAreSafeAndClassified` と `TestNormalizeAllowActualNameFailureIsUnknown` で、権限拒否・確認中の消失・原因未確認のエラーに対して `unreadable_path`・終了コード2・確認段階・原因区分・ルート相対要素が返り、生の絶対パスとOSエラー本文が漏れないことを確認した。
- `TestWindowsUnreadableAllowIsUnknownForBeginAndExtend`、`TestWindowsCLIUnreadableAllowDiagnosticsAndModesPreserveState`、`scripts/acceptance.ps1`（通常リポジトリ・worktree）で、実在パスの親ディレクトリを共有制限した状態での `begin`・`begin --extend` が、通常表示・詳細JSON・要約JSONと `--verbose` 有無にかかわらず `unknown`・`unreadable_path`・終了コード2になることを確認した。失敗したパス要素、終了コード2のPowerShell案内、単一JSON、形式不正の64（`invalid_allow`）、状態保存先・開始記録・対象・インデックス・HEAD・Git設定の保持も確認した。
- 読み取り専用の補助担当が本体差分・テスト・文書を独立点検し、重大な不具合・回帰・仕様逸脱はなかった。軽微な指摘（非Windowsでのテスト互換性とサブテスト名の明確化）を主担当が反映した上で、最終入力へ `checkstamp` 付き必須検証を実行した。元のサンドボックス環境でのOSエラー具体値自体は未確認であり、Windows上の共有制限による再現で参照不能の経路を確認している。外部依存は追加していない。

## HEAD変更時の照合タイミングと対処の案内（2026-11-16、Issue #12）

[Issue #12](https://github.com/shouhon/workscope/issues/12)を採用し、`head_changed` の診断と `check --help`・`-h` に、コミット前の最終照合とHEAD変更後の確認方法を収録した。判定・保存の処理は変えず、表示の修正としてCLI版を `0.12.0` から `0.12.1` へ更新した。

- 基点は `839c286df726e6c71e8ace4aef7e03a412ca7409`。`checkstamp` で入力を記録して `pwsh -NoProfile -File ./scripts/package.ps1` を実行し、成功した。実行IDは `a21f103de2d19013800b95dcafb6f484`。入力は `cmd`、`internal`、`scripts`、`go.mod`、`.github`、`AGENTS.md`、`.gitignore`、`README.md`、`docs/requirements.md`、`docs/usage.md`、`docs/architecture.md`。結果採用直前の同じ作業ディレクトリでの `checkstamp status` は `valid`・終了コード0・現在の入力の変更0件だった。この受入結果と開発計画の文書は検証入力に含めず、差分と参照を別に確認した。
- 必須検証の整形、`go vet`、全Goテスト、Windowsビルド、版表示、総合・個別ヘルプ、通常・worktreeの受入確認、Release判定・公開保護の検査が成功した。ローカルのZIP、Scoop定義、SHA-256一覧を作成し、版表示が正本と同じ `workscope 0.12.1` であることを確認した。ローカル実行ファイルのSHA-256は `83283A16EA3B286EEE459E323C94AD12EC2E963D20654AFD3997ECED69791B63`。
- `scripts/acceptance.ps1` で、同じ開始記録に対するコミット前の範囲内照合と、コミット後の `head_changed`・`unknown`・`coverage.complete=false`・終了コード2を確認した。要約の総件数 `null`、下限 `observed_counts`、検出済みの範囲外変更も維持した。
- 通常表示・詳細JSON・要約JSONで、進捗表示の有無にかかわらず、開始時と同じHEADが必要であること、コミット前の最終照合、開始記録の保持、以前の結果を現在の成功結果として扱わないこと、コミットと対象差分の別途確認、後付けの取り直しの禁止を確認した。Git・文書・ソースがない実行ファイルだけの環境でも、両方のヘルプ指定から案内を取得できた。
- JSONオブジェクト1件と標準エラーの分離を維持し、開始記録のバイト列、対象、実体側のインデックス、HEAD、共通Git設定が照合前後で不変であることを通常・worktreeで確認した。本体の差分と判定・保存・出力の経路は主担当が別の観点で点検し、独立評価は行っていない。外部依存は追加していない。

## 無視対象になった記録済みファイルの明示照合（2026-11-11、Issue #11）

[Issue #11](https://github.com/shouhon/workscope/issues/11)に対応し、`check --include-ignored <ファイル>` を追加した。CLI版は機能追加として `0.11.2` から `0.12.0` へ更新した。未指定時の保護と保存形式を維持し、開始記録の更新を伴わず、記録済みパスだけを再照合する。

- 基点は `7d0d5ad8853596cef6fb292401ffcea7cb7cd9de`。`checkstamp run --label issue-11-final --input cmd --input internal --input scripts --input go.mod --input .github --input AGENTS.md --input .gitignore --input README.md --input docs/requirements.md --input docs/usage.md --input docs/architecture.md --json-summary -- pwsh -NoProfile -File ./scripts/package.ps1` が成功した。実行IDは `96dd9f2518877ba9515873090b3af3ba`。結果採用時の同じ作業ディレクトリでの `checkstamp status` は `valid`・終了コード0・現在の入力の変更0件だった。この結果を書く受入・開発計画文書は検証入力に含めず、差分と参照を別に確認した。
- `package.ps1` 内の必須検証で、整形、`go vet`、全Goテスト、Windowsビルド、総合・個別ヘルプ、通常・worktreeの受入確認、Releaseの判定・公開保護の検査が成功した。ZIP、Scoop定義、SHA-256一覧もローカルへ作成した。版表示は正本と同じ `workscope 0.12.0`、ローカル実行ファイルのSHA-256は `D4C508EE3B974CB7D3DAFD90A1E2DA073798CD939255C5A64B11825FC47241F9`。
- 通常・詳細JSON・要約JSONで、明示したパスと終了コードを確認した。`coverage_changed` の診断から追加指定とヘルプへ到達し、実行ファイルだけの環境でも使い方と制約を取得できた。指定が次回へ永続化されないこと、開始記録のバイト列、対象、インデックス、共通Git設定が不変であることも確認した。
- `TestIncludeIgnoredDoesNotFollowReplacedParentLink` と `TestIncludeIgnoredRejectsChangesBetweenSnapshots` は追加の詳細表示でも実行し、権限による省略なしで成功した。読み取り専用の補助担当が本体差分と保護経路を独立点検し、重大な不具合・要件逸脱は見つからなかった。実行検証と最終判断は主担当による。
- 変更した要件・利用手順・構成文書のローカルリンクと見出し参照を `lychee --offline --include-fragments --no-progress` で検査し、エラー0件だった。外部依存は追加していない。

| 受入条件 | 確認箇所と結果 |
| --- | --- |
| 除外後も不変 | `TestIncludeIgnoredComparesKnownFilesWithoutUpdatingBaseline` と通常・worktreeの実行ファイルで、作業ファイルとインデックスの `.gitignore` 差分だけを報告し0 |
| 除外と同時の内容変更・許容外の既知ファイル | 同テスト、`TestIncludeIgnoredCLIFormatsAndScope`、受入スクリプトで本文の差分を検出。許容内は0、許容外は1 |
| 未指定・未記録の対象を読まない | `TestIncludeIgnoredDoesNotIncludeOtherKnownFiles`、Windowsテストと実行ファイルで新しい無視対象を排他ロックしたまま正常に照合。未指定の既知ファイルは引き続き2 |
| 読取不能・種類変更・リンク・取得中の変化 | Windowsの排他ロックで2と別の範囲外変更を併記。ディレクトリへの種類変更は差分だけを報告し新しい配下を読まず、親リンクと取得中の変化は2 |
| 不正指定と記録の保持 | 未記録・ディレクトリ全体・管理領域・ルート外などを64で拒否。複数指定・重複・Windowsの大小文字と区切り・下位ディレクトリからの起動を確認し、記録とGit状態を保持 |

## PowerShellの終了コードの案内（2026-11-11、Issue #10）

[Issue #10](https://github.com/shouhon/workscope/issues/10)と利用者の追加依頼に対応し、利用ガイドだけでなく、判定不能時の実行結果と全体・各コマンドのヘルプへ案内を組み込んだ。表示の修正としてCLI版を `0.11.1` から `0.11.2` へ更新した。JSON・保存形式と終了コードの意味は維持する。

- 基点は `b600b2340928f52f7420f3f123698e3cb152aa57`。`checkstamp run --label issue-10-powershell-exit --input cmd --input internal --input scripts --input go.mod --input .github --input AGENTS.md --input docs/requirements.md --input docs/usage.md --input docs/architecture.md --input README.md --json-summary -- pwsh -NoProfile -File ./scripts/package.ps1` が成功した。実行IDは `7c86381d3620bfcdc47b827d9aa498e6`。採用直前の `checkstamp status` は `valid`・子の終了コード0・現在の変更0件だった。この結果を書く受入・開発計画文書は検証入力に含めず、差分と参照を別に確認した。
- 必須の整形確認、`go vet`、全Goテスト、Windowsビルド、版表示・ヘルプ、通常・worktreeの受入確認、Releaseの判定・公開保護の検査が成功した。実行ファイルの版表示は正本と同じ `workscope 0.11.2`。ZIPの実行ファイルとLICENSE、Scoop定義の版・ZIPハッシュ、SHA-256一覧の整合も確認した。
- 同じ判定不能の入力で、`pwsh -Command` に明示的な `exit` がないと外側は1、JSON加工が後続すると0になることを再現した。CLI直後に保持した `$LASTEXITCODE` を最後に返すと、JSON加工の有無にかかわらず2を保持した。通常・worktreeの両方で0・1・2・64の引き継ぎと、対象・記録・インデックス・Git設定の不変を確認した。
- 通常表示・詳細JSON・要約JSON、`--no-progress` 指定時にも、自身の終了コード2とPowerShellの対処を標準エラーへ一度だけ表示した。標準出力のJSONはオブジェクト1件のまま。Gitや文書を参照できない場所でも、実行ファイル単体の全体・各コマンドのヘルプに実行例があり、状態を作らないことを確認した。
- 読み取り専用の補助担当が共通の終了処理、各ヘルプ、JSONの非混入、検査の厳密さ、PowerShellの再現条件を独立確認し、修正が必要な不具合は見つからなかった。補助担当は検査を実行せず、実行検証と最終判断は主担当が行った。

## 開始状態を保持した許容範囲の追加（2026-11-09、Issue #8）

[Issue #8](https://github.com/shouhon/workscope/issues/8)を採用し、`begin --extend --allow <追加対象> --reason <理由>` を追加した。機能追加としてCLI版を `0.10.0` から `0.11.0` へ更新した。最初の開始状態は保持し、許容範囲と追加履歴だけを更新する。従来の記録を変換せず読み、保存・JSON形式は付加項目として `schema_version: 1` を維持する。

- 基点は `a1e1df5dcb8a914a0dc3935bde0788e621e743e9`。`checkstamp run --label issue-8-final --input cmd --input internal --input scripts --input go.mod --input .github --input AGENTS.md --input .gitignore --input README.md --input docs/requirements.md --input docs/usage.md --input docs/architecture.md --json-summary -- pwsh -NoProfile -File ./scripts/verify.ps1` が成功した。実行IDは `1f6405dd45bed05a1ccbcfe68be6d533`。結果採用時に同じ作業ディレクトリで `checkstamp status` が `valid`・終了コード0、現在の入力の変更0件と確認した。この結果を書く受入・開発計画文書は入力に含めず、差分と参照を別に確認した。
- 整形、`go vet`、全Goテスト、Windowsビルド、総合・個別ヘルプ、通常・worktreeの実行ファイルの受入確認、既存のRelease判定・公開保護の検査が成功した。実行ファイルの表示は正本と同じ `workscope 0.11.0`、SHA-256は `1357C962A7585CC2E30851B662E519ACF258103447DBA506A108F5FB37DABBB9`。
- `TestScopeExtensionPreservesOriginalStateAndOtherTasks` と受入スクリプトで、複数回の追加後も記録ID、開始日時、HEAD、ファイル、インデックス、開始前の変更が不変で、別タスクも保持されることを確認した。未編集対象の追加後の編集を開始時から照合し、無関係な変更が範囲外に残ること、`check`・`list` の読み取り専用、明示した `--replace` の取り直しも確認した。
- 追加前の作業ファイルの編集、インデックスだけの変化、開始前からの未コミット変更、削除済み対象を追加履歴へ残すことを確認した。ディレクトリと未作成パスの配下、似た名前の範囲外、元はファイルだった許容対象の種類の保持も確認した。
- 不正なパス・指定・理由、記録の欠落・破損・別ルート・未知形式、HEAD変更、追加履歴の欠落・矛盾・不正日時・範囲外の変更パスを拒否した。同時の記録取り直し、保存先の差し替え、Windowsの読取不能・置換失敗を再現し、元の記録と競合した処理の内容を保持した。
- 通常表示・詳細JSON・要約JSONで履歴と終了コードを確認した。要約は履歴の日時・理由・件数だけを返し、パス明細を含めない。`lychee --offline --include-fragments --no-progress` で変更文書のローカルリンクと見出し参照も検査し、エラー0件だった。
- 読み取り専用の補助担当が製品コードと受入確認を独立点検し、重大な不具合は見つからなかった。旧CLIは保存先全体を形式検証するため、拡張後は同じ `.workscope` の全記録を対応したCLIで扱う注意を、指摘に従って利用ガイドと要件へ明記した。実行検証と最終判断は主担当による。外部依存は追加していない。
- Issue #7は基点の `0.10.0` で導入済みと確認した。空の保存先の安全な再利用は今回の必須検証でも成功した。専用の追加オプションは現行の `begin` と役割が重なるため追加しない。

## 空の状態保存先での開始（2026-11-09、Issue #7）

[Issue #7](https://github.com/shouhon/workscope/issues/7)に対応し、通常の空の `.workscope` を、追加指定や利用者の確認なしで `begin` から利用できるようにした。既定の開始動作を変える機能追加としてCLI版を `0.9.1` から `0.10.0` へ更新した。保存・JSON形式、既存記録の取り直し、終了コードの意味は維持する。`check` と `list` は空の保存先を初期化しない。

- 基点は `a4dce7f4e7c79e1d965d379597f8b51aa598f403`。`checkstamp run --label issue-7-verify --input cmd --input internal --input go.mod --input scripts --input .github --json-summary -- pwsh -NoProfile -File ./scripts/verify.ps1` が成功した。実行IDは `e3555cac4aa75f90e6073e2d8d7f1d2e`。結果採用直前に同じ作業ディレクトリで `checkstamp status` が `valid`・終了コード0、現在の入力の変更0件であることを確認した。文書は入力に含めず、差分と参照先を別に確認した。
- 整形、静的検査、全Goテスト、Windowsビルド、総合・個別ヘルプ、通常・worktreeの実行ファイルの受入確認、Releaseの判定・公開保護の検査が成功した。版表示は正本と同じ `workscope 0.10.0`、実行ファイルのSHA-256は `084C5E7F80FDCF9E656082D446D490380CDD92C7433E4A19A99400EC435CF6BB` だった。
- `TestBeginUsesExistingEmptyDirectory` は修正前に4条件とも拒否で失敗し、修正後は既定・名前付き記録と `--replace` 指定あり・なしの全条件で成功した。既存ディレクトリの実体、対象ファイル、インデックス、HEAD、Git設定、`.gitignore` の保持と、開始前の編集を開始後と扱わないことを確認した。
- `TestBeginRejectsChangesToInitiallyEmptyDirectory` は保存前の差し替え、削除、別用途・隠し項目・記録・ロックの追加を再現し、終了コード2と並行処理の内容保持を確認した。未作成だった保存先が取得中に作られる競合と、既存記録の取り直しに失敗する場合の保護も、従来のテストで確認した。
- Windowsの読取不能な空ディレクトリ、外部へのシンボリックリンクとジャンクションを拒否した。新規確定時の同名ファイル・ディレクトリ・リンクを置換しないこと、一時ファイル名を別ファイルへのリンクへ差し替えても、作成したファイルのハンドルだけを使い、参照先の内容と元のパスを保護することを確認した。これらの対象テストはスキップなしで成功した。
- CLIの通常表示・詳細JSON・要約JSONで記録成功と単一JSONを確認した。受入スクリプトは通常・worktreeの双方で、空の保存先の読み取り専用確認、名前付き記録の通常・要約表示、既定記録の詳細表示、続く `check` と対象・Git状態の保持を確認した。
- 読み取り専用の独立確認で指摘された新規確定の互換性、確定後の保存先照合、一時ファイル名の再解決を修正し、修正箇所の再確認で新たな指摘はなかった。実行検証と最終判断は主担当による。Windowsの新規確定はハードリンクを必要としないが、FAT・exFATの実環境では未確認である。

## 実行バイナリ内の対処案内（2026-11-09、Issue #6の再対応）

前回の文書整備だけでは、実行バイナリしか渡されない利用者・LLMが対処を判断する条件を満たしていなかった。今回は確認不能時の診断と内蔵ヘルプへ手順を収録し、CLI版を表示案内の修正として `0.9.0` から `0.9.1` へ更新した。実体確認処理、保存形式、JSONの項目、終了コードは維持した。

- 基点は `1fe88025944a6fb55245c552b20e550330b7951c`。`checkstamp run --label issue-6-binary-guidance --input go.mod --input cmd --input internal --input scripts --input .github -- pwsh -NoProfile -File ./scripts/verify.ps1` が成功した。実行IDは `95228cac3bd6e8f71cbc5b5401af827f`。結果採用直前に同じ作業ディレクトリの `checkstamp status` で `valid`・終了コード0を確認した。文書は記録の入力に含めず、差分とローカルリンクを別に確認した。
- 整形、静的検査、全Goテスト、Windowsビルド、ヘルプと版表示、通常・worktreeの実行ファイルの受入確認、既存のRelease検査が成功した。版表示は `workscope 0.9.1` で正本と一致し、実行ファイルのSHA-256は `4C37CAD5C618A6C57CFF31BFD3B31F8A23E90EBD3C8653E5A76463B2A316DC6A` だった。
- `scripts/acceptance.ps1` は実行ファイルだけを一時ディレクトリへコピーし、PATHからGitを外して、総合・`begin`・`check`・`list` の `--help` と `-h` を起動した。承認された実行経路、同条件の読み取り専用確認、編集前の記録成功、既存記録の保持、停止条件、後付け記録の限界、実行例を外部文書なしで取得でき、状態を作らないことを確認した。
- Windowsで読み取り権限を持ち共有を許さないディレクトリハンドルを開き、信頼先の参照不能を再現した。コピーした実行ファイルを通常・worktreeの一時リポジトリから起動し、通常表示・詳細JSON・要約JSONに必要な対処と停止条件が含まれることを確認した。`--verbose` がなくても案内が読め、詳細指定の有無、単一JSON、`unknown`・2、パスの伏せ字、開始記録を作らないこと、対象・インデックス・HEAD・Git設定の保持も確認した。
- `TestTrustRepositoryReferenceFailuresAreSafeAndClassified` は、確認段階ごとのアクセス拒否・原因未確認・確認中の消失でも通常の `message` に対処と停止条件が含まれ、診断の伏せ字・分類が維持されることを確認する。
- 読み取り専用の独立確認で、診断と内蔵ヘルプの到達性、案内の条件、受入スクリプトを点検し、修正必須の指摘はなかった。テスト実行と最終判断は主担当による。
- 共有制限の再現は元の制限付き環境でのアクセス拒否と同一ではない。元の拒否API・パス要素と最小権限での代替APIの有効性は引き続き未確認で、今回の修正はバイナリ内の対処案内の不足を対象とする。

## 開始記録の一覧・進捗抑制・制限付き環境の利用手順（2026-11-09）

[Issue #4](https://github.com/shouhon/workscope/issues/4)の記録一覧と[Issue #5](https://github.com/shouhon/workscope/issues/5)の進捗抑制を追加した。[Issue #6](https://github.com/shouhon/workscope/issues/6)は、実体確認処理を維持し、受入条件にある利用手順の整備で対応した。CLI版は機能追加により `0.8.0` から `0.9.0` へ更新し、保存形式と既存のJSON・終了コードは維持した。

- 検証対象は開始コミット `b6bdbe0cf6e236ed4cd1bc9259a5bd6f2180b80b` に今回の製品コード・テスト・検証スクリプトを加えたソース。`checkstamp run --label issues-4-5-6 --input go.mod --input cmd --input internal --input scripts --input .github -- pwsh -NoProfile -File ./scripts/verify.ps1` が成功した。実行IDは `de4d0163a0b443304f189dae38f576fd`。同じ作業ディレクトリでの `checkstamp status` は `valid`・終了コード0だった。文書は記録の入力に含めず、差分と出典を別に確認した。
- 整形、`go vet`、全Goテスト、Windowsビルド、総合・各コマンドのヘルプ、版表示、通常の作業ツリーとworktreeの実行ファイルによる受入確認、既存のRelease判定テストが成功した。実行ファイルの版表示は `workscope 0.9.0` で正本と一致し、SHA-256は `EC32D3A31B3E2F18346BF7455753D495C06250E6634873040767EA8695B50E13` だった。
- `TestListRecordsWithoutCheckingCurrentHead` は既定記録と大小文字の異なる日本語タスクを通常・worktreeで作成し、HEAD変更後も選択用の一覧を取得できること、同じ記録の `check` は判定不能になること、記録・対象・インデックス・HEAD・Git設定を変更しないことを確認した。保存先未作成、既存の空の保存先、破損、未対応版、別ルート、名前不一致、別用途、リンクも区別する。
- Windowsで共有を許さないハンドルを使い、記録の参照拒否を `state_unreadable`・`unknown`・2とし、正常な0件へ変換せず記録を保持することを確認した。参照不能と別用途の内容を分けるため、記録読み取り時の診断も整理した。
- `TestNoProgressPreservesResultsDiagnosticsAndRecords` は通常・詳細JSON・要約JSONで、範囲内・範囲外・記録欠落・引数誤りの出力と終了コード、既存記録の保持を比較する。遅いGitを使う既存テストには、1秒を超えても定期・終了時の進捗を出さない確認を追加した。実行ファイルでも通常・worktreeの両方で結果と終了コードを比較した。
- 主担当の検証とは別に、読み取り専用の補助担当が一覧・記録保護・進捗抑制・利用手順を静的に点検し、修正必須の指摘はなかった。テスト実行と最終判断は主担当による。
- 制限付きシェルはプロセス起動前の初期化で失敗し、Issue #6にある実体解決時のアクセス拒否は再現できなかった。環境の承認経路では今回の編集前の `begin` が成功したが、制限下での成功や代替APIの有効性を確認したとは扱わない。必要な参照権限、読み取り専用の比較、編集前の記録、停止条件、後付け記録の限界を[利用ガイド](usage.md#制限付き実行環境で実体確認が拒否される場合)へ記載した。パス文字列での代用や実体照合の緩和は導入していない。

## 信頼先の確認段階と原因の診断（2026-10-31）

[Issue #3](https://github.com/shouhon/workscope/issues/3)に対応し、信頼先の形式不正・不存在・ディレクトリ以外・Gitルートとの不一致を別々の診断コードと64で返し、確認不能は `trust_repository_unreadable`・2へ分けた。機械判定用コードと終了コードの分類変更によりCLI版を `0.7.0` から `0.8.0` へ更新し、保存・JSON形式は `schema_version: 1` を維持した。

- `TestTrustRepositoryDiagnosticsAndOutputModesPreserveState` は `begin`・`check` の通常表示・詳細JSON・要約JSONで、4種類の拒否、`--verbose` による詳細の有無、確認段階、パスの非表示、既存記録・対象・Git設定の保持を確認する。従来の不正引数、所有権拒否からの復旧、worktree限定、広い信頼設定の除外の検査も維持した。
- `TestTrustRepositoryReferenceFailuresAreSafeAndClassified` は、ラップしたアクセス拒否・不存在・未知のOSエラーを使い、段階別の原因区分、64と2の区別、パス識別子、生のパス・OSエラー本文の非表示を確認する。実際のアクセス権限は変更していない。`TestTrustRepositoryDisappearanceIsUnknown` は一時的な信頼先を最初の確認後に消し、`begin --replace`・`check` がともに2で停止して既存記録を保持することを確認する。
- `TestTrustRepositoryIdentityDoesNotReopenPath` は、ハンドルから取得済みの実体情報を、対象が消えた後も追加参照なしで比較できることを確認する。`TestTrustRepositoryIdentityWithOpenDirectory` は別の読取ハンドルを保持した正常系を確認する。保持ハンドルによる共有違反はこの環境では再現せず、元のサンドボックス環境の失敗APIも未特定である。
- 読み取り専用の独立確認で、Windowsの `os.SameFile` が内部のファイルID取得失敗も不一致として返す点を指摘された。主担当が導入済みGoのソースで確認し、開く処理とハンドルの `Stat()` の失敗を観測して2へ分ける修正を行った。修正後の独立確認では重大な残件はなかった。外部依存は追加していない。
- `scripts/acceptance.ps1` は通常リポジトリとworktreeの両方で4分類の64と詳細表示を確認し、正しいルートを指定した未記録タスクの `check` が `baseline_missing`・2まで進むことを確認した。拒否した実行は対象・インデックス・HEAD・Git設定・保存先を変更していない。
- 検証対象は開始コミット `829eae716307dc989394e2099d3d519a5cf7d728` に今回の差分を加えたソース。`cmd`・`internal`・`scripts`・`go.mod`・`.github`・`AGENTS.md`・要件・利用手順・構成文書を入力とした `checkstamp` の実行ID `d6fa885377b040175bc3d91e1c035c61` で `./scripts/verify.ps1` が成功し、結果採用直前の `status` も `valid`・終了コード0だった。この受入文書と開発計画は入力に含めていない。実行ファイルの版表示が正本と一致し、SHA-256は `E711A560090D7C90C9008AB21F26845EA9D5BDB99ED9AFCB18D632065B0D9BC3` だった。

## 要約JSON出力の確認結果（2026-10-29）

[Issue #2](https://github.com/shouhon/workscope/issues/2)の追加要件を、CLIテストと実行ファイルの受入確認で検証した。

- `begin`・`check` の `--json-summary` が、識別情報・判定・照合範囲・件数・問題を返し、4種類の変更一覧を省くことを確認した。開始前の変更と追加編集、作業ファイルとインデックスの別集計、タスク名と開始記録ID、従来の詳細JSONとの件数・照合範囲の一致を確認した。
- HEAD変更時とWindowsの共有制限による実際の読取不能時に、総件数を `null` とし、確認できた範囲外の変更を `observed_counts` に保持することを確認した。Git未検出、開始記録の欠落・破損・保存失敗、引数誤りでも未確認を0件にせず、`--verbose` による診断詳細の出し分けと出力失敗時の終了コード2を確認した。
- `scripts/acceptance.ps1` は通常の作業ディレクトリとworktreeの両方で、要約と終了コード0・1・2・64、JSONオブジェクト1件、標準エラーの進捗、対象・Git状態・既存記録の保護を確認した。`--json` との併用を状態変更前に拒否し、選んだタスクの記録を使うことも確認した。
- 検証対象は開始コミット `5c4d88248cf4933b8101674063ade1e34266c62a` に今回の差分を加えたソースで、`go.mod`・`cmd/`・`internal/`・`scripts/` を `checkstamp` の入力とした。実行ID `4798b13c2572e7b2bf11869031106714` の `./scripts/verify.ps1` は終了コード0で成功し、結果採用前の `checkstamp status` も `valid`・終了コード0だった。
- ビルド済み実行ファイルの版表示が `internal/version/version.go` の正本と一致した。SHA-256は `E706F4B6D46F4539495AF2F17778BD11C8BD40448891D4E930C1ECEF8EFE82DB`。読み取り専用の補助担当による独立した静的確認で修正指摘はなく、実行結果と最終変更は主担当が確認した。外部依存は追加していない。

## 再実行

プロジェクトのルートで `./scripts/verify.ps1` を実行する。整形、静的検査、全Goテスト、Windowsビルド、ヘルプ・版表示に続き、`scripts/acceptance.ps1` が実行ファイルを確認する。ビルド済みの実行ファイルを確認する場合は `./scripts/acceptance.ps1` を単独で実行できる。

受入スクリプトは、自分で作った一時リポジトリだけを操作する。日本語・空白を含む通常の作業ディレクトリと追加のworktreeを作り、それぞれの配下からCLIを起動する。対象ファイル、インデックスの実体、HEAD、共通Git設定、worktree固有設定、worktreeの `.git` ファイル、開始記録のSHA-256を操作前後で比較する。開始記録の作成・明示した取り直し以外は、記録の変更を認めない。検証データは実行ごとに作り、終了時に除去する。

## 要件と検査の対応

| 受入条件 | 自動テストと実行ファイルでの確認 |
| --- | --- |
| 1. 開始前の未コミット変更を区別 | `TestCheckSeparatesPreexistingChangesAndReediting`。受入スクリプトでは追跡済み・未追跡の開始前変更を残したまま、開始後の変更が空で終了コード0となることを両作業ディレクトリで確認する |
| 2. 同じ変更済みファイルの再編集を検出 | 同テストで、Git状態の印が同じでもハッシュの変化を確認する。受入スクリプトでは `config.toml` の再編集を範囲外として報告し、インデックスの変化と分けて確認する |
| 3. ディレクトリの配下と似た名前の別パスを区別 | `TestCheckChangeKindsAndDirectoryBoundaries`、`TestCheckFileAllowDoesNotExpandAfterTypeChange`。受入スクリプトでは `Src` 内の追加・変更・削除と未作成の許容パスの配下を終了コード0、`Src2` の変更を1として確認する |
| 4. 空白・日本語・改行などを保持 | `TestWindowsCheckAllowHandlesCaseAndSeparators`、`TestWindowsAllowUsesActualNames`。受入スクリプトで日本語・空白・大小文字・区切りを実ファイルで確認する。改行・タブは `TestGitParsersPreserveWhitespaceAndNewlines` と `TestComparisonPreservesControlCharactersThroughJSON` の解析用データで、複数パスの分割、比較、範囲判定、JSONへの往復を確認する |
| 5. 判定不能を成功扱いにしない | `TestWindowsUnreadableFileNeverRecordsSuccess`、`TestWindowsCheckKeepsOutOfScopeChangesWithUnreadableFile`、`TestCheckRejectsMissingAndInvalidBaseline`、`TestCheckUnknownAndOutOfScopeCoexist`、`TestBeginSubmoduleNeverReportsCompleteSuccess`。受入スクリプトではHEAD変更と範囲外変更の併記、破損記録を終了コード2として確認する |
| 6. 外部リンク先を走査せずリンク自体を比較 | `TestBeginDoesNotFollowLinks`、`TestCheckLinkTargetChangesWithoutFollowingContents`、`TestCheckReportsNewParentLinkAlongsideUnreadableDescendant`。実際のシンボリックリンクを使い、リンク先内容の変更が差分に現れず、参照先文字列の変更が現れることを確認する。`TestWindowsJunctionIsNeverTraversed` はジャンクションを対象外として停止することを確認する |
| 7. 対象・Git状態・開始記録を許可なく変更しない | `TestBeginRecordsContentIndexAndGitStateWithoutChangingInputs`、`TestBeginProtectsExistingRecordAndReplacesExplicitly`、`TestWindowsFailedReplacementPreservesBaseline`。受入スクリプトで通常・worktree両方の `begin`、`check`、ヘルプ、版表示、引数エラー、既存記録の拒否、明示した取り直し、破損記録の拒否について対象とGit状態を比較し、許可しない記録更新も検出する |
| 8. 配列の安定順・JSON・終了コード | `TestCheckSeparatesPreexistingChangesAndReediting`、`TestCheckChangeKindsAndDirectoryBoundaries`、`internal/cli/run_test.go` のJSON・日本語・出力失敗テスト。受入スクリプトで同一状態の出力全体の一致、固定項目と配列、標準出力のJSONオブジェクト1件、標準エラー、終了コード0・1・2・64を確認する |
| 追加要件9. タスク名ごとの開始記録 | `TestTaskRecordsCoexistAndSelectIndependentBaselines`、`TestTaskRecordsCanPrecedeDefaultRecord`、`TestTaskNamesRejectUnsafeAndAmbiguousArguments`、`TestTaskRecordsProtectMismatchedAndUnreadableState`、保存時の競合テスト、`TestWindowsFailedReplacementPreservesBaseline`、CLIのタスク引数・表示テスト。受入スクリプトで従来の記録と複数タスクの併存、開始時点・許容範囲、未記録名と上書きの拒否、選択した記録だけの取り直しを通常・worktreeの両方で確認する |
| 追加要件10. Git診断・進捗・個別ヘルプ | `TestOwnershipDiagnosticExplainsDirectGitDifference` で、環境設定を渡した直接Gitの成功と、内部Gitの所有権拒否、伏字、開始記録の保持、一時信頼による復旧と指定省略時の再拒否を確認する。`TestTrustRepositorySupportsWorktreeAndLimitsExistingWildcard` と不正引数テストで、worktreeの限定、恒久設定の保持、広い信頼指定の除外、ルートの一致を確認する。`TestGitUnavailableOutputAndExitCodes` で未検出・起動失敗・起動後の権限拒否を機械コードで区別し、要約と詳細、単一JSON、終了コード2を確認する。既存の分類・伏字・進捗・個別ヘルプの検査を維持し、受入スクリプトで保存失敗2と通常・worktreeの非破壊性を実行ファイルでも確認する |

## 空の状態保存先の診断・復旧の確認結果（2026-10-28）

- 基点は `a7ec58a134ee4f572c621400ac6461b0d6bea4a2`。Issue #1に対応し、空と確認できた既存の `.workscope` に限って、原因と安全な復旧案内を表示する。診断の修正としてCLI版を `0.6.0` から `0.6.1` へ更新した。`unknown`・`foreign_state`・終了コード2、JSONオブジェクト1件、保存形式と既存の保存先保護は維持した。
- `TestEmptyStateDiagnosticsPreserveDirectory` の再現条件は修正前に診断不足で失敗し、修正後は従来・タスク別の `begin`・`begin --replace`・`check` と通常・JSON・詳細表示の24通りが成功した。拒否の前後で空の保存先、対象ファイル、インデックス、HEAD、Git設定が変化しないことも確認した。
- `scripts/acceptance.ps1` で、通常リポジトリとworktreeの両方を確認した。空の保存先を自動採用せず、`--replace` や `--trust-repository` でも拒否すること、表示とJSONの診断の一致、隠しファイルを含めた空の保持を確認した。通常ディレクトリと未使用の退避先を確認して別名へ退避した後は、`begin` が `recorded`・0、続く `check` が `within_scope`・0となる。退避したディレクトリと既存の対象・Git状態も保持した。
- `checkstamp run --label issue-1-empty-state --input cmd --input internal --input scripts --input go.mod --input .github --input AGENTS.md --input docs/requirements.md --input docs/usage.md --input docs/architecture.md --input README.md --json-summary -- pwsh -NoProfile -File ./scripts/verify.ps1` が成功した。実行IDは `0e2871af1176282a850a7fa97eb2fe31`。採用直前の `checkstamp status` も `valid`、子の終了コード0、現在の変更件数0だった。この結果を記す文書は検証入力に含めていない。
- 整形、`go vet`、全Goテスト、Windowsビルド、ヘルプ・版表示、通常・worktreeの実行ファイルによる受入確認、Release判定テストが成功した。版表示は正本と同じ `workscope 0.6.1`。実行ファイルのSHA-256は `A909E551A4B0953617027B956C6406EB331CAEB3CD2E7FFA094B177F5813D871`。
- 読み取り専用の補助担当が診断の分岐・表示経路、保存先の保護、復旧手順と検査内容を独立確認し、重要な欠落は見つからなかった。実行検証と最終判断は主担当が行った。利用ガイドには空ではない保存先の別手順と、復旧後の記録から過去の開始点を再現できないことも記載した。
- 環境上の未確認事項：通常のsandbox実行は、コマンドの起動前に `helper_unknown_error: setup refresh had errors` で失敗した。上記の検証は承認経路で実行したものであり、同じ復旧をsandbox内で実行できることは未確認である。実際の所有権・アクセス権限・Git設定を変更して対処していない。

## Gitの一時信頼と診断分離の確認結果（2026-10-27）

- 基点は `b5ba91c200015277b182ce4bb517c7c0257d7333`。今回の製品コード・テスト・利用手順・受入スクリプトを加えた状態を確認した。引数の追加と診断コードの変更によりCLI版を `0.5.0` から `0.6.0` へ更新した。開始記録の形式と `schema_version: 1` は維持し、JSONの詳細は `--verbose` 時だけ省略可能な `issues[].details` に含める。
- `checkstamp run --label git-trust-diagnostics --input cmd --input internal --input scripts --input go.mod --input .github --input AGENTS.md --input docs/requirements.md --input docs/usage.md --input docs/architecture.md --input README.md --json-summary -- pwsh -NoProfile -File ./scripts/verify.ps1` が成功した。実行IDは `0fc34792633af4aee48267d7410242e6`。採用直前の `checkstamp status` も `valid`、子の終了コード0、現在の変更件数0を確認した。この結果を記す受入・開発計画文書は検証入力に含めていない。
- 整形、`go vet`、全Goテスト、Windowsビルド、ヘルプ・版表示、通常・worktreeの実行ファイルによる受入確認、Release判定テストが成功した。版表示は正本と同じ `workscope 0.6.0`。実行ファイルのSHA-256は `692488FAF4973CCC3E5B2F25C28AD4807888FDDB37527DD514F7CDE3461C4D4A`。
- 着手時のソースも記録失敗は2を返していた。報告時に1になった起動経路は未確認であり、原因を断定していない。今回、通常・worktreeの開始記録を読取可能なまま置換できない状態にして、実行ファイルの `begin --replace` が通常表示・JSONとも2を返し、既存記録・インデックス・Git設定が不変であることを確認した。Git自体が1で失敗する場合も、CLIの回帰テストでは2を返す。
- 所有者や権限は実際には変更せず、一時リポジトリと隔離したホームでGitの所有権拒否を再現した。親のGit設定を渡した直接実行は成功し、内部Gitは指定なしで拒否、`--trust-repository` 付きで復旧、再度指定を省略すると拒否した。通常のグローバル設定・別途指定した設定ファイル・リポジトリ設定・親の環境変数を変更していない。worktreeではそのルートだけを指定し、共通の管理領域を持つ別の作業ツリーの指定では拒否する。実際の共有先の所有者やUNCパスは未確認である。
- 読み取り専用の補助担当が一時信頼の伝播と範囲、設定の非保存、診断の分類・表示、終了コードを独立確認し、修正が必要な問題は見つからなかった。実行結果と最終差分の確認は主担当が行った。外部依存、Git設定、公開のための変更は追加していない。

## Git診断・進捗・個別ヘルプの確認結果（2026-10-27）

- 基点は `c4b4e39fcd7c882bf7cf47a3cb87555da7b7b51d`。今回の製品コード、テスト、利用手順、検証スクリプトを加えたソースを確認した。CLI版を機能追加により `0.4.0` から `0.5.0` へ更新し、保存・JSON形式は `schema_version: 1` と既存の終了コードを維持した。
- `checkstamp run --label cli-diagnostics-final --input cmd --input internal --input scripts --input go.mod --input .github --input AGENTS.md --input docs/requirements.md --input docs/usage.md --input docs/architecture.md --json-summary -- pwsh -NoProfile -File ./scripts/verify.ps1` が成功した。実行IDは `17059b9b37d66c2eb8040f890a540a9f`。同じ作業ディレクトリで `checkstamp status` が `valid`、子の終了コードが0であることを確認した。この結果を記す受入・開発計画文書は検証入力へ含めていない。
- 整形、静的検査、全Goテスト、Windowsビルド、個別ヘルプを含むヘルプ・版表示、通常・worktreeの受入確認、既存のRelease判定テストが成功した。実行ファイルの表示は正本と同じ `workscope 0.5.0`。SHA-256は `9EA6733DA194336FA5ABB2FEE0D333D1470BE40FEB6AFA014B4D60A37066FB76`。
- 所有者そのものは変更せず、一時リポジトリと隔離したホームでGitの所有権拒否を再現した。直接Gitには対象だけの `safe.directory` を環境設定で渡し、内部Gitでは除外される条件を確認した。内部Gitと同じく `GIT_*` を除いた子環境で通常のグローバル設定へ明示登録すると、`begin`・`check` が成功する。別の設定ファイルと親の環境は変更せず、利用者の実際のホーム・Git設定には書き込んでいない。元の指摘が発生した利用者環境そのものの原因は未確認である。
- テスト用Gitの待機中も進捗を表示でき、JSONが標準出力の1件であることを確認した。走査では追跡済み・未追跡の3件を取得回ごとに数え、無視対象と状態保存先を件数へ含めない。ヘルプはGit未導入の一時環境でも0で終了し、開始記録を作らない。
- 読み取り専用の補助担当が独立確認し、親の `GIT_CONFIG_GLOBAL` が残ったままでは案内した登録先と内部Gitの参照先がずれる点を指摘した。主担当が子環境を使う案内と復旧テストへ修正し、最終ソースへ必須検証を再実行した。修正後の検証と最終判断は主担当による。

## タスク別記録の確認結果（2026-10-26）

- 基点は `3c47a99`。タスク別記録の製品コード、テスト、受入スクリプトと文書を加えたソースを検証した。CLI版は機能追加により `0.3.1` から `0.4.0` へ更新し、保存・JSON形式は `schema_version: 1` を維持した。
- `checkstamp run --label task-records --input go.mod --input cmd --input internal --input scripts --input .github --json -- pwsh -NoProfile -File ./scripts/verify.ps1` が成功した。実行IDは `efb3a005b5436b4a1bdea6aa804805cc`。同じ作業ディレクトリで `checkstamp status` が `valid`、子プロセスの終了コードが0であることを確認した。記録は除外済みの `.checkstamp/` に置き、コミットしない。
- 整形、静的検査、全Goテスト、Windowsビルド、ヘルプ・版表示、通常・worktreeの実行ファイルでの受入確認、既存のRelease判定テストが成功した。実行ファイルの版表示は `workscope 0.4.0` で正本と一致した。SHA-256は `8A5A5AB65741683338CB27E77E0E58939028D067390A145EDFC2E2F43DEF8908`。
- 異なる開始時点と許容範囲を持つ `日本語 作業A` と `日本語 作業a` を作り、従来の記録と併存させた。それぞれの記録ID・変更件数・範囲判定、未記録名の拒否と、選択した記録だけの取り直しを実行ファイルで確認した。対象ファイル、Git状態、選択しなかった記録の保持も確認した。
- 自動テストでタスク記録の初回作成と後からの従来記録の追加、名前とファイル名の不一致、破損・リンクの拒否、後から作られた同名記録・空ディレクトリとの競合、Windowsの置換失敗時の記録保持を確認した。状態記録のリンク拒否テストは `go test -mod=readonly -count=1 -v ./internal/baseline -run '^TestTaskRecordsProtectMismatchedAndUnreadableState/symlink$'` でも実行し、スキップなしの成功を確認した。
- 読み取り専用の補助担当が記録保護・旧形式の読み取り・引数処理を独立点検し、後から作られた空ディレクトリの所有確認不足を指摘した。主担当が修正と再現テストを加え、最終ソースを必須検証で確認した。修正後の実行検証と最終判断は主担当による。

## 確認対象と結果（2026-10-22）

- 基点はM2完了コミット `ef8ad9242249d97c3aacb4b5bd22a7b67b2c48a1`。M3で追加したテスト・開発用スクリプト・文書を加えたソースを検証対象とする。製品のGoソースと保存形式は変更していない。
- CLI配布単位 `dist/workscope.exe` の版は `0.3.0` から据え置く。製品の動作・表示・配布内容を変更せず、受入確認と開発文書だけを追加したためである。保存・JSON形式は `schema_version: 1` を維持する。
- 確認環境はWindows 11 Home（ビルド26300）、`windows/amd64`、Go 1.27.3、PowerShell 7.6.7、Git 2.56.0.windows.2。
- 最終差分への `./scripts/verify.ps1` が成功した。整形、`go vet`、全Goテスト、Windowsビルド、ヘルプ・版表示、通常・worktreeでの実行ファイルの受入確認を通過した。版表示は `workscope 0.3.0` で正本と一致した。受入対象の実行ファイルのSHA-256は `73D55017A6955FABF88888A5EC9A2DBE35E84B57CA282CF2CC52D45B308A762B`。
- リンク3件とWindows固有テスト8件を `go test -mod=readonly -count=1 -v ./internal/baseline -run 'Test(BeginDoesNotFollowLinks|CheckLinkTargetChangesWithoutFollowingContents|CheckReportsNewParentLinkAlongsideUnreadableDescendant|Windows.*)'` で別途実行し、全11件が成功、スキップは0件だった。実際のリンク・ジャンクション、読取不能、置換失敗と以前の記録の保持を確認した。
- 読み取り専用の補助担当がM2実装と既存テストを独立点検し、worktreeでの非破壊性と改行名の比較・JSON経路の確認不足を指摘した。主担当が追加し、実行結果を確認した。追加後のテスト・スクリプト・対応表の静的確認では、重要な指摘はなかった。検査の実行と最終変更の確認は主担当による。

## 確認範囲と制限

Windowsで作成できない改行・タブ入りのファイル名を、Windowsの実ファイルで確認したとは扱わない。これらはNUL区切りのGit出力を模したデータから比較・JSON出力までを検証する。リンクやジャンクションの作成権限がない環境では該当Goテストがスキップされるため、`go test -v` の結果で実行できたかを区別する。

取得後に変わった状態、途中で変わって元に戻った操作、変更者の特定は保証しない。サブモジュールの内容とジャンクションは判定対象外であり、存在する場合は完全な成功としない。公開・署名・インストーラー・配備はM3の対象に含めない。
