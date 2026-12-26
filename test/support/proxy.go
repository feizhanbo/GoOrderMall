package support

import (
	"io"
	"net"
	"sync"
	"time"
)

// Proxy disconnects only test connections; it never stops the upstream service.
type Proxy struct {
	listener    net.Listener
	target      string
	mu          sync.Mutex
	blocked     bool
	connections map[net.Conn]bool
	wg          sync.WaitGroup
}

func NewProxy(target string) (*Proxy, error) {
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		return nil, e
	}
	p := &Proxy{listener: ln, target: target, connections: map[net.Conn]bool{}}
	p.wg.Add(1)
	go p.accept()
	return p, nil
}
func (p *Proxy) Addr() string { return p.listener.Addr().String() }
func (p *Proxy) accept() {
	defer p.wg.Done()
	for {
		c, e := p.listener.Accept()
		if e != nil {
			return
		}
		p.mu.Lock()
		if p.blocked {
			p.mu.Unlock()
			c.Close()
			continue
		}
		p.connections[c] = true
		p.wg.Add(1)
		p.mu.Unlock()
		go p.forward(c)
	}
}
func (p *Proxy) forward(c net.Conn) {
	defer p.wg.Done()
	defer func() { c.Close(); p.mu.Lock(); delete(p.connections, c); p.mu.Unlock() }()
	up, e := net.DialTimeout("tcp", p.target, 2*time.Second)
	if e != nil {
		return
	}
	defer up.Close()
	done := make(chan struct{})
	go func() { io.Copy(up, c); up.Close(); close(done) }()
	io.Copy(c, up)
	c.Close()
	<-done
}
func (p *Proxy) Block(block bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.blocked = block
	if block {
		for c := range p.connections {
			c.Close()
		}
	}
}
func (p *Proxy) Close() { p.listener.Close(); p.Block(true); p.wg.Wait() }
