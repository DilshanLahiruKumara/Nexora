package engine

import (
	"context"
	"errors"
	"io"
	"net"
)

var ErrWaitingNetwork = errors.New("waiting for network connectivity")

// Leave protocol errors, quota exhaustion and explicit cancellation to the
// normal failure or pause paths.
func IsTransientNetworkError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var dns *net.DNSError
	var op *net.OpError
	var timeout net.Error
	return errors.Is(err, ErrWaitingNetwork) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) ||
		errors.As(err, &dns) || errors.As(err, &op) && (op.Op == "dial" || op.Op == "read" || op.Op == "write") ||
		errors.As(err, &timeout) && timeout.Timeout()
}
