// This file describes, for the generated documentation, the answers the
// application gives on its own behalf: the refusals of the global middlewares
// and the answers of the HTTP pipeline. Each status and code is read from the
// response the application actually sends, so that the documents cannot state
// one it does not.

package http

import (
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/ensoria/ensoria-template/internal/plamo/apidoc"
	"github.com/ensoria/ensoria-template/internal/plamo/restkit"
	"github.com/ensoria/rest/pkg/rest"
)

// stateChangingMethods are the methods the cross-origin check refuses from an
// untrusted origin: those of the methods the pipeline serves that are not safe.
var stateChangingMethods = []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// FrameworkResponses lists the answers the application gives on its own behalf
// over HTTP, ordered by status and then by code: what each global middleware
// refuses with, in the order of the chain, what the security check in front of
// every endpoint refuses with, and what the pipeline answers with.
//
// handlerTimeout is the pipeline's timeout, as newHTTPPipeline is given it. The
// timeout's 503 is listed only when it is on.
//
// A fresh list is returned on each call, because the caller hands it to a
// document model that outlives the call.
func FrameworkResponses(handlerTimeout time.Duration) []*apidoc.FrameworkResponse {
	var list []*apidoc.FrameworkResponse
	for _, m := range globalMiddlewareChain {
		if m.Refusals != nil {
			list = append(list, m.Refusals()...)
		}
	}
	list = append(list, securityRefusals()...)
	list = append(list, pipelineResponses(handlerTimeout)...)
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Status != list[j].Status {
			return list[i].Status < list[j].Status
		}
		return list[i].Code < list[j].Code
	})
	return list
}

// pipelineResponses are the answers newHTTPPipeline has the pipeline give: the
// 404 and the 405 for a request no endpoint takes, the 415, the 500 and, with
// the timeout on, the timeout's 503.
func pipelineResponses(handlerTimeout time.Duration) []*apidoc.FrameworkResponse {
	notFound := frameworkResponse(restkit.NotFoundResponse(),
		"No endpoint is served at the request's path.",
		"Check the path. Repeating the request does not help.")
	notFound.Unmatched = true

	methodNotAllowed := frameworkResponse(restkit.MethodNotAllowedResponse(),
		"An endpoint is served at the request's path, but not for its method.",
		"Use one of the methods the Allow header lists.")
	methodNotAllowed.Unmatched = true
	methodNotAllowed.Headers = []apidoc.ResponseHeader{
		{Name: "Allow", Meaning: "The methods the endpoints at the path answer"},
	}

	unsupported := frameworkResponse(restkit.UnsupportedMediaTypeResponse(),
		"The request body is in a media type the endpoint does not accept.",
		"Send the body in a media type the endpoint accepts: application/json, unless it says otherwise. "+
			"On a POST or a PATCH, the Accept-Post or Accept-Patch header lists them.")
	unsupported.WithBody = true
	unsupported.Headers = []apidoc.ResponseHeader{
		{Name: "Accept-Post", Meaning: "On a POST, the media types the endpoint accepts"},
		{Name: "Accept-Patch", Meaning: "On a PATCH, the media types the endpoint accepts"},
	}

	list := []*apidoc.FrameworkResponse{
		notFound,
		methodNotAllowed,
		unsupported,
		frameworkResponse(restkit.InternalErrorResponse(),
			"A failure on this side: a defect, or an error the endpoint did not classify.",
			"The request may have taken effect, wholly or in part. "+
				"Repeat it only if the endpoint is idempotent; otherwise check its effect first."),
	}
	if handlerTimeout > 0 {
		list = append(list, frameworkResponse(restkit.TimeoutResponse(),
			fmt.Sprintf("The response was not computed within the handler timeout (%s).", handlerTimeout),
			"Do not repeat it automatically: the endpoint may still finish what it was asked to do after this answer. "+
				"Before repeating a request that changes something, wait a moment and check whether it took effect."))
	}
	return list
}

// crossOriginRefusals are the answers of the cross-origin check (middleware.CSRF).
func crossOriginRefusals() []*apidoc.FrameworkResponse {
	refused := frameworkResponse(restkit.CrossOriginResponse(),
		"A browser sent a state-changing request from an origin this deployment does not trust.",
		"Send it from a trusted origin: one this API's CORS responses allow. "+
			"The credential is not the problem, and signing in again does not help.")
	refused.Methods = append([]string(nil), stateChangingMethods...)
	return []*apidoc.FrameworkResponse{refused}
}

// authRefusals are the answers of authentication (middleware.Auth). It refuses
// a token or an API key that could not be verified, and a credential that could
// not be checked. A request without a credential, or with a session cookie whose
// session has ended, goes on without a caller, and an endpoint that needs one
// answers that itself (see securityRefusals).
func authRefusals() []*apidoc.FrameworkResponse {
	unauthenticated := frameworkResponse(restkit.UnauthenticatedResponse(),
		"A token or an API key was presented and could not be verified. It is refused on every endpoint, public ones included. "+
			"(A session cookie whose session has ended is not refused: the browser is told to drop it, "+
			"and the request goes on without a caller.)",
		"Obtain a new credential, or send the request without one to a public endpoint. "+
			"Repeating it with the same credential does not help.")
	unauthenticated.Headers = []apidoc.ResponseHeader{
		{Name: "WWW-Authenticate", Meaning: "How to authenticate (Bearer)"},
	}

	return []*apidoc.FrameworkResponse{
		unauthenticated,
		frameworkResponse(restkit.UnavailableResponse(),
			"A credential was presented and could not be checked, because the store of sessions or API keys did not respond.",
			"Nothing was done. Repeat the request later. The credential is not known to be bad: keep it, and do not sign out."),
	}
}

// securityRefusals are the answers of the security check restkit runs before
// every endpoint it builds, against the security the endpoint declares. A
// public endpoint runs no check, so neither is given by one.
func securityRefusals() []*apidoc.FrameworkResponse {
	unauthenticated := frameworkResponse(restkit.UnauthenticatedResponse(),
		"No credential was presented to an endpoint that needs a caller, "+
			"or the session cookie presented has ended (the response also tells the browser to drop it).",
		"Sign in again, or obtain a credential, and send the request with it.")
	unauthenticated.Secured = true
	unauthenticated.Headers = []apidoc.ResponseHeader{
		{Name: "WWW-Authenticate", Meaning: "How to authenticate (Bearer)"},
	}

	forbidden := frameworkResponse(restkit.ForbiddenResponse(),
		"The caller is known but does not meet what the endpoint requires: how it authenticated, a scope, "+
			"or a check on the resource it asks for. The endpoint's security says which.",
		"Repeating it with the same credential does not help. Use one that meets what the endpoint requires.")
	forbidden.Secured = true

	return []*apidoc.FrameworkResponse{unauthenticated, forbidden}
}

// frameworkResponse describes res, taking its status and code from res itself.
// A body that is not the error envelope leaves the code empty, which the specs
// of this file refuse.
func frameworkResponse(res *rest.Response, condition, callerAction string) *apidoc.FrameworkResponse {
	out := &apidoc.FrameworkResponse{Status: res.Code, Condition: condition, CallerAction: callerAction}
	if env, ok := res.Body.(*restkit.ErrorEnvelope); ok {
		out.Code = env.Error.Code
	}
	return out
}
