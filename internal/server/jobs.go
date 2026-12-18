package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/nzai/tingshu/internal/pipeline"
)

// Job 是一章的生成任务。
type Job struct {
	ID      string    `json:"id"`
	Book    string    `json:"book"`
	Chapter int       `json:"chapter"`
	From    string    `json:"from,omitempty"`
	Phase   string    `json:"phase"`
	Done    bool      `json:"done"`
	Err     string    `json:"err,omitempty"`
	Updated time.Time `json:"updated"`

	// 进度：整本生成时 Chapter=0，Cur/Total 表示"第几章 / 共几章"。
	Cur      int       `json:"cur,omitempty"`
	Total    int       `json:"total,omitempty"`
	Sub      int       `json:"sub,omitempty"`
	SubTotal int       `json:"subtotal,omitempty"`
	Frac     float64   `json:"frac,omitempty"`
	Started  time.Time `json:"started,omitempty"`
	ETA      string    `json:"eta,omitempty"`
	Elapsed  float64   `json:"elapsed,omitempty"`

	Running bool `json:"-"` // 已开工（JSON 不落盘）
}

// Jobs 是单 worker 的串行队列：TTS 并发本身就是瓶颈，
// 同时跑两本书只会互相限流。
type Jobs struct {
	mu    sync.Mutex
	m     map[string]*Job
	ch    chan *Job
	run   func(context.Context, *Job)
	deps  pipeline.Deps
	state string
}

// NewJobs 建队列并启动 worker。
func NewJobs(deps pipeline.Deps, stateDir string, run func(context.Context, *Job)) *Jobs {
	j := &Jobs{m: map[string]*Job{}, ch: make(chan *Job, 16), run: run, deps: deps, state: stateDir}
	j.loadStale()
	go j.worker()
	return j
}

// loadStale 把上次进程留下的任务读回来，并把"跑到一半"的标成中断。
// 不这么做的话，重启一次页面上正在生成的那一章就凭空消失了。
func (j *Jobs) loadStale() {
	entries, err := os.ReadDir(j.state)
	if err != nil {
		return
	}
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(j.state, e.Name()))
		if err != nil {
			continue
		}
		var job Job
		if json.Unmarshal(raw, &job) != nil {
			continue
		}
		if !job.Done {
			job.Done = true
			job.Phase = "interrupted"
			job.Err = "服务重启，这一章没生成完，再点一次即可"
		}
		j.m[job.ID] = &job
	}
}

func (j *Jobs) persist(job *Job) {
	if j.state == "" {
		return
	}
	_ = os.MkdirAll(j.state, 0o755)
	raw, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(j.state, job.ID+".json"), raw, 0o644)
}

func (j *Jobs) worker() {
	for job := range j.ch {
		j.mu.Lock()
		job.Running = true
		j.mu.Unlock()
		job.Phase = "running"
		j.touch(job)
		ctx := context.Background()
		j.run(ctx, job)
	}
}

// Start 入队一章的生成任务。
func (j *Jobs) Start(book string, chapter int, from string) *Job {
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	job := &Job{ID: hex.EncodeToString(buf), Book: book, Chapter: chapter, From: from, Phase: "queued", Updated: time.Now()}
	job.Started = time.Now()
	j.mu.Lock()
	j.m[job.ID] = job
	j.persist(job)
	j.mu.Unlock()
	j.ch <- job
	return job
}

// Progress 记录流水线当前的阶段与章节位置，并估算整体进度。
func (j *Jobs) Progress(job *Job, phase string, cur, total, sub, subTotal int) {
	job.Phase = phase
	job.Cur, job.Total = cur, total
	job.Sub, job.SubTotal = sub, subTotal
	w := phaseWeight(phase)
	subFrac := 0.0
	if subTotal > 0 && phase == "synthesizing" {
		subFrac = float64(sub) / float64(subTotal)
	}
	switch {
	case job.Chapter > 0:
		// 单章任务：进度就是这一章内部的完成度（0~1）
		job.Frac = w + subFrac*w
	case total > 0:
		job.Frac = (float64(cur-1) + w + subFrac*w) / float64(total)
	}
	if job.Frac > 1 {
		job.Frac = 1
	}
	j.touch(job)
}

// phaseWeight 是各阶段在一章里所占的时间比例（按经验估的，用于进度条和 ETA）。
func phaseWeight(phase string) float64 {
	switch phase {
	case "extracting", "source":
		return 0.03
	case "describing":
		return 0.07
	case "narrating":
		return 0.12
	case "aligning":
		return 0.03
	case "synthesizing":
		return 0.75
	}
	return 0.05
}

// fillETA 给查询结果补上已用时间和剩余时间估算。
func fillETA(job *Job) {
	if job.Started.IsZero() {
		return
	}
	job.Elapsed = time.Since(job.Started).Seconds()
	if job.Done || job.Frac < 0.02 {
		return
	}
	rest := job.Elapsed * (1 - job.Frac) / job.Frac
	job.ETA = humanDuration(rest)
}

func humanDuration(sec float64) string {
	if sec < 60 {
		return "不到 1 分钟"
	}
	m := int(sec / 60)
	if m < 60 {
		return fmt.Sprintf("约 %d 分钟", m)
	}
	return fmt.Sprintf("约 %d 小时 %d 分", m/60, m%60)
}

// UnfinishedFor 返回这本书/这一章还没结束的任务（没有则 nil）。
// 用来防止同一章被重复点“重生”排进多个任务。
func (j *Jobs) UnfinishedFor(book string, chapter int) *Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, job := range j.m {
		if job.Done || job.Book != book || job.Chapter != chapter {
			continue
		}
		c := *job
		return &c
	}
	return nil
}

// ForceTTSStep 把还没开工的任务升级为"从配音步骤重跑"（重生请求用）。
func (j *Jobs) ForceTTSStep(id string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if job, ok := j.m[id]; ok && !job.Running {
		job.From = "tts"
		j.persist(job)
	}
}

// HasUnfinishedFor 报告这本书是否还有没结束的任务（排队中或正在跑）。
// 删除书之前要问一次：边生成边删目录会留下半截文件。
func (j *Jobs) HasUnfinishedFor(book string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, job := range j.m {
		if !job.Done && job.Book == book {
			return true
		}
	}
	return false
}

// Forget 清掉这本书的任务记录（内存 + jobs.json），删书后不留悬空记录。
func (j *Jobs) Forget(book string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for id, job := range j.m {
		if job.Book != book {
			continue
		}
		if j.state != "" {
			_ = os.Remove(filepath.Join(j.state, id+".json"))
		}
		delete(j.m, id)
	}
}

// HasPendingFor 报告队列里是否还有"同一本书、同一章"的待办任务（尚未开工）。
// 全书任务每章开工前问一次：有的话就跳过这一章，交给那个更晚入队的任务去做，
// 避免同一章被生成两遍。
func (j *Jobs) HasPendingFor(book string, chapter int, excludeID string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	for id, job := range j.m {
		if id == excludeID || job.Done || job.Running {
			continue
		}
		if job.Book == book && job.Chapter == chapter {
			return true
		}
	}
	return false
}

// Get 查任务。
func (j *Jobs) Get(id string) (*Job, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	job, ok := j.m[id]
	if !ok {
		return nil, false
	}
	copied := *job
	fillETA(&copied)
	return &copied, true
}

func (j *Jobs) touch(job *Job) {
	j.mu.Lock()
	defer j.mu.Unlock()
	job.Updated = time.Now()
	j.m[job.ID] = job
	j.persist(job)
}

// Update 让流水线的进度回调写进任务里。
func (j *Jobs) Update(job *Job, phase string) {
	job.Phase = phase
	j.touch(job)
}

// Active 列出还没结束的任务（前端用来显示进度与 ETA）。
func (j *Jobs) Active() []*Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []*Job
	for _, job := range j.m {
		if job.Done {
			continue
		}
		c := *job
		fillETA(&c)
		out = append(out, &c)
	}
	return out
}

// Finish 标记任务结束。
func (j *Jobs) Finish(job *Job, err error) {
	job.Done = true
	if err != nil {
		job.Err = err.Error()
		job.Phase = "failed"
	} else {
		job.Phase = "done"
	}
	j.touch(job)
}
