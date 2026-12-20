package baseline

import (
	"bytes"
	"reflect"
	"testing"
)

func TestBracketPathsAllowedLiterallyWithoutPatternExpansion(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	write(t, dir, "app/[id]/page.ts", "export default function Page() {}\n")
	write(t, dir, "app/i/page.ts", "export default function I() {}\n")
	write(t, dir, "app/d/page.ts", "export default function D() {}\n")

	record := beginForCheck(t, dir, "app/[id]/page.ts", "app/[slug]/new.ts")
	if !reflect.DeepEqual(record.Allow, []Allowed{
		{Path: "app/[id]/page.ts", Kind: "file"},
		{Path: "app/[slug]/new.ts", Kind: "future"},
	}) {
		t.Fatalf("角括弧パスの正規化が不正です: %+v", record.Allow)
	}

	// 許容した実在ファイルと未作成パスの変更は範囲内。
	write(t, dir, "app/[id]/page.ts", "export default function Page() { return 1 }\n")
	write(t, dir, "app/[slug]/new.ts", "export const slug = true\n")
	result, code := Check(dir, "")
	if code != 0 || result.Status != "within_scope" || len(result.ChangesSinceBegin) != 2 || len(result.OutOfScopeChanges) != 0 {
		t.Fatalf("角括弧パスの範囲内変更が正しく判定されません: code=%d result=%+v", code, result)
	}

	// 角括弧をパターン展開しないため、app/i/page.ts や app/s/new.ts は範囲外になる。
	write(t, dir, "app/i/page.ts", "export default function I() { return 2 }\n")
	write(t, dir, "app/s/new.ts", "export const s = true\n")
	result, code = Check(dir, "")
	if code != 1 || result.Status != "out_of_scope" || len(result.OutOfScopeChanges) != 2 {
		t.Fatalf("角括弧がパターン展開されました: code=%d result=%+v", code, result)
	}
	if result.OutOfScopeChanges[0].(Change).Path != "app/i/page.ts" || result.OutOfScopeChanges[1].(Change).Path != "app/s/new.ts" {
		t.Fatalf("範囲外パスが想定と異なります: %+v", result.OutOfScopeChanges)
	}
}

func TestBracketPathsWorkWithExtendAndIncludeIgnored(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	write(t, dir, "app/[id]/page.ts", "sample\n")
	write(t, dir, "app/i/page.ts", "other\n")
	beginForCheck(t, dir, ".gitignore")

	// --extend で角括弧を含むパスを個別追加できる。
	extended, code := BeginWithOptions(dir, []string{"app/[id]/page.ts"}, false, "", Options{Extend: true, Reason: "対象を追加"})
	if code != 0 || extended.Status != "extended" || len(extended.ScopeExtensions) != 1 ||
		!reflect.DeepEqual(extended.ScopeExtensions[0].Allow, []Allowed{{Path: "app/[id]/page.ts", Kind: "file"}}) {
		t.Fatalf("角括弧パスの --extend に失敗しました: code=%d result=%+v", code, extended)
	}

	// 開始後に無視対象になった角括弧パスを --include-ignored で再照合でき、開始記録は変えない。
	_, baselineBefore := readRecord(t, dir)
	write(t, dir, ".gitignore", "app/\n")
	write(t, dir, "app/[id]/unrecorded.ts", "未記録の無視対象\n")

	ignoredCheck, ignoredCode := Check(dir, "")
	requireFailure(t, ignoredCheck, ignoredCode, "coverage_changed")
	foundBracket := false
	for _, issue := range ignoredCheck.Issues {
		if issue.Path == "app/[id]/page.ts" {
			foundBracket = true
		}
	}
	if !foundBracket {
		t.Fatalf("coverage_changed の診断に角括弧パスがありません: %+v", ignoredCheck.Issues)
	}

	rechecked, recheckCode := CheckWithOptions(dir, "", Options{IncludeIgnored: []string{"app/[id]/page.ts", "app/i/page.ts"}})
	if recheckCode != 0 || rechecked.Status != "within_scope" || !rechecked.Coverage.Complete ||
		!reflect.DeepEqual(rechecked.Coverage.IgnoredBaselinePaths, []string{"app/[id]/page.ts", "app/i/page.ts"}) {
		t.Fatalf("角括弧パスの --include-ignored 再照合に失敗しました: code=%d result=%+v", recheckCode, rechecked)
	}

	// 角括弧パスの変更は範囲内、app/i/page.ts の変更は範囲外。
	write(t, dir, "app/[id]/page.ts", "updated\n")
	write(t, dir, "app/i/page.ts", "outside\n")
	outCheck, outCode := CheckWithOptions(dir, "", Options{IncludeIgnored: []string{"app/[id]/page.ts", "app/i/page.ts"}})
	if outCode != 1 || outCheck.Status != "out_of_scope" || len(outCheck.OutOfScopeChanges) != 1 ||
		outCheck.OutOfScopeChanges[0].(Change).Path != "app/i/page.ts" {
		t.Fatalf("再照合後の範囲判定が不正です: code=%d result=%+v", outCode, outCheck)
	}

	// 未記録ファイル・ディレクトリ・ワイルドカード・ルート外・管理領域は引き続き拒否する。
	for _, bad := range []string{"app/[id]", "app/[id]/unrecorded.ts", "app/[id]/*.ts", "app/[id]/?.ts", "../[id]", ".git/[id]", ".workscope/[id]"} {
		badRes, badCode := CheckWithOptions(dir, "", Options{IncludeIgnored: []string{bad}})
		if badCode != 64 || badRes.Status != "invalid_arguments" {
			t.Fatalf("不正な --include-ignored %q を拒否しませんでした: code=%d result=%+v", bad, badCode, badRes)
		}
	}
	for _, bad := range []string{"app/[id]/*.ts", "app/[id]/?.ts", "../[id]", ".git/[id]", ".workscope/[id]"} {
		badRes, badCode := Begin(dir, []string{bad}, false, "bad-check")
		if badCode != 64 || badRes.Status != "invalid_arguments" {
			t.Fatalf("不正な --allow %q を拒否しませんでした: code=%d result=%+v", bad, badCode, badRes)
		}
	}

	_, baselineAfter := readRecord(t, dir)
	if !bytes.Equal(baselineBefore, baselineAfter) {
		t.Fatal("角括弧パスの照合や拒否で開始記録が変化しました")
	}
}
