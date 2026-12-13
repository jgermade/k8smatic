package main

import (
	"context"

	"github.com/jgermade/k8smatic/internal/server"
	"github.com/jgermade/k8smatic/internal/stack"
	"github.com/jgermade/k8smatic/internal/stackstore"
	"github.com/jgermade/k8smatic/internal/status"
)

// stackSource is where the web UI finds the stack it compares and applies.
// It is read on every use: edits show up at the next comparison.
type stackSource interface {
	Doc(ctx context.Context, cl status.Clients) (stackstore.Doc, error)
	Load(ctx context.Context, cl status.Clients) (*stack.Stack, error)
	Save(ctx context.Context, cl status.Clients, text, version string) (stackstore.Doc, error)
}

// fileStack is `k8smatic ui -f stack.yaml`: read-only from the browser.
type fileStack struct{ f stackstore.File }

func (s fileStack) Doc(context.Context, status.Clients) (stackstore.Doc, error) { return s.f.Read() }
func (s fileStack) Load(context.Context, status.Clients) (*stack.Stack, error)  { return s.f.Load() }
func (s fileStack) Save(context.Context, status.Clients, string, string) (stackstore.Doc, error) {
	return stackstore.Doc{}, stackstore.ErrReadOnly
}

// clusterStack is the in-cluster UI's stack, a ConfigMap read and written as
// the web user.
type clusterStack struct{ cm stackstore.ConfigMap }

func (s clusterStack) Doc(ctx context.Context, cl status.Clients) (stackstore.Doc, error) {
	return s.cm.Read(ctx, cl.Kube)
}
func (s clusterStack) Load(ctx context.Context, cl status.Clients) (*stack.Stack, error) {
	return s.cm.Load(ctx, cl.Kube)
}
func (s clusterStack) Save(ctx context.Context, cl status.Clients, text, version string) (stackstore.Doc, error) {
	return s.cm.Save(ctx, cl.Kube, text, version)
}

// noStack is `k8smatic ui --name`: nothing to compare with.
type noStack struct{}

func (noStack) Doc(context.Context, status.Clients) (stackstore.Doc, error) {
	return stackstore.Doc{Source: stackstore.SourceNone}, nil
}
func (noStack) Load(context.Context, status.Clients) (*stack.Stack, error) {
	return nil, server.ErrNoStack
}
func (noStack) Save(context.Context, status.Clients, string, string) (stackstore.Doc, error) {
	return stackstore.Doc{}, server.ErrNoStack
}

// fixedStack serves a parsed stack; tests use it.
type fixedStack struct{ s *stack.Stack }

func (f fixedStack) Doc(context.Context, status.Clients) (stackstore.Doc, error) {
	return stackstore.Doc{Source: stackstore.SourceFile, Exists: true}, nil
}
func (f fixedStack) Load(context.Context, status.Clients) (*stack.Stack, error) { return f.s, nil }
func (f fixedStack) Save(context.Context, status.Clients, string, string) (stackstore.Doc, error) {
	return stackstore.Doc{}, stackstore.ErrReadOnly
}
