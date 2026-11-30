package datasourceservice

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"
)

// connectionTestTimeout bounds each phase (network, auth, access) of a connection test.
const connectionTestTimeout = 10 * time.Second

// portFromParam resolves a datasource port from a stored parameter, which may be a string,
// a JSON number (float64) or an int. It returns defaultPort when the value is absent, empty
// or of an unsupported type.
func portFromParam(raw any, defaultPort string) string {
	switch v := raw.(type) {
	case string:
		if v != "" {
			return v
		}
	case float64:
		return strconv.Itoa(int(v))
	case int:
		return strconv.Itoa(v)
	}

	return defaultPort
}

// dialTCP opens a TCP connection to host:port, bounded by timeout and ctx. A failed dial is
// returned as a network *ConnectionCheckError. The caller owns the returned connection.
func dialTCP(ctx context.Context, host, port string, timeout time.Duration) (net.Conn, *ConnectionCheckError) {
	addr := net.JoinHostPort(host, port)

	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dialer := &net.Dialer{Timeout: timeout}

	conn, err := dialer.DialContext(dialCtx, "tcp", addr)
	if err != nil {
		return nil, &ConnectionCheckError{
			CheckType: ConnectionCheckNetwork,
			Message:   fmt.Sprintf("TCP dial %s failed: %v", addr, err),
		}
	}

	return conn, nil
}

// runWithTimeout runs fn in a goroutine and returns its result, or a timeout error if fn does
// not return within timeout or ctx is done first.
func runWithTimeout[T any](ctx context.Context, timeout time.Duration, fn func() (T, error), cleanup func(T)) (T, error) {
	type outcome struct {
		val T
		err error
	}

	stepCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	done := make(chan outcome, 1)

	go func() {
		val, err := fn()
		done <- outcome{val: val, err: err}
	}()

	select {
	case o := <-done:
		return o.val, o.err
	case <-stepCtx.Done():
		if cleanup != nil {
			go func() {
				if o := <-done; o.err == nil {
					cleanup(o.val)
				}
			}()
		}

		var zero T

		return zero, fmt.Errorf("timed out after %v: %w", timeout, stepCtx.Err())
	}
}
