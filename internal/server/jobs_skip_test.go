package server

import "testing"

func TestHasPendingFor(t *testing.T) {
	j := &Jobs{m: map[string]*Job{}}
	j.m["book-1"] = &Job{ID: "whole", Book: "b", Chapter: 0, Phase: "running", Running: true}
	j.m["ch-2"] = &Job{ID: "ch-2", Book: "b", Chapter: 2, Phase: "queued"}

	if !j.HasPendingFor("b", 2, "whole") {
		t.Fatalf("第 2 章有更晚入队的单章任务，应当跳过")
	}
	if j.HasPendingFor("b", 3, "whole") {
		t.Fatalf("第 3 章没有待办任务，不应跳过")
	}
	// 排除自己
	j.m["self"] = &Job{ID: "self", Book: "b", Chapter: 5, Phase: "queued"}
	if j.HasPendingFor("b", 5, "self") {
		t.Fatalf("把自己排除后不该判定为待办")
	}
	if !j.HasPendingFor("b", 5, "whole") {
		for id, job := range j.m {
			t.Logf("id=%q job.ID=%q book=%q ch=%d done=%v running=%v", id, job.ID, job.Book, job.Chapter, job.Done, job.Running)
		}
		t.Fatalf("别的任务看到的第 5 章待办应当成立")
	}
	// 已开工的单章任务不算"待办"
	j.m["ch-2"].Running = true
	if j.HasPendingFor("b", 2, "whole") {
		t.Fatalf("已开工的任务不该触发跳过")
	}
}
