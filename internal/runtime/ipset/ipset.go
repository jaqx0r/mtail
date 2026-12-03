// Copyright 2026 The mtail Authors. All Rights Reserved.
// This file is available under the Apache license.

// Package ipset implements an immutable set of IPv4 and IPv6 addresses and
// networks, built for fast membership tests.
//
// All addresses and networks in a set are merged into sorted,
// non-overlapping ranges of integer keys: a uint32 for IPv4 and a pair of
// uint64 for IPv6.  A membership test is a binary search over those ranges,
// so it costs O(log n) in the number of ranges and allocates no memory.
//
// IPv4-mapped IPv6 addresses (::ffff:a.b.c.d) are treated as IPv4, both when
// building the set and when testing membership.
package ipset

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"unicode"
)

// u128 is an IPv6 address as a 128-bit big-endian integer.
type u128 struct{ hi, lo uint64 }

func compare128(a, b u128) int {
	switch {
	case a.hi < b.hi:
		return -1
	case a.hi > b.hi:
		return 1
	case a.lo < b.lo:
		return -1
	case a.lo > b.lo:
		return 1
	}
	return 0
}

// succ128 returns a+1, and false if a is the largest value.
func succ128(a u128) (u128, bool) {
	if a.lo != ^uint64(0) {
		return u128{a.hi, a.lo + 1}, true
	}
	if a.hi != ^uint64(0) {
		return u128{a.hi + 1, 0}, true
	}
	return a, false
}

func compare32(a, b uint32) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// succ32 returns a+1, and false if a is the largest value.
func succ32(a uint32) (uint32, bool) {
	return a + 1, a != ^uint32(0)
}

func key4(a netip.Addr) uint32 {
	b := a.As4()
	return binary.BigEndian.Uint32(b[:])
}

func key6(a netip.Addr) u128 {
	b := a.As16()
	return u128{binary.BigEndian.Uint64(b[:8]), binary.BigEndian.Uint64(b[8:])}
}

func addr4(k uint32) netip.Addr {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], k)
	return netip.AddrFrom4(b)
}

func addr6(k u128) netip.Addr {
	var b [16]byte
	binary.BigEndian.PutUint64(b[:8], k.hi)
	binary.BigEndian.PutUint64(b[8:], k.lo)
	return netip.AddrFrom16(b)
}

// span is an inclusive range of keys.
type span[K any] struct{ lo, hi K }

// merge sorts spans and coalesces overlapping and adjacent ones, returning
// the bounds of the resulting disjoint ranges in ascending order.
func merge[K any](spans []span[K], compare func(a, b K) int, succ func(K) (K, bool)) (lo, hi []K) {
	slices.SortFunc(spans, func(a, b span[K]) int { return compare(a.lo, b.lo) })
	for _, s := range spans {
		if n := len(lo); n > 0 {
			next, ok := succ(hi[n-1])
			// If the previous range ends at the largest key, it covers
			// everything after it too.
			if !ok || compare(s.lo, next) <= 0 {
				if compare(s.hi, hi[n-1]) > 0 {
					hi[n-1] = s.hi
				}
				continue
			}
		}
		lo = append(lo, s.lo)
		hi = append(hi, s.hi)
	}
	return slices.Clip(lo), slices.Clip(hi)
}

// IPSet is an immutable set of IP addresses.  The zero value is an empty set.
// An IPSet is safe for concurrent use.
type IPSet struct {
	lo4, hi4 []uint32 // Disjoint IPv4 ranges, sorted ascending.
	lo6, hi6 []u128   // Disjoint IPv6 ranges, sorted ascending.
}

// Parse builds an IPSet from a list of IP addresses and networks in CIDR
// notation, separated by commas and/or whitespace, for example
// "10.0.0.0/8, 192.168.1.15, 2001:db8::/32".  Host bits in a network are
// ignored, so "10.1.2.3/8" means 10.0.0.0/8.
func Parse(list string) (*IPSet, error) {
	items := strings.FieldsFunc(list, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	if len(items) == 0 {
		return nil, errors.New("empty list of IP addresses")
	}
	var spans4 []span[uint32]
	var spans6 []span[u128]
	for _, item := range items {
		p, err := parseItem(item)
		if err != nil {
			return nil, err
		}
		bits := p.Bits()
		if p.Addr().Is4() {
			lo := key4(p.Addr())
			spans4 = append(spans4, span[uint32]{lo, lo | ^uint32(0)>>bits})
			continue
		}
		lo := key6(p.Addr())
		host := u128{^uint64(0), ^uint64(0)}
		if bits >= 64 {
			host = u128{0, ^uint64(0) >> (bits - 64)}
		} else {
			host.hi >>= bits
		}
		spans6 = append(spans6, span[u128]{lo, u128{lo.hi | host.hi, lo.lo | host.lo}})
	}
	s := &IPSet{}
	s.lo4, s.hi4 = merge(spans4, compare32, succ32)
	s.lo6, s.hi6 = merge(spans6, compare128, succ128)
	return s, nil
}

// parseItem parses one address or network into a masked prefix.
func parseItem(item string) (netip.Prefix, error) {
	var p netip.Prefix
	if strings.Contains(item, "/") {
		var err error
		if p, err = netip.ParsePrefix(item); err != nil {
			return netip.Prefix{}, fmt.Errorf("invalid IP network %q: %w", item, err)
		}
	} else {
		a, err := netip.ParseAddr(item)
		if err != nil {
			return netip.Prefix{}, fmt.Errorf("invalid IP address %q: %w", item, err)
		}
		if a.Zone() != "" {
			return netip.Prefix{}, fmt.Errorf("invalid IP address %q: zones are not supported", item)
		}
		p = netip.PrefixFrom(a, a.BitLen())
	}
	// Store IPv4-mapped IPv6 networks as IPv4, as Contains unmaps addresses
	// before searching.
	if p.Addr().Is4In6() && p.Bits() >= 96 {
		p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
	}
	return p.Masked(), nil
}

// Contains reports whether addr is in the set.  IPv4-mapped IPv6 addresses
// are tested as IPv4, and any IPv6 zone is ignored.
func (s *IPSet) Contains(addr netip.Addr) bool {
	addr = addr.Unmap()
	switch {
	case addr.Is4():
		return s.contains4(key4(addr))
	case addr.Is6():
		return s.contains6(key6(addr))
	}
	return false
}

// ContainsString reports whether the address written in str is in the set.
// str may carry a prefix length, as in "10.1.2.3/8"; only the address is
// tested, and the prefix length is ignored once it has been checked to be
// valid.  It returns false if str is not a valid IP address or prefix.
// Dotted-quad IPv4 addresses take a fast path that skips netip.ParseAddr.
func (s *IPSet) ContainsString(str string) bool {
	if k, ok := parseIPv4(str); ok {
		return s.contains4(k)
	}
	if strings.IndexByte(str, '/') >= 0 {
		p, err := netip.ParsePrefix(str)
		return err == nil && s.Contains(p.Addr())
	}
	addr, err := netip.ParseAddr(str)
	return err == nil && s.Contains(addr)
}

func (s *IPSet) contains4(k uint32) bool {
	// Find the first range starting after k; the range before it is the
	// only one that can contain k.
	i, j := 0, len(s.lo4)
	for i < j {
		h := int(uint(i+j) >> 1)
		if s.lo4[h] <= k {
			i = h + 1
		} else {
			j = h
		}
	}
	return i > 0 && k <= s.hi4[i-1]
}

func (s *IPSet) contains6(k u128) bool {
	i, j := 0, len(s.lo6)
	for i < j {
		h := int(uint(i+j) >> 1)
		if compare128(s.lo6[h], k) <= 0 {
			i = h + 1
		} else {
			j = h
		}
	}
	return i > 0 && compare128(k, s.hi6[i-1]) <= 0
}

// String returns the merged ranges of the set, for debugging.
func (s *IPSet) String() string {
	var parts []string
	for i := range s.lo4 {
		parts = append(parts, formatRange(addr4(s.lo4[i]), addr4(s.hi4[i])))
	}
	for i := range s.lo6 {
		parts = append(parts, formatRange(addr6(s.lo6[i]), addr6(s.hi6[i])))
	}
	return strings.Join(parts, ", ")
}

func formatRange(lo, hi netip.Addr) string {
	if lo == hi {
		return lo.String()
	}
	return lo.String() + "-" + hi.String()
}

// parseIPv4 parses a dotted-quad IPv4 address into a key.  It accepts
// exactly the IPv4 addresses that netip.ParseAddr accepts: four decimal
// fields of 0-255 without leading zeros.
func parseIPv4(s string) (uint32, bool) {
	var ip, field uint32
	dots, digits := 0, 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '.' {
			if digits == 0 || dots == 3 {
				return 0, false
			}
			ip = ip<<8 | field
			field, digits = 0, 0
			dots++
			continue
		}
		if c < '0' || c > '9' || digits == 3 || (digits == 1 && field == 0) {
			return 0, false
		}
		field = field*10 + uint32(c-'0')
		if field > 255 {
			return 0, false
		}
		digits++
	}
	if dots != 3 || digits == 0 {
		return 0, false
	}
	return ip<<8 | field, true
}
