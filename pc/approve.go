package main

import (
	"sync"
	"time"
)

// Pairing without the code: the device asks, and someone at the PC allows or
// denies it in the ClipBridge window.

const approveWait = 2 * time.Minute

type pairRequest struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Type    string    `json:"type"`
	Via     string    `json:"via"`
	Created time.Time `json:"created"`
	answer  chan bool
}

type approvals struct {
	mu   sync.Mutex
	reqs []*pairRequest
}

func (p *approvals) add(name, typ, via string) *pairRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	// A device asking again replaces its earlier, unanswered request.
	for i, r := range p.reqs {
		if r.Name == name && r.Type == typ {
			close(r.answer)
			p.reqs = append(p.reqs[:i], p.reqs[i+1:]...)
			break
		}
	}
	r := &pairRequest{ID: randHex(6), Name: name, Type: typ, Via: via, Created: time.Now(), answer: make(chan bool, 1)}
	p.reqs = append(p.reqs, r)
	return r
}

func (p *approvals) answer(id string, allow bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, r := range p.reqs {
		if r.ID == id {
			r.answer <- allow
			p.reqs = append(p.reqs[:i], p.reqs[i+1:]...)
			return true
		}
	}
	return false
}

func (p *approvals) drop(r *pairRequest) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, x := range p.reqs {
		if x == r {
			p.reqs = append(p.reqs[:i], p.reqs[i+1:]...)
			return
		}
	}
}

func (p *approvals) list() []pairRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]pairRequest, len(p.reqs))
	for i, r := range p.reqs {
		out[i] = *r
	}
	return out
}
