package remote

import (
	"context"
	"testing"
)

func TestLocal(t *testing.T) {
	res, err := Local{}.RunInput(context.Background(), "cat; echo err >&2; exit 3", []byte("in"))
	if err != nil || res.Stdout != "in" || res.Stderr != "err\n" || res.ExitCode != 3 {
		t.Fatalf("%+v %v", res, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (Local{}).Run(ctx, "true"); err == nil {
		t.Error("a cancelled context must be an error")
	}
}
