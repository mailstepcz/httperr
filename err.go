package httperr

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/mailstepcz/grpcerr"
	"github.com/mailstepcz/serr"
	"github.com/maypok86/otter/v2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// StatusClientClosedRequest is the non-standard 499 status for a request the caller abandoned; net/http has no constant for it.
const StatusClientClosedRequest = 499

// HTTPError is an error convertible into an HTTP error.
type HTTPError interface {
	error
	HTTPStatus() int
}

// HTTPErrorEnvelope is an error convertible into an HTTP error.
type HTTPErrorEnvelope struct {
	err    error
	status int
}

// New creates a new error convertible into an HTTP error.
func New(err string, status int, attrs ...serr.Attributed) HTTPErrorEnvelope {
	return Wrap("", errors.New(err), status, attrs...)
}

// Wrap wraps an error into one convertible into an HTTP error.
func Wrap(msg string, err error, status int, attrs ...serr.Attributed) HTTPErrorEnvelope {
	if len(attrs) > 0 {
		err = serr.Wrap(msg, err, attrs...)
	} else if msg != "" {
		err = fmt.Errorf("%s: %w", msg, err)
	}
	return HTTPErrorEnvelope{
		err:    err,
		status: status,
	}
}

// WrapMulti wraps multiple errors together. Error is convertible to an HTTP error.
func WrapMulti(msg string, errs []error, status int, attrs ...serr.Attributed) HTTPErrorEnvelope {
	err := errors.Join(errs...)
	return Wrap(msg, err, status, attrs...)

}

func (err HTTPErrorEnvelope) Error() string {
	return err.err.Error()
}

func (err HTTPErrorEnvelope) Unwrap() error {
	return err.err
}

// HTTPStatus is the corresponding HTTP error code.
func (err HTTPErrorEnvelope) HTTPStatus() int {
	return err.status
}

var _ HTTPError = HTTPErrorEnvelope{}

// HTTPStatus gets the corresponding HTTP status.
func HTTPStatus(err error) int {
	if c, ok := getHTTPStatus(err); ok {
		return c
	}

	if status, ok := status.FromError(err); ok {
		return grpcCodeToStatusCode(status.Code())
	}

	switch {
	case errors.Is(err, sql.ErrNoRows):
		return http.StatusNotFound
	case serr.IsCanceled(err):
		return StatusClientClosedRequest
	}

	return http.StatusInternalServerError
}

// ErrorCode returns the code the client gets in the error response, such as INVALID_FOREIGN_KEY: the code of a
// grpcerr.ErrorCoder in the chain, or the one a gRPC status from another service carries; "" when there is none.
func ErrorCode(err error) string {
	return string(grpcerr.ErrorCodeOf(err))
}

var (
	statusCache = otter.Must(&otter.Options[error, int]{
		MaximumSize:      5_000,
		ExpiryCalculator: otter.ExpiryWriting[error, int](30 * time.Minute),
	})
)

func grpcCodeToStatusCode(code codes.Code) int {
	switch code {
	case codes.NotFound:
		return http.StatusNotFound
	case codes.Unauthenticated:
		return http.StatusUnauthorized
	case codes.PermissionDenied:
		return http.StatusForbidden
	case codes.Unimplemented:
		return http.StatusNotImplemented
	case codes.InvalidArgument:
		return http.StatusBadRequest
	case codes.Canceled:
		return StatusClientClosedRequest
	case codes.AlreadyExists:
		return http.StatusConflict
	case codes.FailedPrecondition:
		return http.StatusBadRequest
	case codes.Unavailable:
		return http.StatusServiceUnavailable
	}

	return http.StatusInternalServerError
}

func getHTTPStatus(err error) (int, bool) {
	if s, ok := statusCache.GetIfPresent(err); ok {
		return s, true
	}

	if err, ok := err.(HTTPError); ok {
		return err.HTTPStatus(), true
	}

	if err, ok := err.(grpcerr.Convertible); ok {
		return grpcCodeToStatusCode(err.GRPCErrorCode()), true
	}

	if err, ok := err.(wrappedErr); ok {
		return getHTTPStatus(err.Unwrap())
	}

	if err, ok := err.(wrappedErrs); ok {
		errs := err.Unwrap()
		statuses := make(map[int]struct{}, len(errs))
		for _, err := range errs {
			if c, ok := getHTTPStatus(err); ok {
				statuses[c] = struct{}{}
			}
		}
		if len(statuses) > 1 {
			panic("more wrapped errors provide an HTTP status") // what should we do here?
		}
		if len(statuses) == 0 {
			return 0, false
		}
		for s := range statuses {
			statusCache.Set(err, s)
			return s, true
		}
	}

	return 0, false
}

type wrappedErr interface {
	error
	Unwrap() error
}

type wrappedErrs interface {
	error
	Unwrap() []error
}
