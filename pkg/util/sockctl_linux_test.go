//go:build linux

package util

import (
	"context"
	"net"
	"testing"

	"golang.org/x/sys/unix"
)

// TestTtlControl verifies Ttl actually sets IP_TTL on a real socket (no root needed).
func TestTtlControl(t *testing.T) {
	lc := net.ListenConfig{Control: Ttl(55)}
	l, err := lc.Listen(context.Background(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	rc, err := l.(*net.TCPListener).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}

	var got int
	var gerr error
	rc.Control(func(fd uintptr) {
		got, gerr = unix.GetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_TTL)
	})
	if gerr != nil {
		t.Fatal(gerr)
	}
	if got != 55 {
		t.Fatalf("IP_TTL = %d, want 55", got)
	}
}

// TestNoMPTCP verifies listeners are plain TCP, not MPTCP (see godebug in go.mod).
func TestNoMPTCP(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	rc, err := l.(*net.TCPListener).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}

	var got int
	var gerr error
	rc.Control(func(fd uintptr) {
		got, gerr = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_PROTOCOL)
	})
	if gerr != nil {
		t.Fatal(gerr)
	}
	if got != unix.IPPROTO_TCP {
		t.Fatalf("SO_PROTOCOL = %d, want %d (TCP)", got, unix.IPPROTO_TCP)
	}
}

// TestTtlDualStack verifies Ttl sets both IPV6_UNICAST_HOPS and IP_TTL on a dual-stack listener.
func TestTtlDualStack(t *testing.T) {
	lc := net.ListenConfig{Control: Ttl(55)}
	l, err := lc.Listen(context.Background(), "tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if l.Addr().(*net.TCPAddr).IP.To4() != nil {
		t.Skip("no IPv6 on this host")
	}

	rc, err := l.(*net.TCPListener).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}

	var v6only, hops, ttl int
	var gerr error
	if cerr := rc.Control(func(fd uintptr) {
		v6only, _ = unix.GetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_V6ONLY)
		hops, gerr = unix.GetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_UNICAST_HOPS)
		if gerr == nil && v6only == 0 {
			ttl, gerr = unix.GetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_TTL)
		}
	}); cerr != nil {
		t.Fatal(cerr)
	}
	if gerr != nil {
		t.Fatal(gerr)
	}
	if hops != 55 {
		t.Fatalf("IPV6_UNICAST_HOPS = %d, want 55", hops)
	}
	if v6only == 0 && ttl != 55 {
		t.Fatalf("IP_TTL on dual-stack listener = %d, want 55", ttl)
	}
}
