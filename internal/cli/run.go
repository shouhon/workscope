// Package cli は引数、表示、終了コードを扱う。
package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"workscope/internal/baseline"
	"workscope/internal/version"
)

const help = `workscope - 作業開始後の変更が許容範囲内か照合するCLI

使い方:
  workscope --help / -h    この説明を表示する
  workscope --version      版番号を表示する
  workscope begin --help / -h    開始記録の使い方を表示する
  workscope check --help / -h    照合の使い方を表示する
  workscope list [--current-head] [--limit <件数>] [--json] [--trust-repository <Gitルートの絶対パス>] [--verbose]
  workscope begin [--allow <対象> ...] [--allow-from <既存タスク名> | --allow-from-default] [--task <名前>] [--json | --json-summary]
  workscope begin --replace [--allow <対象> ...] [--allow-from <既存タスク名> | --allow-from-default] [--task <名前>] [--json | --json-summary]
  workscope begin --extend --allow <追加対象> --reason <理由> [--task <名前>] [--json | --json-summary]
  workscope check [--json | --json-summary] [--task <名前>] [--include-ignored <ファイル> ...]
  begin / check の共通指定: [--trust-repository <Gitルートの絶対パス>] [--verbose] [--no-progress]

記録する照合範囲:
  Gitルートを基準に、追跡中のファイルと無視されていない未追跡ファイルを扱う。
  --allow はルートからの相対パスで指定する。ワイルドカード（*・?）は扱わない。
  角括弧 [] を含むパスはそのまま指定でき、パターン展開は行わない。
  無視された未追跡ファイル、Gitの管理領域、.workscope/ は対象外とする。
  サブモジュールは判定対象外とし、存在するときは完全な照合と扱わない。

開始記録の保存先: <Gitルート>/.workscope/baseline.json
  --task を指定すると .workscope/task-<タスク名のSHA-256>.json に別々に保存する。
  begin と check で同じタスク名を指定する。省略時は従来の開始記録だけを扱う。
  日本語・空白を使える。大小文字は区別し、前後の空白・パス区切り・制御文字は拒否する。
Gitの設定や .gitignore は自動変更しない。
状態をGitから除外するには、利用者が .gitignore に /.workscope/ を追加する。

既存記録の開始状態は --replace なしで取り直さない。指定したタスクの記録だけを扱う。
begin --extend は開始状態を保って許容パスを追加する。--reason が必須で、--replace と併用不可。
追加した日時・理由・パスと、追加時にすでに変更のあったパスを履歴に残し、checkでも示す。
通常の空の .workscope は begin でそのまま利用できる。追加の指定や退避は不要。
別用途の .workscope は使用しない。
リンクは参照先の文字列だけを記録し、リンク配下は --allow に指定できない。
これから作るパスも指定できる。パスは現在地ではなくGitルートを基準にする。
check は開始前の変更と開始後の内容・種類・インデックスの変化を分けて表示する。
check は開始記録を更新しない。ディレクトリと未作成の許容パスは配下を含む。
check --include-ignored <ファイル> は、開始後に無視対象となった記録済みファイルを明示して再照合する。
複数件は繰り返し指定し、ディレクトリ全体や未記録の無視対象は探索しない。詳しくは check --help。
list は保存済みの開始記録を一覧する。--current-head で現在HEADに一致する記録へ絞り、--limit で件数を制限できる。現在の変更の照合は check で行う。
終了コード: 0=記録成功・範囲外の変更なし、1=範囲外の変更あり、2=判定不能、64=引数の誤り。
begin は記録成功で0、記録不能で2、引数の誤りで64を返す。1はcheckの範囲外検出だけに使う。
Gitの失敗やHEAD変更・参照失敗時は原因と次の対処を表示する。--verbose で詳細を表示する。
--json / --json-summary と --verbose の併用では issues[].details に詳細を含める。通常はこの項目を省略する。
--json-summary は変更の明細を省き、判定・照合範囲・件数・問題をJSONで返す。
完全に照合できない総件数はnull、確認できた変更件数は observed_counts に下限として示す。
--json と --json-summary は併用できない。
--trust-repository は確認して信頼したGitルート1件だけに、この実行中の信頼設定を渡す。
絶対パスを指定し、begin と check のそれぞれで指定する。恒久的なGit設定は変更しない。
長い処理では段階・確認済みファイル数・経過時間を約1秒ごとに標準エラーへ表示する。
--no-progress は begin / check の進捗だけを省略し、診断と判定を維持する。
範囲外の変更と判定不能が同時にある場合は、両方を表示して2を返す。
` + powershellExitHelp + trustRepositoryHelp

const beginHelp = `workscope begin - 作業開始時の状態と許容範囲を記録する

使い方:
  workscope begin [--allow <対象> ...] [--allow-from <既存タスク名> | --allow-from-default] [--task <名前>] [--replace] [--json | --json-summary]
                  [--trust-repository <Gitルートの絶対パス>] [--verbose] [--no-progress]
  workscope begin --extend --allow <追加対象> --reason <理由> [--task <名前>] [--json | --json-summary]
  workscope begin --help / -h

引数:
  --allow <対象>  必須。Gitルートからの相対パス。複数指定できる。
                   ファイル・ディレクトリ・これから作るパスを指定する。
                   --allow-from または --allow-from-default を指定する場合は省略できる。
  --allow-from <既存タスク名>  任意。指定した既存タスクの開始記録から許容パス一覧だけを引き継ぐ。
                   --allow と併用して対象を追加できる。--allow-from-default・--extend とは併用不可。
  --allow-from-default  任意。既定の開始記録（--task 省略）から許容パス一覧だけを引き継ぐ。
                   --allow と併用して対象を追加できる。--allow-from・--extend とは併用不可。
  --task <名前>   任意。タスク別の開始記録を使う。checkでも同じ名前を指定する。
  --replace       選んだ開始記録を明示的に取り直す。他の記録は変更しない。
  --extend        開始状態を保ち、選んだ記録の許容パスだけを追加する。--replace と併用不可。
  --reason <理由> --extend のとき必須。前後の空白・制御文字のない追加理由を履歴へ残す。
  --json          結果を標準出力へJSONオブジェクト1件で返す。
  --json-summary  変更の明細を省き、判定・件数・問題をJSONで返す。--json と併用不可。
  --trust-repository <絶対パス>  信頼するGitルート1件を、この実行だけGitへ渡す。
                   所有者と内容を事前に確認する。恒久設定や開始記録には保存しない。
  --verbose       診断の詳細を表示する。--json・--json-summary では issues[].details に含める。
  --no-progress   定期的な進捗と終了時の進捗だけを省略する。診断は維持する。

使用例:
  workscope begin --allow src --allow AGENTS.md
  workscope begin --task '文書修正' --allow docs --json
  workscope begin --task '文書修正2' --allow-from '文書修正' --allow README.md
  workscope begin --task '後続作業' --allow-from-default --json-summary
  workscope begin --task '機能追加' --allow src --json-summary
  workscope begin --task '文書修正' --replace --allow docs
  workscope begin --task '文書修正' --extend --allow README.md --reason '追加依頼で説明を更新'
  workscope begin --allow src --trust-repository 'D:\作業\対象プロジェクト'

既存記録の開始状態は --replace なしでは取り直さない。
--allow-from / --allow-from-default は参照元の許容パス定義だけを引き継ぎ、開始時点・HEAD・
ファイルハッシュ・インデックス・--extend の履歴は流用せず、現在の作業ツリーとHEADで新規記録を作る。
参照元記録が存在しない・破損・読取不能の場合は終了コード2で停止し、別記録や空範囲へはフォールバックしない。
--extend は記録ID・開始日時・HEAD・ファイル・インデックス・開始前の変更を保持する。
追加履歴は check と両JSONでも確認できる。追加前の編集は開始前の変更へ移さない。
追加時点ですでに変更のあるパスも履歴に残す。追加前にその範囲の変更が許されていた証拠にはならない。
HEAD変更、破損、読取不能、保存失敗・競合では追加せず、元の記録を保持する。
HEAD変更時は --verbose で開始時と照合時の完全なコミットIDを確認できる。
通常の空の .workscope はそのまま利用する。追加の指定や退避は不要。
隠し項目を含む別用途の内容、リンク、読取不能、保存中の競合があれば停止する。
開始点は今回の begin の時点であり、以前の編集を後付けで検証する記録は作れない。
パスは現在地でなくGitルート基準。ワイルドカード（*・?）、ルート外、管理領域は指定できない。
角括弧 [] を含むパスはそのまま指定でき、パターン展開は行わない。
Git管理領域、.workscope/、無視された未追跡ファイル、リンク先の内容は走査しない。
開始記録をGitから除外するには、.gitignore に /.workscope/ を追加する。
配布物の収録範囲は配布ツールの設定で決まる。Gitルートの拡張機能を .vscodeignore 方式で
VSIXにする場合は、.vscodeignore に .workscope/** を追加し、vsce ls で除外を確認する。
除外設定は自動変更しない。記録を残したまま workscope check を実行できる。
長い処理の進捗は標準エラーへ表示し、JSONには混ぜない。
要約の未確認の総件数はnullとし、確認できた変更件数は observed_counts に下限として示す。
終了コード: 0=記録成功、2=記録不能、64=引数の誤り。
` + powershellExitHelp + trustRepositoryHelp

const checkHelp = `workscope check - 開始記録と現在の状態を照合する

使い方:
  workscope check [--task <名前>] [--json | --json-summary] [--trust-repository <Gitルートの絶対パス>] [--verbose] [--no-progress]
                  [--include-ignored <ファイル> ...]
  workscope check --help / -h

引数:
  必須の引数はない。事前に begin --allow <対象> で開始記録を作る。
  --task <名前>  beginと同じ名前の記録を選ぶ。省略時は従来の記録を使う。
  --json         結果を標準出力へJSONオブジェクト1件で返す。
  --json-summary  変更の明細を省き、判定・件数・問題をJSONで返す。--json と併用不可。
  --trust-repository <絶対パス>  信頼するGitルート1件を、この実行だけGitへ渡す。
                  begin の指定は保存されないため、check でも指定する。
  --verbose      診断の詳細を表示する。--json・--json-summary では issues[].details に含める。
  --no-progress  定期的な進捗と終了時の進捗だけを省略する。診断は維持する。
  --include-ignored <ファイル>  開始後に無視対象となった記録済みファイルも、この実行だけ照合する。
                  Gitルート相対パスを1件ずつ指定する。繰り返し指定・=形式も使える。

使用例:
  workscope check
  workscope check --task '文書修正' --json
  workscope check --task '機能追加' --json-summary
  workscope check --trust-repository 'D:\作業\対象プロジェクト' --verbose
  workscope check --task '除外設定' --include-ignored '.playwright-mcp/example.log' --json-summary --no-progress

開始前からある変更と開始後の変化、インデックスの変化を分けて表示する。
後から許容パスを追加した記録では、当初の許容範囲と追加履歴も示す。
開始記録・対象ファイル・Git設定を更新しない。--allow と --replace は指定できない。
無視対象へ変わった記録済みファイルは、既定では coverage_changed・判定不能にする。
--include-ignored は選択した記録にハッシュがあるファイル・リンクだけを再照合する。
ディレクトリ全体・未記録の対象・ワイルドカード（*・?）・ルート外・管理領域は指定できない。
角括弧 [] を含むパスはそのまま指定でき、パターン展開は行わない。
無視された配下は探索せず、リンク先の内容も読まない。リンクは参照先の文字列だけを照合する。
内容・種類・削除の差分と許容外の変更を報告し、読取不能や親リンクは判定不能のままにする。
開始記録のID・日時・ハッシュ・許容範囲は保持する。begin --replace で取り直す必要はない。
両JSONの coverage.ignored_baseline_paths に明示したパスを返す。指定は次のcheckには引き継がない。
長い処理の進捗は標準エラーへ表示し、JSONには混ぜない。
要約の未確認の総件数はnullとし、確認できた変更件数は observed_counts に下限として示す。
終了コード: 0=範囲外の変更なし、1=範囲外の変更あり、2=判定不能、64=引数の誤り。

コミット前の最終照合とHEAD変更時の対処:
  完全な照合には開始時と同じHEADが必要。通常はコミット前に最終の check を行う。
  head_changed は unknown・coverage.complete=false・終了コード2。この実行では完全照合できていない。
  --verbose を付けると開始時と照合時の完全なコミットIDを確認できる（初回コミット前や未取得は区別）。
  開始記録を保持し、以前の照合結果を現在の状態の成功結果として扱わない。
  変更後のコミットと対象差分を別途確認し、今回の完全照合が未確認であることを残す。
  編集後の begin --replace で、今回の変更を検証済みにしない。
  新しい作業の begin は、その作業の編集前に行う。元の作業の検証とは分ける。
` + powershellExitHelp + trustRepositoryHelp

// Run はCLIを実行し、プロセスに返す終了コードを返す。
func Run(args []string, stdout, stderr io.Writer) int {
	return run(os.Getwd, args, stdout, stderr)
}

// 作業場所は引数検査を通過した時点で取得する。ヘルプと版表示は取得不要。
func run(getwd func() (string, error), args []string, stdout, stderr io.Writer) (code int) {
	defer func() {
		if code == 2 {
			fmt.Fprint(stderr, unknownExitDiagnostic)
		}
	}()

	if len(args) == 1 {
		switch args[0] {
		case "--help", "-h":
			return writeOutput(stdout, stderr, help)
		case "--version":
			return writeOutput(stdout, stderr, "workscope "+version.Current+"\n")
		}
	}
	if len(args) > 0 && args[0] == "begin" {
		return runBegin(getwd, args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "check" {
		return runCheck(getwd, args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "list" {
		return runList(getwd, args[1:], stdout, stderr)
	}

	fmt.Fprintln(stderr, "引数が正しくないか、まだ対応していない機能です。workscope --help を確認してください。")
	return 64
}

func runCheck(getwd func() (string, error), args []string, stdout, stderr io.Writer) int {
	result := baseline.NewResult()
	result.Command = "check"
	jsonOutput, jsonSummary := false, false
	for _, arg := range args {
		if arg == "--json" {
			jsonOutput = true
		}
		if arg == "--json-summary" {
			jsonSummary = true
		}
	}
	task, taskSet := "", false
	trust, trustSet, verbose, noProgress := "", false, false, false
	includeIgnored := []string{}
	var argumentError string
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "--help", arg == "-h":
			return writeOutput(stdout, stderr, checkHelp)
		case arg == "--json", arg == "--json-summary":
		case arg == "--verbose":
			verbose = true
		case arg == "--no-progress":
			noProgress = true
		case arg == "--include-ignored", strings.HasPrefix(arg, "--include-ignored="):
			name := strings.TrimPrefix(arg, "--include-ignored=")
			if arg == "--include-ignored" {
				if i+1 == len(args) || strings.HasPrefix(args[i+1], "--") {
					argumentError = "--include-ignored のファイルがありません。"
					break
				}
				i++
				name = args[i]
			}
			if name == "" {
				argumentError = "--include-ignored のファイルがありません。"
				break
			}
			includeIgnored = append(includeIgnored, name)
		case arg == "--trust-repository", strings.HasPrefix(arg, "--trust-repository="):
			if trustSet {
				argumentError = "--trust-repository は1つだけ指定してください。"
				break
			}
			trustSet = true
			if arg == "--trust-repository" {
				if i+1 == len(args) || strings.HasPrefix(args[i+1], "--") {
					argumentError = "--trust-repository の絶対パスがありません。"
					break
				}
				i++
				trust = args[i]
			} else {
				trust = strings.TrimPrefix(arg, "--trust-repository=")
			}
			if trust == "" {
				argumentError = "--trust-repository の絶対パスがありません。"
			}
		case arg == "--task", strings.HasPrefix(arg, "--task="):
			if taskSet {
				argumentError = "--task は1つだけ指定してください。"
				break
			}
			taskSet = true
			if arg == "--task" {
				if i+1 == len(args) || strings.HasPrefix(args[i+1], "--") {
					argumentError = "--task の名前がありません。"
					break
				}
				i++
				task = args[i]
			} else {
				task = strings.TrimPrefix(arg, "--task=")
			}
			if task == "" {
				argumentError = "--task の名前がありません。"
			}
		case !strings.HasPrefix(arg, "-"):
			argumentError = "check は位置引数を受け付けません。名前付きの開始記録は --task <名前> で選択してください。詳しくは workscope check --help を確認してください。"
		default:
			argumentError = "check の引数が正しくありません。workscope check --help を確認してください。"
		}
		if argumentError != "" {
			break
		}
	}
	if argumentError == "" && jsonOutput && jsonSummary {
		argumentError = "--json と --json-summary は併用できません。"
	}
	result.Task = task
	code := 2
	if argumentError != "" {
		code = 64
		result.Status = "invalid_arguments"
		result.Issues = append(result.Issues, baseline.Issue{Code: "invalid_arguments", Message: argumentError})
	} else if dir, err := getwd(); err != nil {
		result.Issues = append(result.Issues, baseline.Issue{Code: "cwd_unavailable", Message: "現在の作業ディレクトリを確認できません。"})
	} else {
		result, code = withProgress(stderr, noProgress, func(observer baseline.Observer) (baseline.Result, int) {
			return baseline.CheckWithOptions(dir, task, baseline.Options{TrustRepository: trust, IncludeIgnored: includeIgnored}, observer)
		})
	}
	if code == 2 || code == 64 {
		result.Coverage.Complete = false
	}
	selectDiagnostics(&result, verbose)
	if jsonOutput || jsonSummary {
		var output any = result
		if jsonSummary {
			output = summarize(result)
		}
		if err := json.NewEncoder(stdout).Encode(output); err != nil {
			fmt.Fprintln(stderr, "標準出力への書き込みに失敗しました。")
			return 2
		}
		return code
	}
	if code == 64 {
		for _, issue := range result.Issues {
			fmt.Fprintln(stderr, issue.Message)
			if issue.Details != "" {
				fmt.Fprintln(stderr, "詳細:\n"+issue.Details)
			}
		}
		return code
	}
	var text strings.Builder
	if result.Task != "" {
		fmt.Fprintf(&text, "タスク: %q\n", result.Task)
	}
	switch result.Status {
	case "within_scope":
		text.WriteString("照合が完了しました。範囲外の変更はありません。\n")
	case "out_of_scope":
		text.WriteString("範囲外の変更があります。\n")
	default:
		text.WriteString("判定不能の対象があります。完全な照合はできません。\n")
	}
	writeScopeHistory(&text, result)
	fmt.Fprintf(&text, "開始前からあった変更: %d件\n", len(result.PreexistingChanges))
	for _, change := range result.PreexistingChanges {
		fmt.Fprintf(&text, "  %q (Git状態: %s)\n", change.Path, change.Status)
	}
	fmt.Fprintf(&text, "開始後の変更: %d件\n", len(result.ChangesSinceBegin))
	labels := map[string]string{"added": "追加", "modified": "変更", "deleted": "削除", "type_changed": "種類変更"}
	scope := func(within bool) string {
		if within {
			return "範囲内"
		}
		return "範囲外"
	}
	for _, change := range result.ChangesSinceBegin {
		fmt.Fprintf(&text, "  %s: %q (%s)\n", labels[change.Kind], change.Path, scope(change.WithinScope))
	}
	fmt.Fprintf(&text, "インデックスの変化: %d件\n", len(result.IndexChanges))
	for _, change := range result.IndexChanges {
		fmt.Fprintf(&text, "  %s: %q (%s)\n", labels[change.Kind], change.Path, scope(change.WithinScope))
	}
	fmt.Fprintf(&text, "範囲外の変更: %d件（作業ファイルとインデックスを別々に集計）\n", len(result.OutOfScopeChanges))
	fmt.Fprintf(&text, "判定不能の理由: %d件\n", len(result.Issues))
	for _, issue := range result.Issues {
		fmt.Fprintf(&text, "  %s", issue.Message)
		if issue.Path != "" {
			fmt.Fprintf(&text, " (%q)", issue.Path)
		}
		text.WriteByte('\n')
		if issue.Details != "" {
			fmt.Fprintf(&text, "  詳細:\n  %s\n", issue.Details)
		}
	}
	text.WriteString("照合対象: 追跡中・無視されていない未追跡ファイル、リンク自体、インデックス。\n")
	if len(result.Coverage.IgnoredBaselinePaths) != 0 {
		fmt.Fprintf(&text, "明示指定で照合に含める記録済みパス: %d件\n", len(result.Coverage.IgnoredBaselinePaths))
		for _, name := range result.Coverage.IgnoredBaselinePaths {
			fmt.Fprintf(&text, "  %q\n", name)
		}
		text.WriteString("対象外: 明示指定以外の無視された未追跡ファイル、Git管理領域、状態保存先、サブモジュールの内容。\n")
	} else {
		text.WriteString("対象外: 無視された未追跡ファイル、Git管理領域、状態保存先、サブモジュールの内容。\n")
	}
	if writeOutput(stdout, stderr, text.String()) != 0 {
		return 2
	}
	return code
}

func runBegin(getwd func() (string, error), args []string, stdout, stderr io.Writer) int {
	jsonOutput, jsonSummary := false, false
	for _, arg := range args {
		if arg == "--json" {
			jsonOutput = true
		}
		if arg == "--json-summary" {
			jsonSummary = true
		}
	}
	allow := []string{}
	allowFrom, allowFromSet, allowFromDefault := "", false, false
	replace := false
	extend, reason, reasonSet := false, "", false
	task, taskSet := "", false
	trust, trustSet, verbose, noProgress := "", false, false, false
	var argumentError string
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "--help", arg == "-h":
			return writeOutput(stdout, stderr, beginHelp)
		case arg == "--json", arg == "--json-summary":
		case arg == "--verbose":
			verbose = true
		case arg == "--no-progress":
			noProgress = true
		case arg == "--trust-repository", strings.HasPrefix(arg, "--trust-repository="):
			if trustSet {
				argumentError = "--trust-repository は1つだけ指定してください。"
				break
			}
			trustSet = true
			if arg == "--trust-repository" {
				if i+1 == len(args) || strings.HasPrefix(args[i+1], "--") {
					argumentError = "--trust-repository の絶対パスがありません。"
					break
				}
				i++
				trust = args[i]
			} else {
				trust = strings.TrimPrefix(arg, "--trust-repository=")
			}
			if trust == "" {
				argumentError = "--trust-repository の絶対パスがありません。"
			}
		case arg == "--replace":
			replace = true
		case arg == "--extend":
			extend = true
		case arg == "--allow-from-default":
			allowFromDefault = true
		case arg == "--allow-from", strings.HasPrefix(arg, "--allow-from="):
			if allowFromSet {
				argumentError = "--allow-from は1つだけ指定してください。"
				break
			}
			allowFromSet = true
			if arg == "--allow-from" {
				if i+1 == len(args) || strings.HasPrefix(args[i+1], "--") {
					argumentError = "--allow-from のタスク名がありません。"
					break
				}
				i++
				allowFrom = args[i]
			} else {
				allowFrom = strings.TrimPrefix(arg, "--allow-from=")
			}
			if allowFrom == "" {
				argumentError = "--allow-from のタスク名がありません。"
			}
		case arg == "--reason", strings.HasPrefix(arg, "--reason="):
			if reasonSet {
				argumentError = "--reason は1つだけ指定してください。"
				break
			}
			reasonSet = true
			if arg == "--reason" {
				if i+1 == len(args) || strings.HasPrefix(args[i+1], "--") {
					argumentError = "--reason の理由がありません。"
					break
				}
				i++
				reason = args[i]
			} else {
				reason = strings.TrimPrefix(arg, "--reason=")
			}
		case arg == "--task", strings.HasPrefix(arg, "--task="):
			if taskSet {
				argumentError = "--task は1つだけ指定してください。"
				break
			}
			taskSet = true
			if arg == "--task" {
				if i+1 == len(args) || strings.HasPrefix(args[i+1], "--") {
					argumentError = "--task の名前がありません。"
					break
				}
				i++
				task = args[i]
			} else {
				task = strings.TrimPrefix(arg, "--task=")
			}
			if task == "" {
				argumentError = "--task の名前がありません。"
			}
		case arg == "--allow":
			if i+1 == len(args) || strings.HasPrefix(args[i+1], "--") {
				argumentError = "--allow の対象がありません。"
				break
			}
			i++
			allow = append(allow, args[i])
		case strings.HasPrefix(arg, "--allow="):
			allow = append(allow, strings.TrimPrefix(arg, "--allow="))
		default:
			argumentError = "begin の引数が正しくありません。workscope --help を確認してください。"
		}
		if argumentError != "" {
			break
		}
	}
	if argumentError == "" && jsonOutput && jsonSummary {
		argumentError = "--json と --json-summary は併用できません。"
	}
	if argumentError == "" && allowFromSet && allowFromDefault {
		argumentError = "--allow-from と --allow-from-default は併用できません。"
	}
	if argumentError == "" && (extend && replace || reasonSet && !extend) {
		argumentError = "--extend と --replace は併用できません。--reason は --extend のときだけ指定してください。"
	}
	if argumentError == "" && extend && (allowFromSet || allowFromDefault) {
		argumentError = "--extend と --allow-from / --allow-from-default は併用できません。"
	}
	result := baseline.NewResult()
	result.Task = task
	code := 64
	if argumentError != "" {
		result.Status = "invalid_arguments"
		result.Coverage.Complete = false
		result.Issues = append(result.Issues, baseline.Issue{Code: "invalid_arguments", Message: argumentError})
	} else {
		dir, err := getwd()
		if err != nil {
			code = 2
			result.Coverage.Complete = false
			result.Issues = append(result.Issues, baseline.Issue{Code: "cwd_unavailable", Message: "現在の作業ディレクトリを確認できません。"})
		} else {
			result, code = withProgress(stderr, noProgress, func(observer baseline.Observer) (baseline.Result, int) {
				return baseline.BeginWithOptions(dir, allow, replace, task, baseline.Options{
					TrustRepository:  trust,
					Extend:           extend,
					Reason:           reason,
					AllowFrom:        allowFrom,
					AllowFromDefault: allowFromDefault,
				}, observer)
			})
		}
	}
	selectDiagnostics(&result, verbose)
	if jsonOutput || jsonSummary {
		var output any = result
		if jsonSummary {
			output = summarize(result)
		}
		if err := json.NewEncoder(stdout).Encode(output); err != nil {
			fmt.Fprintln(stderr, "標準出力への書き込みに失敗しました。")
			return 2
		}
		return code
	}
	if code != 0 {
		for _, issue := range result.Issues {
			if issue.Path != "" {
				fmt.Fprintf(stderr, "%s (%q)\n", issue.Message, issue.Path)
			} else {
				fmt.Fprintln(stderr, issue.Message)
			}
			if issue.Details != "" {
				fmt.Fprintln(stderr, "詳細:\n"+issue.Details)
			}
		}
		return code
	}
	var text strings.Builder
	if result.Task != "" {
		fmt.Fprintf(&text, "タスク: %q\n", result.Task)
	}
	if result.Status == "extended" {
		text.WriteString("許容範囲を追加しました。開始記録IDと開始状態を保持しています。\n")
		writeScopeHistory(&text, result)
	} else {
		text.WriteString("開始記録を保存しました。")
	}
	fmt.Fprintf(&text, "開始時の変更: %d件\n保存先: %s/.workscope/%s\n照合対象: 追跡中・無視されていない未追跡ファイル、リンク自体、インデックス。\n対象外: 無視された未追跡ファイル、Git管理領域、状態保存先、サブモジュールの内容。\n", len(result.PreexistingChanges), result.Root, baseline.RecordName(task))
	return writeOutput(stdout, stderr, text.String())
}

func writeScopeHistory(text *strings.Builder, result baseline.Result) {
	if len(result.ScopeExtensions) == 0 {
		return
	}
	fmt.Fprintf(text, "許容範囲の追加履歴: %d件（開始状態は保持）\n当初の許容パス:\n", len(result.ScopeExtensions))
	for _, allow := range result.InitialAllow {
		fmt.Fprintf(text, "  %q\n", allow.Path)
	}
	for _, extension := range result.ScopeExtensions {
		fmt.Fprintf(text, "  追加日時: %s、理由: %q\n", extension.AddedAt, extension.Reason)
		for _, allow := range extension.Allow {
			fmt.Fprintf(text, "    追加: %q\n", allow.Path)
		}
		fmt.Fprintf(text, "    追加時にすでに変更があったパス: %d件\n", len(extension.ChangedPaths))
		for _, name := range extension.ChangedPaths {
			fmt.Fprintf(text, "      %q\n", name)
		}
	}
}

func selectDiagnostics(result *baseline.Result, verbose bool) {
	if !verbose {
		for i := range result.Issues {
			result.Issues[i].Details = ""
		}
	}
}

func writeOutput(stdout, stderr io.Writer, text string) int {
	if _, err := io.WriteString(stdout, text); err != nil {
		fmt.Fprintln(stderr, "標準出力への書き込みに失敗しました。")
		return 2
	}
	return 0
}
