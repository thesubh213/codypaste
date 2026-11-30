// Package exitcode defines the stable process exit codes from the CLI spec (§9).
package exitcode

import (
	"errors"
	"fmt"
	"net/url"
)

// Stable exit codes. Scripts branch on these; never renumber.
const (
	OK           = 0
	Generic      = 1
	Usage        = 2
	Auth         = 3
	Network      = 4
	Refused      = 5
	NotFound     = 6
	Constraint   = 7
	Incompatible = 8
	Premium      = 9
	Pairing      = 10
	Lease        = 11
)

// UpgradeURL is printed with paywall errors.
const UpgradeURL = "https://codypaste.link/pricing"

// Error is an error carrying a stable process exit code.
type Error struct {
	Code    int
	Message string
	Cause   error
	// Premium marks a paywall failure (code 9) and carries the upgrade URL.
	Premium bool
	// UpgradeURL overrides the default pricing URL.
	UpgradeURL string
}

func (e *Error) Error() string { return e.Message }

func (e *Error) Unwrap() error { return e.Cause }

// New builds a coded error.
func New(code int, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Wrap wraps cause with a coded message.
func Wrap(code int, cause error, format string, args ...any) *Error {
	msg := fmt.Sprintf(format, args...)
	if cause != nil && msg == "" {
		msg = cause.Error()
	}
	return &Error{Code: code, Message: msg, Cause: cause}
}

// Usagef reports a bad flag or argument.
func Usagef(format string, args ...any) *Error { return New(Usage, format, args...) }

// Authf reports authentication required or expired.
func Authf(format string, args ...any) *Error { return New(Auth, format, args...) }

// Networkf reports a transport failure after retries.
func Networkf(format string, args ...any) *Error { return New(Network, format, args...) }

// Refusedf reports a conflict, permission denial, or dirty-file refusal.
func Refusedf(format string, args ...any) *Error { return New(Refused, format, args...) }

// NotFoundf reports a missing session, file, snapshot, or device.
func NotFoundf(format string, args ...any) *Error { return New(NotFound, format, args...) }

// Constraintf reports a size, encoding, or unsupported-value failure.
func Constraintf(format string, args ...any) *Error { return New(Constraint, format, args...) }

// Incompatiblef reports a protocol or contract mismatch.
func Incompatiblef(format string, args ...any) *Error {
	return New(Incompatible, format, args...)
}

// Pairingf reports a failed pairing attempt.
func Pairingf(format string, args ...any) *Error { return New(Pairing, format, args...) }

// Leasef reports an invalid or expired lease.
func Leasef(format string, args ...any) *Error { return New(Lease, format, args...) }

// Premiumf builds a paywall error that always carries an upgrade URL.
func Premiumf(format string, args ...any) *Error {
	e := New(Premium, format, args...)
	e.Premium = true
	e.UpgradeURL = UpgradeURL
	return e
}

// CodeOf returns the stable code for err (1 for uncoded errors, 0 for nil).
func CodeOf(err error) int {
	if err == nil {
		return OK
	}
	var ce *Error
	if errors.As(err, &ce) {
		return ce.Code
	}
	return Generic
}

// As returns the coded error, if any.
func As(err error) (*Error, bool) {
	var ce *Error
	if errors.As(err, &ce) {
		return ce, true
	}
	return nil, false
}

// WithUpgrade attaches an upgrade URL to any coded error.
func WithUpgrade(err error) error {
	ce, ok := As(err)
	if !ok {
		return err
	}
	if ce.UpgradeURL == "" {
		ce.UpgradeURL = UpgradeURL
	}
	ce.Premium = ce.Code == Premium
	return ce
}

// ValidateUpgradeURL is a guard used by tests to keep the URL well formed.
func ValidateUpgradeURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("invalid upgrade URL %q", raw)
	}
	return nil
}
