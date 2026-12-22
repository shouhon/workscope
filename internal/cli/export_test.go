package cli

import "io"

// RunIn はテストごとの作業場所を渡し、プロセス全体のカレントディレクトリを変えずに実行する。
func RunIn(dir string, args []string, stdout, stderr io.Writer) int {
	return run(func() (string, error) { return dir, nil }, args, stdout, stderr)
}
