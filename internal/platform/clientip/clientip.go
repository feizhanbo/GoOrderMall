// Package clientip extracts addresses across explicitly trusted proxy hops only.
package clientip

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

type Resolver struct{ trusted []netip.Prefix }

func New(cidrs []string) (*Resolver, error) {
	r := &Resolver{}
	for _, v := range cidrs {
		p, e := netip.ParsePrefix(v)
		if e != nil || p.Addr().Is4In6() {
			return nil, errors.New("invalid trusted proxy CIDR")
		}
		r.trusted = append(r.trusted, p.Masked())
	}
	return r, nil
}
func (r *Resolver) trust(a netip.Addr) bool {
	for _, p := range r.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
func (r *Resolver) Resolve(req *http.Request) (string, error) {
	host, _, e := net.SplitHostPort(req.RemoteAddr)
	if e != nil {
		return "", errors.New("invalid peer address")
	}
	peer, e := netip.ParseAddr(host)
	if e != nil || peer.Zone() != "" {
		return "", errors.New("invalid peer IP")
	}
	peer = peer.Unmap()
	if !r.trust(peer) {
		return peer.String(), nil
	}
	raw := strings.Join(req.Header.Values("X-Forwarded-For"), ",")
	if raw == "" {
		return peer.String(), nil
	}
	if len(raw) > 4096 {
		return "", errors.New("proxy chain too long")
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 32 {
		return "", errors.New("proxy chain too long")
	}
	for i := len(parts) - 1; i >= 0; i-- {
		a, e := netip.ParseAddr(strings.TrimSpace(parts[i]))
		if e != nil || a.Zone() != "" {
			return "", errors.New("invalid forwarded IP")
		}
		a = a.Unmap()
		if !r.trust(a) || i == 0 {
			return a.String(), nil
		}
	}
	return "", errors.New("missing client IP")
}
