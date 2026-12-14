package graph

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
)

// Update is what a subscriber receives: a snapshot, or the error that ended
// the watch (the subscription closes after it).
type Update struct {
	Graph *Graph
	Err   error
}

// Hub shares one Watch per identity among all its subscribers (several tabs,
// several users acting as the same group), starts it on the first subscriber
// and stops it Grace after the last one leaves.
type Hub struct {
	// Connect returns a dynamic client acting as the identity.
	Connect func(as rest.ImpersonationConfig) (dynamic.Interface, error)
	Grace   time.Duration
	Logger  *slog.Logger

	mu    sync.Mutex
	feeds map[string]*feed
}

type feed struct {
	cancel context.CancelFunc
	subs   map[chan Update]struct{}
	last   *Graph
	idle   *time.Timer
}

func key(as rest.ImpersonationConfig) string {
	return as.UserName + "\x00" + strings.Join(as.Groups, ",")
}

// Subscribe returns a channel with the current graph (as soon as there is
// one) and every later snapshot. A slow reader only misses intermediate
// snapshots, never the latest. The channel closes when ctx is done or the
// watch fails.
func (h *Hub) Subscribe(ctx context.Context, as rest.ImpersonationConfig) (<-chan Update, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.feeds == nil {
		h.feeds = map[string]*feed{}
	}
	k := key(as)
	f := h.feeds[k]
	if f == nil {
		dyn, err := h.Connect(as)
		if err != nil {
			return nil, err
		}
		wctx, cancel := context.WithCancel(context.Background())
		f = &feed{cancel: cancel, subs: map[chan Update]struct{}{}}
		h.feeds[k] = f
		go h.run(wctx, k, f, dyn)
	}
	if f.idle != nil {
		f.idle.Stop()
		f.idle = nil
	}
	ch := make(chan Update, 1)
	f.subs[ch] = struct{}{}
	if f.last != nil {
		ch <- Update{Graph: f.last}
	}
	go func() {
		<-ctx.Done()
		h.leave(k, f, ch)
	}()
	return ch, nil
}

func (h *Hub) run(ctx context.Context, k string, f *feed, dyn dynamic.Interface) {
	err := Watch(ctx, dyn, func(g Graph) {
		h.mu.Lock()
		defer h.mu.Unlock()
		f.last = &g
		for ch := range f.subs {
			offer(ch, Update{Graph: &g})
		}
	})
	if ctx.Err() != nil {
		return // stopped on purpose
	}
	if err == nil {
		return
	}
	if h.Logger != nil {
		h.Logger.Warn("graph watch failed", "err", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.feeds[k] == f {
		delete(h.feeds, k)
	}
	for ch := range f.subs {
		offer(ch, Update{Err: err})
		close(ch)
		delete(f.subs, ch)
	}
	f.cancel()
}

// offer replaces whatever the subscriber has not read yet with u.
func offer(ch chan Update, u Update) {
	select {
	case <-ch:
	default:
	}
	ch <- u
}

func (h *Hub) leave(k string, f *feed, ch chan Update) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := f.subs[ch]; !ok {
		return // already closed by a failed watch
	}
	delete(f.subs, ch)
	close(ch)
	if len(f.subs) > 0 || h.feeds[k] != f {
		return
	}
	f.idle = time.AfterFunc(h.Grace, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if len(f.subs) == 0 && h.feeds[k] == f {
			delete(h.feeds, k)
			f.cancel()
		}
	})
}

// Watching reports how many identities have a running watch (for tests).
func (h *Hub) Watching() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.feeds)
}
