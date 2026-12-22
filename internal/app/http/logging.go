// This file holds the records the HTTP pipeline writes: the access log of every
// request it answered, the panics the recovery middleware catches, and the
// failures the pipeline answers for itself. They live beside the chain and the
// pipeline that install them rather than inside their declarations, so that the
// list a project edits stays a list.
//
// Every record carries a stable "type", which is what an alert condition
// matches on; the values are listed in the README's alerting section.

package http

import (
	"fmt"
	"log/slog"

	"github.com/ensoria/ensoria-template/internal/plamo/restkit"
	"github.com/ensoria/loggear/pkg/loggear"
	"github.com/ensoria/rest/pkg/pipeline"
	"github.com/ensoria/rest/pkg/rest"
)

// Types of the records written for the failures the pipeline answers for
// itself (see logPipelineFailure). A panic among them is a panic_log, as one
// the recovery middleware catches is.
//
// They are constants for the reason the other log types are: a log platform is
// given a search and an alert condition that has to survive a change of
// wording, and the test and that condition should read the same value.
const (
	// LogTypeNilResponse marks a handler or middleware that answered with no
	// response at all. It is a defect in code: the endpoint answers 500 every
	// time the request takes that path.
	LogTypeNilResponse = "nil_response_log"
	// LogTypeStreamFailed marks a streamed body that returned an error while
	// its client was still there. The cause can lie in what the stream reads
	// from (an outside API, storage) rather than in this code, so one alone is
	// not worth waking anybody; a stream of them is.
	LogTypeStreamFailed = "stream_failed_log"
	// LogTypeResponseEncodeFailed marks a response body that could not be
	// encoded, or a response that named a media type no encoder is registered
	// for. It is a defect in code, as a nil response is.
	LogTypeResponseEncodeFailed = "response_encode_failed_log"
	// LogTypeResponseFuncFailed marks a function the pipeline builds one of
	// its own answers with (the timeout, the 500, the 415) that returned no
	// response; the client got rest's default answer instead. A function that
	// panicked is a panic_log.
	LogTypeResponseFuncFailed = "response_func_failed_log"
	// LogTypePipelineFailure marks a failure of a kind this file does not
	// know, which a newer rest may report. It is written rather than dropped,
	// and says that logPipelineFailure needs a case for it.
	LogTypePipelineFailure = "pipeline_failure_log"
)

// logTypePanic is the type of every panic record, and logTypeAccess that of the
// access log. They stay out of the exported constants above until the log types
// are reviewed as a whole.
const (
	logTypePanic  = "panic_log"
	logTypeAccess = "access_log"
)

// Keys of the fields the access, panic and failure records share.
//
// The request is identified by its path, never by its URL: a query string can
// carry what must not reach a log (a password reset token, an OAuth code, an API
// key), and a failure can be provoked on purpose with a crafted one.
const (
	keyMethod     = "method"
	keyPath       = "path"
	keyRemoteAddr = "remote_addr"
	keyOutcome    = "outcome"
	keyError      = "error"
	keyKind       = "kind"
	keyType       = "type"
)

// Keys only the access log carries. duration_ms is the key, and the unit, the
// gRPC access log already uses, so that one search reads both.
const (
	keyStatusCode = "status_code"
	keyDurationMS = "duration_ms"
	keyBytes      = "bytes"
	keyUserAgent  = "user_agent"
)

// Messages of the access, panic and failure records.
const (
	accessMessage             = "HTTP Request"
	panicMessage              = "Panic Recovered"
	nilResponseMessage        = "Handler returned no response"
	streamFailedMessage       = "Streaming response failed"
	responseEncodeFailMessage = "Response could not be encoded"
	responseFuncFailedMessage = "Response function failed"
	pipelineFailureMessage    = "Request failed"
)

// logServed writes the access_log of a request the pipeline answered. It is the
// pipeline's OnServed, so it records what the client was sent rather than what
// the handler returned: the 500 that replaced a body that could not be encoded,
// the timeout's 503, a stream cut short, the 404 of a path nothing is served at.
//
// ⚠ status_code is the status sent. A streamed response that failed after its
// first byte keeps the status it started with, 200 most often, since that is
// what the client received before the connection was cut; outcome is what says
// it did not complete. A count of failed requests reads outcome, not
// status_code alone.
//
// Every access_log is INFO, whatever the outcome. A failure has its own ERROR
// record (panic_log, stream_failed_log and the others), and raising this one as
// well would fire every failure's alert twice.
//
// The request is the copy the pipeline made before the chain ran, so the
// record says what the client sent, not what a middleware rewrote. Its body is
// never read here.
func logServed(s *pipeline.Served) {
	r := s.Request
	loggear.Info(accessMessage,
		slog.String(keyMethod, r.Method),
		slog.String(keyPath, r.URL.Path),
		slog.Int(keyStatusCode, s.Status),
		slog.String(keyOutcome, string(s.Outcome)),
		slog.Int64(keyDurationMS, s.Duration.Milliseconds()),
		slog.Int64(keyBytes, s.Bytes),
		slog.String(keyRemoteAddr, r.RemoteAddr),
		slog.String(keyUserAgent, r.UserAgent()),
		slog.String(keyType, logTypeAccess),
	)
}

// panicViolationGroup is the key a contract violation's fields are nested under
// in a panic record.
//
// They are grouped rather than written flat beside the record's own fields
// because a violation names the endpoint as well: expanded flat, "method" would
// appear in one JSON object twice and neither occurrence could be relied on.
// Grouping also leaves "type" saying panic_log and nothing else, which is what a
// panic alert matches on.
const panicViolationGroup = "contract_violation"

// logPanicDetails records a panic the recovery middleware caught. It is the
// only account of a request that failed for a reason nobody anticipated, so it
// carries what identifies the defect — the value, its type, the stack — and the
// least that identifies where it came from: the endpoint and the caller's
// address, which is what makes it possible to see what else that caller sent.
//
// It deliberately leaves out the client's user agent. A panic is a defect in
// this server, and which browser asked does not help say which defect it is;
// the access log written for the same request carries it for the cases where
// the client population is the question.
//
// The recovery middleware answers with the 500, which the record says as
// pipeline.OutcomeInternalError, the value the pipeline's own panic records
// carry for the same answer.
func logPanicDetails(r *rest.Request, panicValue interface{}, stackTrace []byte) {
	logPanic(&pipeline.Failure{
		Kind:       pipeline.FailureChainPanic,
		Request:    r,
		PanicValue: panicValue,
		Stack:      stackTrace,
		Outcome:    pipeline.OutcomeInternalError,
	})
}

// logPipelineFailure records a failure the pipeline answered for itself. It is
// the pipeline's OnFailure.
//
// Every record says what the client received, in "outcome", so that a search
// for responses cut short reads the same whichever kind of failure cut them.
// A panic, wherever the pipeline caught it, is a panic_log: one alert
// condition covers every panic. A stream that failed because its client went
// away is not recorded at all, since that is how an event stream ordinarily
// ends.
//
// It may run on a goroutine other than the request's own, after the timeout
// answer was sent; it touches nothing but the failure and the logger.
func logPipelineFailure(f *pipeline.Failure) {
	if f.PanicValue != nil {
		logPanic(f)
		return
	}
	switch f.Kind {
	case pipeline.FailureNilResponse:
		logFailure(f, nilResponseMessage, LogTypeNilResponse)
	case pipeline.FailureStreamError:
		if f.Outcome == pipeline.OutcomeClientGone {
			return
		}
		logFailure(f, streamFailedMessage, LogTypeStreamFailed)
	case pipeline.FailureEncodeError:
		logFailure(f, responseEncodeFailMessage, LogTypeResponseEncodeFailed)
	case pipeline.FailureResponseFunc:
		logFailure(f, responseFuncFailedMessage, LogTypeResponseFuncFailed)
	default:
		logFailure(f, pipelineFailureMessage, LogTypePipelineFailure, slog.String(keyKind, string(f.Kind)))
	}
}

// logPanic writes the panic_log for f, a failure that carries a panic.
func logPanic(f *pipeline.Failure) {
	args := append(requestArgs(f.Request),
		slog.Any("panic_value", f.PanicValue),
		slog.String("panic_type", fmt.Sprintf("%T", f.PanicValue)),
		slog.String("stack_trace", string(f.Stack)),
		slog.String(keyOutcome, string(f.Outcome)),
		slog.String(keyType, logTypePanic),
	)
	// The pipeline says which of its own functions panicked, when one did,
	// which a stack trace says only to someone who reads it.
	if f.Err != nil {
		args = append(args, slog.String(keyError, f.Err.Error()))
	}
	// A panic carrying a contract violation can say which promise the
	// implementation broke, which a stack trace of generic frames cannot. The
	// assertion is on the interface rather than on any one kind of violation, so
	// a kind added later is expanded here without this file being touched.
	if violation, ok := f.PanicValue.(restkit.ContractViolation); ok {
		args = append(args, slog.Group(panicViolationGroup, restkit.LogArgs(violation)...))
	}
	loggear.Error(panicMessage, args...)
}

// logFailure writes the record of type logType for f, a failure without a
// panic, with extra fields after the shared ones.
func logFailure(f *pipeline.Failure, message, logType string, extra ...any) {
	args := append(requestArgs(f.Request), slog.String(keyOutcome, string(f.Outcome)))
	if f.Err != nil {
		args = append(args, slog.String(keyError, f.Err.Error()))
	}
	args = append(args, extra...)
	args = append(args, slog.String(keyType, logType))
	loggear.Error(message, args...)
}

// requestArgs are the fields that say which request a record is about: the
// endpoint and the caller's address.
//
// A failure can come without its request: the pipeline does not hand it over
// when building or writing the timeout answer failed, since the handler may
// still be using it then. The fields are left out rather than written empty,
// so that a record says nothing about a request it does not know.
func requestArgs(r *rest.Request) []any {
	if r == nil {
		return nil
	}
	return []any{
		slog.String(keyMethod, r.Method()),
		slog.String(keyPath, r.Path()),
		slog.String(keyRemoteAddr, r.RemoteAddr()),
	}
}
