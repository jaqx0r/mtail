// Copyright 2026 The mtail Authors. All Rights Reserved.
// This file is available under the Apache license.

package ipset

import (
	"math/rand/v2"
	"net/netip"
	"strings"
	"testing"

	"github.com/jaqx0r/mtail/internal/testutil"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name string
		list string
		want string // String() of the merged set
	}{
		{"single ipv4", "192.168.1.15", "192.168.1.15"},
		{"ipv4 network", "10.0.0.0/8", "10.0.0.0-10.255.255.255"},
		{"host bits are masked", "10.1.2.3/8", "10.0.0.0-10.255.255.255"},
		{"sorted", "10.0.0.3, 10.0.0.1/32, 1.1.1.1", "1.1.1.1, 10.0.0.1, 10.0.0.3"},
		{"duplicates", "1.1.1.1, 1.1.1.1", "1.1.1.1"},
		{"nested", "10.0.0.0/8, 10.1.0.0/16, 10.200.0.0/9", "10.0.0.0-10.255.255.255"},
		{"nested listed first", "10.1.0.0/16, 10.0.0.0/8", "10.0.0.0-10.255.255.255"},
		{"adjacent", "10.0.0.0/25, 10.0.0.128/25", "10.0.0.0-10.0.0.255"},
		{"adjacent single", "10.0.0.1, 10.0.0.2, 10.0.0.4", "10.0.0.1-10.0.0.2, 10.0.0.4"},
		{"whole ipv4 space", "0.0.0.0/0, 1.2.3.4", "0.0.0.0-255.255.255.255"},
		{"top of ipv4 space", "255.255.255.255, 255.255.255.254", "255.255.255.254-255.255.255.255"},
		{"ipv4-mapped address", "::ffff:10.0.0.1", "10.0.0.1"},
		{"ipv4-mapped network", "::ffff:10.0.0.0/104", "10.0.0.0-10.255.255.255"},
		{"single ipv6", "2001:db8::1", "2001:db8::1"},
		{"ipv6 network", "2001:db8::/32", "2001:db8::-2001:db8:ffff:ffff:ffff:ffff:ffff:ffff"},
		{"ipv6 network over 64 bits", "2001:db8::/120", "2001:db8::-2001:db8::ff"},
		{"ipv6 adjacent across 64 bits", "::ffff:ffff:ffff:ffff, ::1:0:0:0:0", "::ffff:ffff:ffff:ffff-0:0:0:1::"},
		{"whole ipv6 space", "::/0, 2001:db8::1", "::-ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff"},
		{"mixed families", "2001:db8::1, 10.0.0.1", "10.0.0.1, 2001:db8::1"},
		{"separators", " 10.0.0.1,10.0.0.3 ,\n\t10.0.0.5 ", "10.0.0.1, 10.0.0.3, 10.0.0.5"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Parse(tc.list)
			testutil.FatalIfErr(t, err)
			testutil.ExpectNoDiff(t, tc.want, s.String())
		})
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		name string
		list string
		want string
	}{
		{"empty", "", "empty list of IP addresses"},
		{"only separators", " , ,\n", "empty list of IP addresses"},
		{"short address", "10.0.0.1, 1.2.3", `invalid IP address "1.2.3": ParseAddr("1.2.3"): IPv4 address too short`},
		{"not an address", "foo", `invalid IP address "foo": ParseAddr("foo"): unable to parse IP`},
		{"bad prefix length", "10.0.0.0/33", `invalid IP network "10.0.0.0/33": netip.ParsePrefix("10.0.0.0/33"): prefix length out of range`},
		{"zone", "fe80::1%eth0", `invalid IP address "fe80::1%eth0": zones are not supported`},
		{"range syntax", "10.0.0.1-10.0.0.5", `invalid IP address "10.0.0.1-10.0.0.5": ParseAddr("10.0.0.1-10.0.0.5"): unexpected character (at "-10.0.0.5")`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(tc.list)
			if err == nil {
				t.Fatalf("Parse(%q) succeeded, want error", tc.list)
			}
			testutil.ExpectNoDiff(t, tc.want, err.Error())
		})
	}
}

func TestContainsString(t *testing.T) {
	const list = "10.0.0.0/8, 192.168.1.15, 2001:db8::/32, fe80::/10"
	s, err := Parse(list)
	testutil.FatalIfErr(t, err)
	tests := []struct {
		addr string
		want bool
	}{
		{"10.0.0.0", true},
		{"10.1.2.3", true},
		{"10.255.255.255", true},
		{"9.255.255.255", false},
		{"11.0.0.0", false},
		{"192.168.1.15", true},
		{"192.168.1.14", false},
		{"192.168.1.16", false},
		{"0.0.0.0", false},
		{"255.255.255.255", false},
		{"::ffff:10.0.0.1", true},
		{"::ffff:11.0.0.1", false},
		{"2001:db8::", true},
		{"2001:db8:ffff:ffff:ffff:ffff:ffff:ffff", true},
		{"2001:db9::", false},
		{"2001:db7:ffff:ffff:ffff:ffff:ffff:ffff", false},
		{"fe80::1%eth0", true},
		{"::", false},
		{"", false},
		{"not an ip", false},
		{"10.0.0.1 ", false},
		{" 10.0.0.1", false},
		{"010.0.0.1", false},
		{"10.0.0.256", false},
		{"10.0.0", false},
		{"10.0.0.1.1", false},
		{"[2001:db8::1]", false},
		// A prefix length on the address is ignored: only the address is
		// tested, not the network it names.
		{"10.1.2.3/8", true},
		{"192.168.1.15/32", true},
		{"192.168.1.15/24", true},
		{"192.168.1.15/0", true},
		{"192.168.1.14/24", false},
		{"11.0.0.0/7", false},
		{"2001:db8::1/64", true},
		{"2001:db9::1/16", false},
		{"::ffff:10.0.0.1/104", true},
		{"192.168.1.15/33", false},
		{"192.168.1.15/08", false},
		{"192.168.1.15/", false},
		{"192.168.1.15/24/24", false},
		{"/24", false},
		{"fe80::1%eth0/64", false},
	}
	for _, tc := range tests {
		t.Run(tc.addr, func(t *testing.T) {
			testutil.ExpectNoDiff(t, tc.want, s.ContainsString(tc.addr))
		})
	}
}

func TestEmptySet(t *testing.T) {
	var s IPSet
	for _, tc := range []struct {
		name string
		got  func() bool
	}{
		{"ContainsString(10.0.0.1)", func() bool { return s.ContainsString("10.0.0.1") }},
		{"ContainsString(::1)", func() bool { return s.ContainsString("::1") }},
		{"Contains(invalid)", func() bool { return s.Contains(netip.Addr{}) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testutil.ExpectNoDiff(t, false, tc.got())
		})
	}
}

// randomPrefixes returns n random prefixes of the given family, biased
// towards long prefixes as in typical block lists.
func randomPrefixes(r *rand.Rand, n int, v6 bool) []netip.Prefix {
	ps := make([]netip.Prefix, n)
	for i := range ps {
		var a netip.Addr
		var bits int
		if v6 {
			var b [16]byte
			for j := range b {
				b[j] = byte(r.Uint32())
			}
			// Keep addresses in a small corner of the space so that
			// networks nest and touch often.
			b[0], b[1] = 0x20, 0x01
			a, bits = netip.AddrFrom16(b), 24+r.IntN(105)
		} else {
			a, bits = addr4(r.Uint32()&0x0fffffff), 12+r.IntN(21)
		}
		if r.IntN(2) == 0 {
			bits = a.BitLen()
		}
		ps[i] = netip.PrefixFrom(a, bits).Masked()
	}
	return ps
}

// randomAddrIn returns a random address inside p.
func randomAddrIn(r *rand.Rand, p netip.Prefix) netip.Addr {
	b := p.Masked().Addr().AsSlice()
	for i := range b {
		networkBits := min(max(p.Bits()-8*i, 0), 8)
		b[i] |= byte(r.Uint32()) & (0xff >> networkBits)
	}
	a, _ := netip.AddrFromSlice(b)
	return a
}

// TestContainsMatchesNetip cross-checks Contains against a linear scan with
// netip.Prefix.Contains over random sets and addresses.
func TestContainsMatchesNetip(t *testing.T) {
	for _, tc := range []struct {
		name string
		v6   bool
		n    int
	}{
		{"ipv4 small", false, 10},
		{"ipv4 large", false, 2000},
		{"ipv6 small", true, 10},
		{"ipv6 large", true, 2000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := rand.New(rand.NewPCG(1, uint64(tc.n)))
			ps := randomPrefixes(r, tc.n, tc.v6)
			strs := make([]string, len(ps))
			for i, p := range ps {
				strs[i] = p.String()
			}
			s, err := Parse(strings.Join(strs, ","))
			testutil.FatalIfErr(t, err)
			hits := 0
			for i := 0; i < 20000; i++ {
				a := randomAddrIn(r, ps[r.IntN(len(ps))])
				if i%2 == 1 {
					a = randomAddrIn(r, netip.PrefixFrom(a, 4).Masked())
				}
				want := false
				for _, p := range ps {
					if p.Contains(a) {
						want = true
						break
					}
				}
				if want {
					hits++
				}
				if got := s.Contains(a); got != want {
					t.Fatalf("Contains(%s) = %v, want %v", a, got, want)
				}
				if got := s.ContainsString(a.String()); got != want {
					t.Fatalf("ContainsString(%q) = %v, want %v", a, got, want)
				}
				withBits := netip.PrefixFrom(a, r.IntN(a.BitLen()+1)).String()
				if got := s.ContainsString(withBits); got != want {
					t.Fatalf("ContainsString(%q) = %v, want %v", withBits, got, want)
				}
			}
			if hits == 0 || hits == 20000 {
				t.Fatalf("test data is degenerate: %d of 20000 addresses are in the set", hits)
			}
		})
	}
}

func TestParseIPv4MatchesNetip(t *testing.T) {
	in := []string{
		"1.2.3.4", "0.0.0.0", "255.255.255.255", "256.1.1.1", "1.2.3", "1.2.3.4.5",
		"01.2.3.4", "1.00.3.4", "1.2.3.04", "1..2.3", "", ".1.2.3", "1.2.3.", "a.b.c.d",
		"1.2.3.4 ", " 1.2.3.4", "1000.1.1.1", "::1", "::ffff:1.2.3.4", "1.2.3.4%eth0", "1.2.3.-4",
	}
	r := rand.New(rand.NewPCG(7, 7))
	for range 10000 {
		in = append(in, addr4(r.Uint32()).String())
	}
	for _, s := range in {
		a, err := netip.ParseAddr(s)
		wantOK := err == nil && a.Is4()
		got, ok := parseIPv4(s)
		if ok != wantOK || (ok && got != key4(a)) {
			t.Errorf("parseIPv4(%q) = %v, %v; netip.ParseAddr gives %v, %v", s, got, ok, a, err)
		}
	}
}

func BenchmarkContainsString(b *testing.B) {
	for _, tc := range []struct {
		name string
		v6   bool
	}{{"ipv4", false}, {"ipv6", true}} {
		r := rand.New(rand.NewPCG(1, 1))
		ps := randomPrefixes(r, 100000, tc.v6)
		strs := make([]string, len(ps))
		for i, p := range ps {
			strs[i] = p.String()
		}
		s, err := Parse(strings.Join(strs, ","))
		testutil.FatalIfErr(b, err)
		probes := make([]string, 1<<12)
		for i := range probes {
			probes[i] = randomAddrIn(r, ps[r.IntN(len(ps))]).String()
		}
		b.Run(tc.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				s.ContainsString(probes[i&(len(probes)-1)])
			}
		})
	}
}
