package core

import (
	"net"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPprofStop is a regression test for the standalone --pprof server
// leaking its listener: a second Run() on the same address must not fail
// with "address already in use" after stopHTTP().
func TestPprofStop(t *testing.T) {
	// pick a free port
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	for i := range 2 {
		b := NewBgpipe("test")
		b.K.Set("pprof", addr)
		require.NoError(t, b.configureHTTP(), "run %d", i)
		b.stopHTTP()
	}
}

func TestRedactFlagsAndArgs(t *testing.T) {
	got := redactFlags([]string{"--md5", "s3cr3t", "--auth=user:pass", "--header", "Authorization: Bearer tok", "--port", "179"})
	require.Equal(t, []string{"--md5", "REDACTED", "--auth=REDACTED", "--header", "REDACTED", "--port", "179"}, got)

	require.Equal(t, "wss://user:xxxxx@example.com/ws", redactArg("wss://user:supersecret@example.com/ws"))
	require.Equal(t, ":179", redactArg(":179"))
}
