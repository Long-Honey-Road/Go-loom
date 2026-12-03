package agent

import (
	"context"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Long-Honey-Road/Go-loom/model/fake"
	"github.com/Long-Honey-Road/Go-loom/tool"
)

func TestRunDeliversConcurrentToolEventsInOrder(t *testing.T) {
	const goroutines, perGoroutine = 4, 20
	progress := tool.MustDefine("progress", "Report test progress", func(ctx context.Context, _ struct{}) (bool, error) {
		start := make(chan struct{})
		var workers sync.WaitGroup
		for i := range goroutines {
			workers.Go(func() {
				<-start
				for j := range perGoroutine {
					tool.Emit(ctx, "progress", i*perGoroutine+j)
				}
			})
		}
		close(start)
		workers.Wait()
		return true, nil
	})

	var delivering atomic.Int32
	var overlap atomic.Bool
	var mu sync.Mutex
	var streamed []tool.Event
	turn := ask("show progress")
	turn.Stream.Event = func(e tool.Event) {
		if delivering.Add(1) != 1 {
			overlap.Store(true)
		}
		defer delivering.Add(-1)
		runtime.Gosched()
		mu.Lock()
		streamed = append(streamed, e)
		mu.Unlock()
	}
	var checked []tool.Event
	check := func(_ context.Context, a *Answer) string {
		checked = a.Events
		return ""
	}
	m := fake.New(fake.ToolCall("progress", struct{}{}), fake.Text("done"))
	res, err := New(m, Tools(tool.MustSet(progress)), Checks(check)).Run(context.Background(), turn)
	if err != nil {
		t.Fatal(err)
	}
	if overlap.Load() || len(res.Events) != goroutines*perGoroutine || !slices.Equal(res.Events, streamed) || !slices.Equal(res.Events, checked) {
		t.Fatalf("result = %d, streamed = %d, checked = %d, overlapping callbacks = %t; want 80 ordered events", len(res.Events), len(streamed), len(checked), overlap.Load())
	}
	seen := make(map[int]bool)
	for _, e := range res.Events {
		id := e.Data.(int)
		if seen[id] {
			t.Fatalf("duplicate event %d", id)
		}
		seen[id] = true
	}
}

func TestRunIgnoresEventsEmittedAfterReturn(t *testing.T) {
	var emit func()
	progress := tool.MustDefine("progress", "Report test progress", func(ctx context.Context, _ struct{}) (bool, error) {
		emit = func() { tool.Emit(ctx, "progress", nil) }
		return true, nil
	})
	var streamed recorder
	turn := ask("show progress")
	turn.Stream = streamed.stream()
	m := fake.New(fake.ToolCall("progress", struct{}{}), fake.Text("done"))
	if _, err := New(m, Tools(tool.MustSet(progress))).Run(context.Background(), turn); err != nil {
		t.Fatal(err)
	}
	emit()
	if len(streamed.events) != 0 {
		t.Fatalf("got %d events after Run returned", len(streamed.events))
	}
}
