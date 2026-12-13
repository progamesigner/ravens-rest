// Package inflight counts running work. Unlike sync.WaitGroup, Add may run while Wait is waiting.
package inflight

import "sync"

type Group struct {
	mu   sync.Mutex
	cond *sync.Cond
	n    int
}

func (g *Group) init() {
	if g.cond == nil {
		g.cond = sync.NewCond(&g.mu)
	}
}

func (g *Group) Add() {
	g.mu.Lock()
	g.init()
	g.n++
	g.mu.Unlock()
}

func (g *Group) Done() {
	g.mu.Lock()
	g.init()
	g.n--
	if g.n == 0 {
		g.cond.Broadcast()
	}
	g.mu.Unlock()
}

// Wait returns once nothing is running, including work added while it waited.
func (g *Group) Wait() {
	g.mu.Lock()
	g.init()
	for g.n > 0 {
		g.cond.Wait()
	}
	g.mu.Unlock()
}
