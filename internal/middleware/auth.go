// Package middleware holds the middleware that runs for the whole application.
//
// Unlike the plamo packages, this is application code: a project is expected to
// read it and adjust it. The authentication middleware below decides *when* a
// request is refused; the credential verification itself lives in plamo/authkit
// and the shape of the refusal in plamo/restkit, so that a change here cannot
// weaken how credentials are checked or make one error look unlike the others.
package middleware

import (
	"errors"

	"github.com/ensoria/ensoria-template/internal/plamo/authkit"
	"github.com/ensoria/ensoria-template/internal/plamo/initiator"
	"github.com/ensoria/ensoria-template/internal/plamo/restkit"
	"github.com/ensoria/rest/pkg/rest"
)

// Auth verifies the credential on each request and records the caller on the
// request context, where endpoints and application code read it with
// authkit.PrincipalFrom.
//
// It does not decide whether an endpoint needs a caller: that is the endpoint's
// own declaration (Endpoint.Security), enforced in restkit. A request with no
// credential passes through untouched, so a public endpoint is still served.
//
// scopes is the application's scope policy, attached to the caller here so that
// every scope check downstream counts what the held scopes imply. Nil means no
// policy, which is the behaviour of an application that states none.
//
// claims is the application's Initiator claim list. Every request let through
// is marked as an entry point (initiator.WithEntry), so initiator.From reads
// "who started this" off the caller — or reads unauthenticated when there is
// none — and carries those claims. Nil carries none.
func Auth(verifier authkit.Verifier, scopes authkit.ScopeExpander, claims *initiator.ClaimSet) rest.Middleware {
	return func(next rest.Handler) rest.Handler {
		return func(r *rest.Request) *rest.Response {
			result, refusal := authenticate(verifier, scopes, claims, r)
			if refusal != nil {
				return refusal
			}

			res := next(r)
			// The instruction to drop a dead cookie rides on whatever the
			// handler answered, which is why it is applied here rather than
			// where the verdict was reached: verification happens before the
			// response exists.
			return withDiscardedCookies(res, result)
		}
	}
}

// withDiscardedCookies puts the verdict's discard instructions on the response.
//
// A nil response is left alone. No handler in this application answers with
// one: the pipeline takes it for a defect, reports it and answers with a 500 of
// its own, and that answer does not come back through this middleware, so there
// is nowhere to put a Set-Cookie. The check stays so that the defect reaches the
// pipeline as a nil rather than as a panic here. The instruction is not lost
// for long — the browser sends the same dead cookie with its next request, and
// that one gets the instruction instead.
func withDiscardedCookies(res *rest.Response, result *authkit.VerifyResult) *rest.Response {
	if res == nil || result == nil || len(result.Discard) == 0 {
		return res
	}
	res.Cookies = append(res.Cookies, result.Discard...)
	return res
}

// AuthUpgrade is the same check placed in front of a WebSocket upgrade.
//
// The WebSocket layer takes a pre-upgrade handler rather than a wrapping
// middleware, and treats a non-nil response as "refuse the upgrade". Rejecting
// here means an unusable credential never opens a connection at all.
//
// ⚠ It refuses a credential it cannot trust, not a missing one. A handshake
// carrying no cookie — or one whose session has expired or been signed out
// elsewhere — goes on as anonymous, exactly as an anonymous HTTP request does.
// What decides whether that is acceptable is the channel's declaration
// (wskit.Channel.Security), judged by ChannelSecurity, which the router puts
// right after this: a channel that declares nothing requires a caller, and only
// a public one admits an anonymous handshake.
//
// The caller and the credential it was verified with both ride into the
// connection on its context. The router's caller watch (wskit.CallerWatch)
// reads the credential to end the connection when it stops holding, and keeps
// the caller current for the connection's handlers.
//
// ⚠ An upgrade that succeeds has nowhere to put a Set-Cookie: the WebSocket
// library writes that response itself, and this handler is only consulted about
// whether to refuse. So a browser that connected with a dead session cookie
// keeps it for now — until its next ordinary HTTP request, which carries the
// instruction back. Measured 2026-09-04: the handshake response for a dead
// cookie carries no Set-Cookie at all (see internal/app/ws/e2e_test.go).
//
// ⚠ This is not the origin check. An upgrade is a GET, so the cross-origin
// middleware lets every handshake through; middleware.UpgradeOrigin is what
// refuses one a browser started from somewhere else, and the router runs it
// before this.
func AuthUpgrade(verifier authkit.Verifier, scopes authkit.ScopeExpander, claims *initiator.ClaimSet) rest.Handler {
	return func(r *rest.Request) *rest.Response {
		_, refusal := authenticate(verifier, scopes, claims, r)
		return refusal
	}
}

// authenticate verifies the request's credential and puts the caller on its
// context.
//
// It returns the verdict and, separately, a response — non-nil only when the
// request must be refused outright. The verdict is returned even then being
// nil, because its instructions belong on whatever answer the request gets.
//
// This is the policy a project may want to change — accepting a credential from
// somewhere other than a header, or refusing anonymous requests at the edge.
//
// ⚠ It is also the one place the scope policy is attached to a caller, for both
// HTTP requests and WebSocket handshakes. A caller put on a context without it
// is judged on the scopes their credential literally carries, which refuses
// rather than admits — safe, but quiet. If a third transport ever grows its own
// way of establishing a caller, it has to attach the policy too.
//
// The same goes for the entry mark: it is what lets initiator.From tell an
// anonymous request (unauthenticated) from work that lost track of its origin
// (unknown). A transport that establishes callers its own way has to mark its
// requests as well.
func authenticate(
	verifier authkit.Verifier,
	scopes authkit.ScopeExpander,
	claims *initiator.ClaimSet,
	r *rest.Request,
) (*authkit.VerifyResult, *rest.Response) {
	result, err := verifier.Verify(r)
	switch {
	case err == nil:
		ctx := initiator.WithEntry(r.Context(), claims)
		// A result with no Principal is an ordinary anonymous request: public
		// endpoints are served without one, and endpoints that need a caller
		// answer 401 on their own declaration.
		if result.Principal != nil {
			caller := result.Principal.WithScopeExpander(scopes)
			ctx = authkit.WithPrincipal(ctx, caller)
			// What the caller was verified with goes along, for whatever
			// outlives this request: a WebSocket connection asks about it again
			// so as to end when it does. Its secret part stays unexported.
			ctx = authkit.WithCredential(ctx, result.Credential)
		}
		r.SetContext(ctx)
		return result, nil
	case errors.Is(err, authkit.ErrCredentialUnavailable):
		// Nothing was decided about the credential, because whatever holds the
		// answer did not respond. Answering 401 here would tell every caller in
		// the system that their credential is bad at the moment nothing can
		// check any of them — and a browser would act on that by signing out.
		//
		// The request is refused rather than served anonymously: the caller
		// asked to be identified, and serving them as nobody would quietly
		// downgrade what they can do instead of failing.
		return nil, restkit.UnavailableResponse()
	default:
		// A credential was presented and cannot be trusted. Refuse it even for a
		// public endpoint: accepting it silently would hide the caller's bug.
		return nil, restkit.UnauthenticatedResponse()
	}
}
