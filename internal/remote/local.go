package remote

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
)

// Local runs commands on this machine through /bin/sh, for `init --local`
// on the server itself.
type Local struct{}

func (Local) Run(ctx context.Context, cmd string) (Result, error) {
	return Local{}.RunInput(ctx, cmd, nil)
}

func (Local) RunInput(ctx context.Context, cmd string, input []byte) (Result, error) {
	c := exec.CommandContext(ctx, "/bin/sh", "-c", cmd)
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	if input != nil {
		c.Stdin = bytes.NewReader(input)
	}
	err := c.Run()
	res := Result{Stdout: stdout.String(), Stderr: stderr.String()}
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit) && ctx.Err() == nil:
		res.ExitCode = exit.ExitCode()
	default:
		return res, err
	}
	return res, nil
}

// Close does nothing: there is no connection.
func (Local) Close() error { return nil }
