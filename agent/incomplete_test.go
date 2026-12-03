package agent

import (
	"context"
	"errors"
	"testing"

	"github.com/Long-Honey-Road/Go-loom/model"
	"github.com/Long-Honey-Road/Go-loom/model/fake"
	"github.com/Long-Honey-Road/Go-loom/tool"
)

func TestRunRejectsIncompleteToolBatch(t *testing.T) {
	for _, reason := range []model.FinishReason{model.FinishLength, model.FinishFiltered} {
		t.Run(string(reason), func(t *testing.T) {
			called := false
			check := tool.MustDefine("check", "Check status", func(context.Context, struct{}) (bool, error) {
				called = true
				return true, nil
			})
			m := fake.New(fake.ToolCall("check", struct{}{}).WithFinish(reason), fake.Text("done"))
			res, err := New(m, Tools(tool.MustSet(check))).Run(context.Background(), ask("check status"))
			if called || !errors.Is(err, model.ErrBadResponse) {
				t.Fatalf("handler called = %t, error = %v; want rejection of %q batch", called, err, reason)
			}
			if len(res.Trace.Steps) != 1 || res.Trace.Steps[0].FinishReason != reason || len(res.Trace.Steps[0].Tools) != 0 {
				t.Fatalf("trace = %+v; want one %q step with no executed tools", res.Trace.Steps, reason)
			}
		})
	}
}
