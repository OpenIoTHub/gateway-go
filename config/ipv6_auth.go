package config

import (
	"crypto/subtle"
	"sync"
	"time"
)

const (
	ipv6AuthMaxSlots = 8
	ipv6AuthTTL      = 30 * time.Second
)

type ipv6AuthEntry struct {
	clientToken string
	gwToken     string
	expiresAt   time.Time
}

var ipv6AuthCache struct {
	mu      sync.Mutex
	entries []ipv6AuthEntry
	nowFn   func() time.Time
}

func ipv6AuthNow() time.Time {
	if ipv6AuthCache.nowFn != nil {
		return ipv6AuthCache.nowFn()
	}
	return time.Now()
}

// RegisterIPv6Auth stores a single-use (clientToken -> gwToken) entry valid for 30s (max 8 slots).
func RegisterIPv6Auth(clientToken, gwToken string) {
	if clientToken == "" || gwToken == "" {
		return
	}
	ipv6AuthCache.mu.Lock()
	defer ipv6AuthCache.mu.Unlock()

	now := ipv6AuthNow()
	pruneExpiredIPv6AuthLocked(now)

	for len(ipv6AuthCache.entries) >= ipv6AuthMaxSlots {
		ipv6AuthCache.entries = ipv6AuthCache.entries[1:]
	}
	ipv6AuthCache.entries = append(ipv6AuthCache.entries, ipv6AuthEntry{
		clientToken: clientToken,
		gwToken:     gwToken,
		expiresAt:   now.Add(ipv6AuthTTL),
	})
}

// ConsumeIPv6Auth verifies clientToken in constant time and removes the entry on first match.
func ConsumeIPv6Auth(clientToken string) (gwToken string, ok bool) {
	if clientToken == "" {
		return "", false
	}
	ipv6AuthCache.mu.Lock()
	defer ipv6AuthCache.mu.Unlock()

	now := ipv6AuthNow()
	pruneExpiredIPv6AuthLocked(now)

	matchIdx := -1
	for i, e := range ipv6AuthCache.entries {
		if len(e.clientToken) == len(clientToken) &&
			subtle.ConstantTimeCompare([]byte(e.clientToken), []byte(clientToken)) == 1 {
			if matchIdx == -1 {
				matchIdx = i
			}
		}
	}
	if matchIdx < 0 {
		return "", false
	}
	gwToken = ipv6AuthCache.entries[matchIdx].gwToken
	ipv6AuthCache.entries = append(ipv6AuthCache.entries[:matchIdx], ipv6AuthCache.entries[matchIdx+1:]...)
	return gwToken, true
}

// ClearIPv6AuthCache clears all pending IPv6 auth tokens (primarily for tests).
func ClearIPv6AuthCache() {
	ipv6AuthCache.mu.Lock()
	defer ipv6AuthCache.mu.Unlock()
	ipv6AuthCache.entries = nil
}

func pruneExpiredIPv6AuthLocked(now time.Time) {
	n := 0
	for _, e := range ipv6AuthCache.entries {
		if !now.After(e.expiresAt) {
			ipv6AuthCache.entries[n] = e
			n++
		}
	}
	ipv6AuthCache.entries = ipv6AuthCache.entries[:n]
}
