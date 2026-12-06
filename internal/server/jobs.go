package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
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
	j.mu.Lock()
	j.m[job.ID] = job
	j.persist(job)
	j.mu.Unlock()
	j.ch <- job
	return job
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
