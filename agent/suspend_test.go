package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Long-Honey-Road/Go-loom/model"
	"github.com/Long-Honey-Road/Go-loom/model/fake"
	"github.com/Long-Honey-Road/Go-loom/tool"
)

type exclusiveModel struct {
	model.Model
	slot chan struct{}
}

func (p exclusiveModel) Acquire(ctx context.Context, waiting func()) (model.Model, func(), error) {
	select {
	case <-p.slot:
		return p.Model, func() { p.slot <- struct{}{} }, nil
	default:
		if waiting != nil {
			waiting()
		}
	}
	select {
	case <-p.slot:
		return p.Model, func() { p.slot <- struct{}{} }, nil
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

func TestSuspendReleasesModelAndPausesTurnTimeout(t *testing.T) {
	const budget = 150 * time.Millisecond
	started, approve := make(chan struct{}), make(chan struct{})
	wait := tool.MustDefine("confirm", "wait for approval", func(ctx context.Context, _ struct{}) (string, error) {
		err := Suspend(ctx, func(ctx context.Context) error {
			close(started)
			select {
			case <-approve:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		return "confirmed", err
	})
	p := exclusiveModel{
		Model: fake.New(fake.ToolCall("confirm", struct{}{}), fake.Text("done")),
		slot:  make(chan struct{}, 1),
	}
	p.slot <- struct{}{}
	a := New(p, Timeout(budget), Tools(tool.MustSet(wait)))
	turn := ask("run the tool")
	turn.Yield = func(ctx context.Context, wait func(context.Context) error) error { return wait(ctx) }

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		result, err := a.Run(ctx, turn)
		if err == nil && (result.Text != "done" || result.Trace.Steps[0].Tools[0].Code != "ok") {
			err = errors.New("approval did not finish the original tool call")
		}
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("turn never entered approval")
	}

	_, release, err := p.Acquire(ctx, nil)
	if err != nil {
		t.Fatal("the waiting turn held the only model", err)
	}
	time.Sleep(2 * budget)
	close(approve)
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSuspendReacquiresAfterOnlyToolContextExpires(t *testing.T) {
	wait := tool.MustDefine("confirm", "wait using a tool timeout", func(ctx context.Context, _ struct{}) (string, error) {
		child, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
		defer cancel()
		err := Suspend(child, func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		})
		return "", err
	})
	p := exclusiveModel{
		Model: fake.New(fake.ToolCall("confirm", struct{}{}), fake.Text("continued")),
		slot:  make(chan struct{}, 1),
	}
	p.slot <- struct{}{}
	turn := ask("run the tool")
	turn.Yield = func(ctx context.Context, wait func(context.Context) error) error {
		err := wait(ctx)
		if ctx.Err() != nil {
			t.Errorf("tool deadline canceled the scheduler context: %v", ctx.Err())
		}
		return err
	}
	checkLease := WrapModel(func(next ModelFunc) ModelFunc {
		return func(ctx context.Context, req model.Request, callbacks model.StreamCallbacks) (model.Response, error) {
			if len(p.slot) != 0 {
				return model.Response{}, errors.New("model called without a held lease")
			}
			return next(ctx, req, callbacks)
		}
	})
	a := New(p, Timeout(time.Second), Tools(tool.MustSet(wait)), checkLease)
	res, err := a.Run(context.Background(), turn)
	if err != nil || res.Text != "continued" {
		t.Fatalf("answer = %q, err = %v", res.Text, err)
	}
}

func TestYieldEnabledTurnTimeoutKeepsDeadlineClassification(t *testing.T) {
	a := New(fake.New(), Timeout(10*time.Millisecond), WrapModel(func(_ ModelFunc) ModelFunc {
		return func(ctx context.Context, _ model.Request, _ model.StreamCallbacks) (model.Response, error) {
			<-ctx.Done()
			return model.Response{}, ctx.Err()
		}
	}))
	turn := ask("wait forever")
	turn.Yield = func(ctx context.Context, wait func(context.Context) error) error { return wait(ctx) }
	_, err := a.Run(context.Background(), turn)
	if !errors.Is(err, ErrTurnTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout = %v", err)
	}
}
