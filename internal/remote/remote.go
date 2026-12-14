// Package remote runs shell commands on a target host.
package remote

import "context"

// Result is the outcome of a command that ran to completion.
type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// OK reports whether the command exited with status 0.
func (r Result) OK() bool { return r.ExitCode == 0 }

// Runner executes a command through a POSIX shell on the target host.
//
// A non-zero exit status is reported in Result, not as an error: the error is
// reserved for transport failures (connection lost, session refused, timeout).
type Runner interface {
	Run(ctx context.Context, cmd string) (Result, error)
	// RunInput is Run with input fed to the command's stdin.
	RunInput(ctx context.Context, cmd string, input []byte) (Result, error)
}
