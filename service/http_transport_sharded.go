package service

import (
	"crypto/tls"
	"hash/maphash"
	"net/http"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

const shardOriginCounterBuckets = 256

// shardedRoundTripper fans requests for each origin across N independent
// transports so each origin can keep N reusable HTTP/2 connections.
type shardedRoundTripper struct {
	shards   []http.RoundTripper
	n        uint32
	policy   HTTPTransportPolicy
	seed     maphash.Seed
	counters [shardOriginCounterBuckets]atomic.Uint32
}

func newShardedRoundTripper(policy HTTPTransportPolicy, factory func() *http.Transport) *shardedRoundTripper {
	n := max(policy.Shards, 1)
	shards := make([]http.RoundTripper, n)
	for i := 0; i < n; i++ {
		transport := factory()
		transport.MaxIdleConns = max(1, transport.MaxIdleConns/n)
		transport.MaxIdleConnsPerHost = max(1, transport.MaxIdleConnsPerHost/n)
		shards[i] = transport
	}
	return &shardedRoundTripper{
		shards: shards,
		n:      uint32(n),
		policy: policy,
		seed:   maphash.MakeSeed(),
	}
}

func shardOriginCounterIndex(seed maphash.Seed, req *http.Request) uint32 {
	var hash maphash.Hash
	hash.SetSeed(seed)
	if req != nil && req.URL != nil {
		for i := 0; i < len(req.URL.Scheme); i++ {
			character := req.URL.Scheme[i]
			if character >= 'A' && character <= 'Z' {
				character += 'a' - 'A'
			}
			hash.WriteByte(character)
		}
		hash.WriteByte(0)
		hash.WriteString(req.URL.Host)
	}
	return uint32(hash.Sum64() & (shardOriginCounterBuckets - 1))
}

func (s *shardedRoundTripper) pickShard(req *http.Request) uint32 {
	if s.n <= 1 {
		return 0
	}
	index := shardOriginCounterIndex(s.seed, req)
	// shortcut: 哈希桶冲突的 origin 共用计数器；观测到分片客户端 origin 数接近桶数时再提高桶数。
	return (s.counters[index].Add(1) - 1) % s.n
}

func (s *shardedRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	idx := s.pickShard(req)
	resp, err := s.shards[idx].RoundTrip(req)
	if common.DebugEnabled {
		proto := ""
		if resp != nil {
			proto = resp.Proto
		}
		host := ""
		if req != nil && req.URL != nil {
			host = req.URL.Host
		}
		logger.LogDebug(
			req.Context(),
			"http transport: host=%s protocol=%s shard=%d/%d policy=%s negotiated=%s",
			host,
			s.policy.Protocol,
			idx,
			s.n,
			s.policy.cacheKeyPart(),
			proto,
		)
	}
	return resp, err
}

func (s *shardedRoundTripper) CloseIdleConnections() {
	for _, shard := range s.shards {
		closeIdleConnections(shard)
	}
}

func closeIdleConnections(rt http.RoundTripper) {
	type idleCloser interface {
		CloseIdleConnections()
	}
	if closer, ok := rt.(idleCloser); ok {
		closer.CloseIdleConnections()
	}
}

// applyHTTP1Force disables automatic HTTP/2 on a never-used transport.
// ForceAttemptHTTP2=false alone is insufficient; a non-nil empty TLSNextProto
// map prevents net/http from wiring HTTP/2.
func applyHTTP1Force(transport *http.Transport) {
	if transport == nil {
		return
	}
	transport.ForceAttemptHTTP2 = false
	transport.DisableKeepAlives = false
	transport.TLSNextProto = make(map[string]func(authority string, c *tls.Conn) http.RoundTripper)
	if transport.TLSClientConfig != nil {
		cfg := transport.TLSClientConfig.Clone()
		cfg.NextProtos = nil
		transport.TLSClientConfig = cfg
	}
}

func applyHTTPTransportPolicy(transport *http.Transport, policy HTTPTransportPolicy) {
	if transport == nil {
		return
	}
	if policy.Protocol == dto.HTTPProtocolHTTP1 {
		applyHTTP1Force(transport)
		return
	}
	transport.ForceAttemptHTTP2 = true
	transport.DisableKeepAlives = false
}
