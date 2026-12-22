package restkit

import (
	"net/http"

	"github.com/ensoria/rest/pkg/rest"
)

// This file holds the answers the HTTP pipeline gives on its own behalf, before
// an endpoint is reached or in place of what it would have answered. They are
// here, next to ErrorEnvelope, so that they read the same as every other error
// the application answers with.

// TimeoutCode is the machine-readable code for a request the application did
// not finish answering within the handler timeout.
const TimeoutCode = "timeout"

// timeoutMessage is what the caller is told. It does not invite a retry, unlike
// UnavailableMessage: see TimeoutResponse.
const timeoutMessage = "the request did not complete in time"

// UnsupportedMediaTypeCode is the machine-readable code for a request whose body
// is in a media type the endpoint does not accept.
const UnsupportedMediaTypeCode = "unsupported_media_type"

// unsupportedMediaTypeMessage is what the caller is told. The media types the
// endpoint does accept are not repeated here: the pipeline lists them in a
// header of the response (see UnsupportedMediaTypeResponse).
const unsupportedMediaTypeMessage = "the request body is not in a media type this endpoint accepts"

// NotFoundCode is the machine-readable code for a request to a path no endpoint
// is served at.
const NotFoundCode = "not_found"

// notFoundMessage is what the caller is told.
const notFoundMessage = "no endpoint is served at this path"

// MethodNotAllowedCode is the machine-readable code for a request whose method
// the endpoint at its path does not answer.
const MethodNotAllowedCode = "method_not_allowed"

// methodNotAllowedMessage is what the caller is told. The methods the endpoint
// does answer are not repeated here: the pipeline lists them in the Allow
// header of the response (see MethodNotAllowedResponse).
const methodNotAllowedMessage = "the endpoint at this path does not answer this method"

// TimeoutResponse is the answer given when computing the response took longer
// than the handler timeout.
//
// ⚠ It is deliberately not UnavailableResponse, although both are a 503.
// Unavailable says that something this application depends on did not answer,
// and that the same request may well succeed shortly. A timeout says less: the
// handler is still running when this is sent, and it may yet finish what it was
// asked to do, so repeating a request that changes something can do it twice.
//
// Each call builds a new response, so the function itself is what the pipeline
// is given.
func TimeoutResponse() *rest.Response {
	return &rest.Response{
		Code: http.StatusServiceUnavailable,
		Body: &ErrorEnvelope{Error: ErrorDetail{
			Code:    TimeoutCode,
			Message: timeoutMessage,
		}},
	}
}

// UnsupportedMediaTypeResponse is the answer given to a request whose body is in
// a media type the endpoint does not accept. Every endpoint declared with
// restkit accepts JSON only (see endpointController.AcceptedBodyTypes).
//
// The pipeline adds the list of what the endpoint accepts to it: Accept-Post for
// a POST and Accept-Patch for a PATCH. That, and the headers the middlewares add
// on its way back, are why each call builds a new response: the function
// itself is what the pipeline is given.
func UnsupportedMediaTypeResponse() *rest.Response {
	return &rest.Response{
		Code: http.StatusUnsupportedMediaType,
		Body: &ErrorEnvelope{Error: ErrorDetail{
			Code:    UnsupportedMediaTypeCode,
			Message: unsupportedMediaTypeMessage,
		}},
	}
}

// NotFoundResponse is the answer given to a request no endpoint's path matches.
// The pipeline gives it through its NotFoundHandler, after the global
// middlewares, so that the CORS headers and a cookie to discard reach it as
// they reach every other answer.
//
// Each call builds a new response, so the function itself is what the pipeline
// is given.
func NotFoundResponse() *rest.Response {
	return &rest.Response{
		Code: http.StatusNotFound,
		Body: &ErrorEnvelope{Error: ErrorDetail{
			Code:    NotFoundCode,
			Message: notFoundMessage,
		}},
	}
}

// MethodNotAllowedResponse is the answer given to a request whose method the
// endpoint at its path has no handler for.
//
// The pipeline adds the Allow header to it, listing the methods the endpoint
// does answer. That, and the headers the middlewares add on its way back, are
// why each call builds a new response: the function itself is what the
// pipeline is given.
func MethodNotAllowedResponse() *rest.Response {
	return &rest.Response{
		Code: http.StatusMethodNotAllowed,
		Body: &ErrorEnvelope{Error: ErrorDetail{
			Code:    MethodNotAllowedCode,
			Message: methodNotAllowedMessage,
		}},
	}
}
