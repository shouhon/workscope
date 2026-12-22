# workscope

作業開始時からの変化を照合し、指定した範囲を外れた変更を見つける、Windows向けのコマンドラインツールです。

AIに修正を任せるときなどに、開始前からある未コミット変更と、作業中に加わった変更を区別できます。

## 利用場面と得られる結果

たとえば、AIに `src` の修正を任せる前に開始状態を記録します。作業後に照合すると、以前から変更していた `config.toml` が作業中に再編集された場合も、範囲外の変更として表示されます。

```mermaid
---
config:
  flowchart:
    wrappingWidth: 320
---
flowchart TD
    situation["AIに src だけの修正を任せたい<br/>config.toml には作業前から変更がある"] --> action["作業前に workscope begin --allow src<br/>作業後に workscope check"]
    action --> result["config.toml の再編集を検出<br/>範囲外の変更として報告（終了コード 1）"]
```

[導入](#インストール) · [使い方](#使い方) · [利用ガイド](docs/usage.md) · [Releases](https://github.com/shouhon/workscope/releases) · [MITライセンス](LICENSE)

## Gitだけでは補えないこと

`git status` や `git diff` は **HEADやインデックスとの差分** を見る仕組みであり、「今回の作業開始時点からの変化か」「変更してよい範囲に収まっているか」までは判定しません。workscope は Git の状態取得を土台に、次の点を補います。

| 確認したいこと | Git単体での限界 | workscope が補うこと |
| --- | --- | --- |
| 開始前からある未コミット変更と、作業中の再編集の区別 | どちらも「変更済み（`M`）」として見え、作業中にさらに書き換わっても区別できない。一時コミットや `git stash` で区切ると履歴や作業状態を動かすことになる。 | 開始時の各ファイルの SHA-256 と Git・インデックスの状態だけを記録し、作業ファイル・インデックス・HEAD を変えずに「開始後の変化だけ」を検出する。 |
| 許可したパス以外に手が入っていないかの判定 | 変更一覧は出せるが、今回の依頼で許可した範囲（これから作るパスを含む）との照合や、追加依頼で広げた範囲の履歴管理までは行わない。 | `--allow` で許容範囲を固定し、範囲外の作業ファイル変更・ステージ変更を終了コード `1` と JSON で機械判定できる。追加依頼時は `--extend --reason` で最初の開始状態を保ったまま拡張履歴を残す。 |
| 照合できない状態の検出 | スクリプトで `git status` を読むだけでは、HEAD 移動・読取失敗・サブモジュール・開始後の `.gitignore` 変更による抜けを「変更なし」と見落としやすい。 | 完全な照合ができない条件を判定不能（終了コード `2`、`coverage.complete: false`）として明示し、安全側で止める。確認済みの範囲外変更も併記する。 |
| Windows特有の改名や安全な境界の維持 | Windows では大小文字だけの改名を見落としやすい。所有権エラーの回避で `safe.directory` を恒久変更すると信頼範囲が広がる。 | ディスク上の実名で大小文字だけの改名を検出し、リンク先や `.git/` を走査しない。所有権確認も `--trust-repository` でその実行1回・1ルートだけに限定する。 |

一方で、コミット・履歴管理・自動復元・変更者の特定は workscope の役割ではなく、Git や利用者の確認に委ねます。

## 主な機能

- ファイル・ディレクトリ・これから作るパスを、作業で変更してよい範囲として指定。
- 開始前の変更を保持したまま、開始後の追加・再編集・削除・種類変更を検出。
- ステージした内容の変化も、作業ファイルとは別に照合。
- タスク名ごとに開始記録を保持し、一覧から名前を選んで照合。
- 追加依頼では、最初の開始状態を保って許容パスを追加し、理由と追加時点の変更を記録。
- 日本語表示とJSON出力、終了コードによる自動処理に対応。
- 通常のGitリポジトリと追加の作業ツリー（worktree）で利用可能。
- 所有権確認で拒否された場合に、恒久設定を変えず、指定したGitルート1件だけを一時的に信頼して実行。

ファイル本文は保存せず、SHA-256とGitの状態を記録します。照合時は対象ファイル・Git設定・開始記録を変更しません。

## 動作環境

- Windows 11（配布する実行ファイルはx64／amd64用）
- Git for Windows（`git` コマンドが利用できること）

配布済みの実行ファイルを使う場合、Goは不要です。

## インストール

ソースコードは[GitHub](https://github.com/shouhon/workscope)、実行ファイルは[GitHub Releases](https://github.com/shouhon/workscope/releases)で配布します。

### Scoopを使う

[Scoop](https://scoop.sh/)を導入済みのPowerShellで実行します。必要なGitもScoop経由で導入されます。

```powershell
scoop install https://github.com/shouhon/workscope/releases/latest/download/workscope.json
workscope --version
```

Scoop定義のURLを直接指定する方法です。更新・アンインストールは次のとおりです。

```powershell
scoop update workscope
scoop uninstall workscope
```

### ZIPを使う

1. [Releases](https://github.com/shouhon/workscope/releases)から `workscope_<版番号>_windows_amd64.zip` と `checksums.txt` をダウンロードします。
2. `Get-FileHash -Algorithm SHA256 <ZIPのパス>` の値が `checksums.txt` と一致することを確認し、ZIPを展開します。
3. `workscope.exe` を任意のフォルダーへ置き、そのフォルダーを `PATH` へ追加するか、実行ファイルの絶対パスで呼び出します。

更新時は新しいZIPを同じ手順で確認して配置します。ZIPにはMITライセンスを同梱します。

## 使い方

対象のGitリポジトリ内で、作業前に開始記録を作ります。`--allow` は常にGitルートからの相対パスです。

```powershell
workscope begin --allow src --allow AGENTS.md
if ($LASTEXITCODE -ne 0) { throw '開始記録を作成できませんでした。' }

# ここで対象プロジェクトを編集する
workscope check
$LASTEXITCODE
```

開始前から `config.toml` に変更があっても、その後に再編集しなければ範囲外の変更には含めません。開始後に再編集すると検出します。`src` を許容しても、`src2` は範囲外です。

開始記録は `<Gitルート>/.workscope/baseline.json` に保存します。対象プロジェクトの `.gitignore` へ `/.workscope/` を追加してください。workscopeが自動で追記することはありません。

既存の `.workscope` が通常の空ディレクトリなら、追加指定や退避なしで `begin` を実行できます。隠し項目、別用途の内容、リンク・ジャンクション、読取失敗、保存先の差し替えや競合がある場合は停止します。`check` と `list` は空の保存先を初期化しません。

JSONで結果を受け取る場合や、開始記録を明示的に取り直す場合は次を使います。

```powershell
workscope check --json
workscope begin --replace --allow src --allow AGENTS.md
```

作業途中の追加依頼で変更対象を増やす場合は、最初の開始状態を保って追加できます。理由は必須です。追加時点ですでに変更されている対象は履歴に残り、`check` でも確認できます。

```powershell
workscope begin --extend --allow README.md --reason '追加依頼で利用手順も更新'
if ($LASTEXITCODE -ne 0) { throw '許容範囲を追加できませんでした。' }
workscope check
```

タスク名を使う場合は同じ `--task <名前>` を付けます。`--replace` と併用できません。詳しくは[許容パスの追加](docs/usage.md#開始状態を保持して許容パスを追加する)を参照してください。

複数の作業の開始記録を残す場合は、`begin` と `check` に同じタスク名を指定します。別の名前で開始しても、他の記録は保持します。

```powershell
workscope begin --task '機能追加' --allow src
workscope begin --task '文書修正' --allow docs
workscope check --task '機能追加'
workscope check --task '文書修正'
workscope list
```

`--task` を省略すると従来の `baseline.json` を扱います。`--replace --task '機能追加'` はそのタスクの記録だけを取り直します。詳しい保存先と名前の規則は[利用ガイド](docs/usage.md#タスク名ごとに開始記録を保持する)を参照してください。

`workscope list --json` はタスク名・記録ID・作成日時・許容範囲の件数を返します。一覧は照合結果ではないため、選んだ記録の `check` で現在の変更を確認してください。`begin`・`check` に `--no-progress` を付けると、診断を残して進捗だけを省略できます。

| 終了コード | 意味 |
| --- | --- |
| `0` | 記録・一覧取得成功、または照合完了・範囲外の変更なし |
| `1` | 範囲外の変更あり |
| `2` | 記録・読み取り・照合ができず判定不能 |
| `64` | 引数の誤り |

範囲外の変更と判定不能が同時にある場合は `2` で終了し、両方を報告します。

### AIエージェントが制限付き環境で使うとき

`list` と `check` は読み取り専用です。Windowsでは `.workscope` と開始記録の拡張属性を読む権限がなくても、一覧・通常属性・記録の内容を読めれば記録を確認できます。`begin` には保存先への書き込み権限も必要です。編集前に `begin` が成功したことを確認してください。

終了コードが `2` なら、権限を広げて再実行する前に、最初のJSON出力の `issues[]` を確認します。開始記録の入出力に失敗した場合は、`--verbose` を付けなくても `operation`（操作）、`cause`（原因区分）、取得できた場合は `os_error`（OSエラー番号）が分かります。

| 操作と原因の例 | 次の対応 |
| --- | --- |
| `open_state` / `access_denied` | 保存先の参照・列挙が許可されているか確認します。`state_unreadable` で一覧が空でも、記録がないとは判断できません。 |
| `open_record` / `sharing_violation` | 他の処理が記録を使用中です。その処理が終わるまで待ち、ロックや記録は削除しません。 |
| `create_lock` / `access_denied` | `begin` が保存用のロックを作れません。保存が許可されているか確認し、記録できるまで編集を始めません。 |

必要な操作が許可されていない場合は、自動昇格や同じ条件での再試行を繰り返さず、判定不能として停止します。既存の記録は保持し、診断のために `begin --replace` を使わないでください。[開始記録を開けないとき](docs/usage.md#開始記録を開けないとき)に詳しい手順があります。

### Gitの所有権確認で拒否されたとき

所有者と内容を確認してから `begin`・`check` に `--trust-repository 'D:\作業\対象プロジェクト'` を付けます。指定はその実行だけに適用されます。JSONでは原因を `issues[].code` で区別でき、`--json` または `--json-summary` に `--verbose` を付けると `issues[].details` で詳細を確認できます。[復旧と診断の手順](docs/usage.md#gitを参照できない場合)を参照してください。

制限付き実行環境で実体確認が拒否される場合は、診断と `workscope --help` に、編集前の記録方法と停止条件を表示します。実行ファイルだけでも手順を確認できます。[利用ガイド](docs/usage.md#制限付き実行環境で実体確認が拒否される場合)にも同じ手順を記載しています。

リンク先の内容は走査しません。サブモジュール、HEADの変更、読めない対象などがある場合は完全な照合と扱いません。変更者の特定や、途中で変更して元へ戻した操作の検出は保証しません。詳しくは[利用ガイド](docs/usage.md)を参照してください。

## ソースからビルド

[go.mod](go.mod)の指定を満たすGoと、PowerShell 7以降が必要です。標準ライブラリだけを使い、外部Goモジュールはありません。

```powershell
git clone https://github.com/shouhon/workscope.git
Set-Location workscope
./scripts/build.ps1
./dist/workscope.exe --version
./dist/workscope.exe --help
```

別のプロジェクトでは、生成した実行ファイルの絶対パスで呼び出すか、`PATH` の通ったフォルダーへ配置してください。

## 開発・貢献

変更後はプロジェクトのルートで必須検証を実行します。整形、静的検査、テスト、Windowsビルド、実行ファイルの受入確認を行います。

```powershell
./scripts/verify.ps1
```

開始記録の再確認、HEADの変更、許容範囲、作業ファイルとインデックスの差分など、照合の判定を変更したときは、ミューテーションテストも実行します。現在は、誤った判定や差分の見落としにつながる6件を対象にしています。

```powershell
./scripts/test-mutation.ps1
```

通常の実装で対象テストが通ることを確かめた後、一時ファイルをGoの `-overlay` で差し替えて、1件ずつ意図的な誤りを入れます。すべての誤りを対象テストで検出できれば成功です。変異版でテストが通った場合は、利用者に見える誤判定や差分を確かめるテストを見直します。変更箇所が見つからない場合は、現在の仕様と実装に合わせて変異と対象テストを見直します。

不具合報告・改善提案は[Issues](https://github.com/shouhon/workscope/issues)へお願いします。コードを変更する際は[作業指示](AGENTS.md)を確認してください。版番号の正本は `internal/version/version.go` です。

## ドキュメント

- [利用ガイド](docs/usage.md)：許容範囲、記録の取り直し、JSON、PowerShellでの詳しい実行例
- [配布手順](docs/distribution.md)：GitHub Releases用ZIP・Scoop定義の作成と公開後の確認
- [要件定義書](docs/requirements.md)：出力・保存形式と受入条件
- [構成と処理の境界](docs/architecture.md)：パッケージの責務と読み書きの範囲
- [開発計画](docs/development-plan.md)・[受入確認](docs/acceptance.md)：実装工程と検証結果

## ライセンス

[MIT License](LICENSE)
