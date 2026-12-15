package handler

import (
	"errors"
	"net"
	"sync"
	"time"
)

const realmDNSGrace = time.Minute

type realmDNSAnswer struct {
	ips     []net.IP
	expires time.Time
}

// Keep a short fallback for temporary resolver failures. Every render still
// asks DNS, so an unsafe answer or a removed name invalidates it immediately.
type realmDNSCache struct {
	mu        sync.Mutex
	recent    map[string]realmDNSAnswer
	nextSweep time.Time
}

func (c *realmDNSCache) update(host string, ips []net.IP, err error, now time.Time) []net.IP {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !now.Before(c.nextSweep) {
		for name, answer := range c.recent {
			if !now.Before(answer.expires) {
				delete(c.recent, name)
			}
		}
		c.nextSweep = now.Add(realmDNSGrace)
	}

	var dnsErr *net.DNSError
	if len(ips) == 0 && errors.As(err, &dnsErr) && !dnsErr.IsNotFound && (dnsErr.Timeout() || dnsErr.Temporary()) {
		if previous, ok := c.recent[host]; ok && now.Before(previous.expires) {
			return previous.ips
		}
	}
	if err != nil || len(ips) == 0 {
		delete(c.recent, host)
		return nil
	}
	for _, ip := range ips {
		if !isPublicForwardIP(ip) {
			delete(c.recent, host)
			return nil
		}
	}
	if c.recent == nil {
		c.recent = make(map[string]realmDNSAnswer)
	}
	c.recent[host] = realmDNSAnswer{ips: ips, expires: now.Add(realmDNSGrace)}
	return nil
}

type realmRenderDNS struct {
	lookup, fresh func(string) ([]net.IP, error)
}

// Share one lookup per host per render. A create, edit or resume must always
// pass fresh validation, even if a sibling uses the same name.
func (c *realmDNSCache) forRender(resolve func(string) ([]net.IP, error)) realmRenderDNS {
	type result struct {
		ips, fallback []net.IP
		err           error
	}
	answers := make(map[string]result)
	get := func(host string) result {
		if answer, ok := answers[host]; ok {
			return answer
		}
		ips, err := resolve(host)
		answer := result{ips: ips, err: err, fallback: c.update(host, ips, err, time.Now())}
		answers[host] = answer
		return answer
	}
	return realmRenderDNS{
		fresh: func(host string) ([]net.IP, error) {
			answer := get(host)
			return answer.ips, answer.err
		},
		lookup: func(host string) ([]net.IP, error) {
			answer := get(host)
			if len(answer.fallback) > 0 {
				return answer.fallback, nil
			}
			return answer.ips, answer.err
		},
	}
}
