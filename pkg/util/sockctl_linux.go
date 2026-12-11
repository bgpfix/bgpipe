//go:build linux

package util

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// isDualStack reports whether an AF_INET6 socket also accepts IPv4 (IPV6_V6ONLY == 0).
func isDualStack(fd int) bool {
	v6only, err := unix.GetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_V6ONLY)
	return err == nil && v6only == 0
}

// TcpMd5 returns a control func installing the TCP-MD5 signature password.
func TcpMd5(md5pass string) ControlFunc {
	if len(md5pass) == 0 {
		return nil
	}
	return func(network, address string, c syscall.RawConn) error {
		var key [80]byte
		if len(md5pass) > len(key) {
			return fmt.Errorf("TCP-MD5 password too long: %d > %d bytes", len(md5pass), len(key))
		}
		l := copy(key[:], md5pass)
		v6 := isV6(network, address)
		sig := unix.TCPMD5Sig{
			Flags:     unix.TCP_MD5SIG_FLAG_PREFIX,
			Prefixlen: 0,
			Keylen:    uint16(l),
			Key:       key,
		}
		if v6 {
			sig.Addr.Family = unix.AF_INET6
		} else {
			sig.Addr.Family = unix.AF_INET
		}

		var err error
		if cerr := c.Control(func(fd uintptr) {
			b := *(*[unsafe.Sizeof(sig)]byte)(unsafe.Pointer(&sig))
			err = unix.SetsockoptString(int(fd), unix.IPPROTO_TCP, unix.TCP_MD5SIG_EXT, string(b[:]))
			if err == nil && v6 && isDualStack(int(fd)) {
				// Dual-stack AF_INET6 socket accepts IPv4 peers too: also install an AF_INET
				// wildcard key via the IPv4-mapped ::ffff:0.0.0.0/0 address (Linux tcp_v6_parse_md5_keys).
				sig4 := sig
				sa6 := (*unix.RawSockaddrInet6)(unsafe.Pointer(&sig4.Addr))
				sa6.Addr = [16]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff, 0, 0, 0, 0}
				b4 := *(*[unsafe.Sizeof(sig4)]byte)(unsafe.Pointer(&sig4))
				err = unix.SetsockoptString(int(fd), unix.IPPROTO_TCP, unix.TCP_MD5SIG_EXT, string(b4[:]))
			}
		}); cerr != nil {
			return cerr
		}
		return err
	}
}

// Transparent returns a control func enabling IP_TRANSPARENT (Linux TPROXY):
// it lets a listener accept connections destined to a foreign address, and a
// dialer bind to (spoof) a non-local source address.
func Transparent() ControlFunc {
	return func(network, address string, c syscall.RawConn) error {
		v6 := isV6(network, address)
		var err error
		if cerr := c.Control(func(fd uintptr) {
			if v6 {
				err = unix.SetsockoptInt(int(fd), unix.SOL_IPV6, unix.IPV6_TRANSPARENT, 1)
				if err == nil && isDualStack(int(fd)) {
					err = unix.SetsockoptInt(int(fd), unix.SOL_IP, unix.IP_TRANSPARENT, 1)
				}
			} else {
				err = unix.SetsockoptInt(int(fd), unix.SOL_IP, unix.IP_TRANSPARENT, 1)
			}
		}); cerr != nil {
			return cerr
		}
		return err
	}
}

// Ttl returns a control func setting the outgoing IP TTL / hop limit
// (0 leaves the kernel default; 255 satisfies GTSM / RFC 5082).
func Ttl(ttl int) ControlFunc {
	if ttl <= 0 {
		return nil
	}
	return func(network, address string, c syscall.RawConn) error {
		v6 := isV6(network, address)
		var err error
		if cerr := c.Control(func(fd uintptr) {
			if v6 {
				err = unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_UNICAST_HOPS, ttl)
				if err == nil && isDualStack(int(fd)) {
					err = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_TTL, ttl)
				}
			} else {
				err = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_TTL, ttl)
			}
		}); cerr != nil {
			return cerr
		}
		return err
	}
}
