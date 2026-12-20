package baseline

import "sync"

// Progress は処理段階と、その回の取得で確認できたファイル数を表す。
// パスやファイル本文は含めない。
type Progress struct {
	Stage string
	Files int
	Pass  int
}

// Observer は実行中の状態を受け取る。呼び出しは処理と同期して行う。
type Observer func(Progress)

type progress struct {
	mu        sync.Mutex
	value     Progress
	baseStage string
	gitOps    []string
	report    Observer
}

func newProgress(observers []Observer) *progress {
	if len(observers) == 0 || observers[0] == nil {
		return nil
	}
	return &progress{report: observers[0]}
}

func (p *progress) stage(stage string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.baseStage = stage
	if len(p.gitOps) == 0 {
		p.value.Stage = stage
		p.report(p.value)
	}
}

func (p *progress) pass(pass int) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.value.Pass, p.value.Files = pass, 0
	p.baseStage = "ファイル走査"
	if len(p.gitOps) == 0 {
		p.value.Stage = p.baseStage
		p.report(p.value)
	}
}

func (p *progress) file(entry Entry) {
	if p == nil || entry.Kind == "directory" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.value.Files++
	p.report(p.value)
}

func (p *progress) git(args []string) func() {
	if p == nil {
		return func() {}
	}
	op := "Git待ち: " + gitOperation(args)
	p.mu.Lock()
	p.gitOps = append(p.gitOps, op)
	p.value.Stage = op
	p.report(p.value)
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		for i := len(p.gitOps) - 1; i >= 0; i-- {
			if p.gitOps[i] == op {
				p.gitOps = append(p.gitOps[:i], p.gitOps[i+1:]...)
				break
			}
		}
		if len(p.gitOps) == 0 {
			p.value.Stage = p.baseStage
		} else {
			p.value.Stage = p.gitOps[len(p.gitOps)-1]
		}
		p.report(p.value)
	}
}
