package datasourceservice

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	mapepire "github.com/Mapepire-IBMi/mapepire-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// closedPort returns a loopback port with nothing listening on it.
func closedPort(t *testing.T) string {
	t.Helper()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	_ = l.Close()

	return port
}

// asCheckError asserts err is a *ConnectionCheckError of the expected type and returns it.
func asCheckError(t *testing.T, err error, want ConnectionCheckType) *ConnectionCheckError {
	t.Helper()

	var cce *ConnectionCheckError
	if !errors.As(err, &cce) {
		t.Fatalf("expected *ConnectionCheckError, got %T: %v", err, err)
	}
	if cce.CheckType != want {
		t.Fatalf("CheckType = %q, want %q (message: %s)", cce.CheckType, want, cce.Message)
	}

	return cce
}

func TestPortFromParam(t *testing.T) {
	tests := []struct {
		name string
		raw  any
		want string
	}{
		{"absent", nil, "8076"},
		{"empty string", "", "8076"},
		{"string", "9000", "9000"},
		{"json number", float64(9001), "9001"},
		{"int", 9002, "9002"},
		{"unsupported type", true, "8076"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := portFromParam(tt.raw, db2ForIDefaultPort); got != tt.want {
				t.Errorf("portFromParam(%v) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

func TestDialTCP_ConnectionRefused(t *testing.T) {
	_, err := dialTCP(context.Background(), "127.0.0.1", closedPort(t), time.Second)
	cce := asCheckError(t, err, ConnectionCheckNetwork)
	if cce.Message == "" {
		t.Error("expected a non-empty message")
	}
}

func TestDialTCP_Success(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = l.Close() }()

	_, port, _ := net.SplitHostPort(l.Addr().String())

	conn, dialErr := dialTCP(context.Background(), "127.0.0.1", port, time.Second)
	if dialErr != nil {
		t.Fatalf("dialTCP: %v", dialErr)
	}
	_ = conn.Close()
}

func TestRunWithTimeout_ReturnsResult(t *testing.T) {
	val, err := runWithTimeout(context.Background(), time.Second, func() (int, error) {
		return 7, nil
	}, nil)
	if err != nil || val != 7 {
		t.Fatalf("got (%d, %v), want (7, nil)", val, err)
	}
}

func TestRunWithTimeout_PropagatesFnError(t *testing.T) {
	want := errors.New("boom")

	_, err := runWithTimeout(context.Background(), time.Second, func() (struct{}, error) {
		return struct{}{}, want
	}, nil)
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func TestRunWithTimeout_TimeoutRunsCleanupOnLateSuccess(t *testing.T) {
	release := make(chan struct{})
	var cleaned atomic.Bool

	_, err := runWithTimeout(context.Background(), 20*time.Millisecond, func() (string, error) {
		<-release

		return "late", nil
	}, func(string) { cleaned.Store(true) })
	if err == nil {
		t.Fatal("expected timeout error")
	}

	close(release)
	assertEventually(t, cleaned.Load, "cleanup was not called for late successful result")
}

func TestRunWithTimeout_TimeoutSkipsCleanupOnLateError(t *testing.T) {
	release := make(chan struct{})
	var cleaned atomic.Bool

	_, err := runWithTimeout(context.Background(), 20*time.Millisecond, func() (string, error) {
		<-release

		return "", errors.New("late failure")
	}, func(string) { cleaned.Store(true) })
	if err == nil {
		t.Fatal("expected timeout error")
	}

	close(release)
	time.Sleep(50 * time.Millisecond)
	if cleaned.Load() {
		t.Error("cleanup must not run for a late failed result")
	}
}

func TestRunWithTimeout_ParentContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	release := make(chan struct{})
	defer close(release)

	_, err := runWithTimeout(ctx, time.Second, func() (struct{}, error) {
		<-release

		return struct{}{}, nil
	}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want wrapped context.Canceled", err)
	}
}

func TestDb2ForITester_NetworkRefused(t *testing.T) {
	tester := NewDb2ForITester()

	err := tester.TestConnection(context.Background(), map[string]any{
		"host":     "127.0.0.1",
		"port":     closedPort(t),
		"schema":   "APPLIB",
		"username": "user",
		"password": "pw",
	})
	asCheckError(t, err, ConnectionCheckNetwork)
}

func TestDb2ForITester_InvalidCertificatePEM(t *testing.T) {
	tester := NewDb2ForITester()

	err := tester.TestConnection(context.Background(), map[string]any{
		"host":        "127.0.0.1",
		"port":        closedPort(t),
		"certificate": "not a pem certificate",
	})
	asCheckError(t, err, ConnectionCheckAuth)
}

func TestDb2ForITester_UntrustedCertificateIsNetworkError(t *testing.T) {
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}

	tester := NewDb2ForITester()

	err = tester.TestConnection(context.Background(), map[string]any{
		"host":     "127.0.0.1",
		"port":     u.Port(),
		"schema":   "APPLIB",
		"username": "user",
		"password": "pw",
	})
	cce := asCheckError(t, err, ConnectionCheckNetwork)
	if cce.Message == "" {
		t.Error("expected a TLS handshake message")
	}
}

func TestDb2ForITester_NetworkTimeoutWhenDaemonSilent(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = l.Close() }()

	// Accept connections and never respond, simulating a daemon that stalls the handshake.
	// Accepted connections are sent on a channel so the test goroutine owns them.
	accepted := make(chan net.Conn, 8)
	go func() {
		for {
			c, acceptErr := l.Accept()
			if acceptErr != nil {
				close(accepted)

				return
			}
			accepted <- c
		}
	}()
	defer func() {
		_ = l.Close()
		for c := range accepted {
			_ = c.Close()
		}
	}()

	_, port, _ := net.SplitHostPort(l.Addr().String())

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	err = NewDb2ForITester().TestConnection(ctx, map[string]any{
		"host":                      "127.0.0.1",
		"port":                      port,
		"schema":                    "APPLIB",
		"username":                  "user",
		"password":                  "pw",
		"allow_insecure_connection": true,
	})
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected an error for a silent daemon")
	}
	if elapsed > 5*time.Second {
		t.Errorf("TestConnection took %v; the timeout did not bound it", elapsed)
	}
	cce := asCheckError(t, err, ConnectionCheckNetwork)
	t.Logf("silent daemon -> %s after %v", cce.Message, elapsed)
}

func assertEventually(t *testing.T, cond func() bool, msg string) {
	t.Helper()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal(msg)
}

func TestConvertMapepireRows(t *testing.T) {
	rawJSON := `[
		{"TABLE_NAME": "ORDERS", "ORDINAL_POSITION": 1},
		{"TABLE_NAME": "CUSTOMERS", "ORDINAL_POSITION": 2}
	]`

	var rawRows []map[string]mapepire.ColumnData
	err := json.Unmarshal([]byte(rawJSON), &rawRows)
	require.NoError(t, err)
	require.Len(t, rawRows, 2)

	rows := convertMapepireRows(rawRows)
	require.Len(t, rows, 2)

	assert.Equal(t, "ORDERS", rows[0]["TABLE_NAME"])
	assert.Equal(t, float64(1), rows[0]["ORDINAL_POSITION"])
	assert.Equal(t, "CUSTOMERS", rows[1]["TABLE_NAME"])
	assert.Equal(t, float64(2), rows[1]["ORDINAL_POSITION"])

	assert.Equal(t, "ORDERS", extractString(rows[0], "TABLE_NAME"))
	assert.Equal(t, "CUSTOMERS", extractString(rows[1], "TABLE_NAME"))
}
