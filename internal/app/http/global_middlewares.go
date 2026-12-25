// This file declares the global middleware chain: what runs on every HTTP
// request, in order. It is separate from http.go so that adding a middleware is
// an edit to a declaration rather than to the server plumbing — everything a
// project changes to put something new in front of every request is the one
// list below, and nothing here builds a server.
//
// (Detached from the package clause on purpose: this describes the file, and a
// comment touching `package http` would become the package's documentation.)

package http

import (
	"github.com/ensoria/config/pkg/appconfig"
	"github.com/ensoria/ensoria-template/internal/middleware"
	"github.com/ensoria/ensoria-template/internal/plamo/apidoc"
	"github.com/ensoria/ensoria-template/internal/plamo/authkit"
	"github.com/ensoria/ensoria-template/internal/plamo/initiator"
	"github.com/ensoria/rest/pkg/rest"
)

// globalMiddlewareDeps carries what the chain is built from. It is a struct
// rather than a parameter list so that an entry below can ignore what it does
// not need without every entry restating the whole list.
type globalMiddlewareDeps struct {
	cors        *appconfig.CORS
	crossOrigin middleware.CrossOriginChecker
	verifier    authkit.Verifier
	scopes      authkit.ScopeExpander
	claims      *initiator.ClaimSet
}

// globalMiddleware is one link of the chain: the name it is known by outside
// this package, how to build it once its dependencies exist, and what it
// answers when it refuses a request.
//
// Build is a function rather than a ready middleware because the names are
// needed where the dependencies are not — the document generator resolves no
// configuration, opens no store and has no verifier, yet has to say what runs.
//
// Refusals describe, for the generated documentation, every answer the
// middleware gives in place of the endpoint's. It is nil for one that refuses
// nothing. It is a function so that each document gets values of its own.
type globalMiddleware struct {
	Name     string
	Build    func(deps *globalMiddlewareDeps) rest.Middleware
	Refusals func() []*apidoc.FrameworkResponse
}

// globalMiddlewareChain is the single statement of what runs on every request,
// in order. The pipeline and the generated documentation are both projections
// of it — globalMiddlewares takes the Build side, GlobalMiddlewareNames the Name
// side — so a middleware added here reaches both, and one cannot describe a
// pipeline the other does not run.
//
// It was two lists until 2026-09-07, and they had already drifted: the names
// stayed at four entries after CSRF and Auth joined the chain, so every
// generated document described a pipeline the application had stopped running
// two phases earlier. Nothing could have caught it, because nothing in the type
// system relates a []rest.Middleware to a []string.
//
// # Order
//
// The chain runs outside-in, so authentication sits last: CORS still applies
// to a request that is refused, and a CORS preflight (which carries no
// credential) is answered before authentication is considered.
//
// No middleware recovers panics. The pipeline recovers every panic, in the
// chain or outside it, answers with the 500 and hands the panic to
// logPipelineFailure with what the client actually received. A middleware
// catching the chain's panics first would record them without knowing that,
// a 500 even when the timeout answer had already been sent, and would hand
// the pipeline its 500 as an ordinary response, which the access log would
// then record as delivered rather than as a failure. The pipeline's 500 does
// not come back through the chain, so it carries no CORS header, and a
// cross-origin page sees a network error rather than the status.
//
// The access log is not in the chain. A middleware sees the response the chain
// returned, before the pipeline writes it, and so would record a 200 for a body
// that failed to encode, a stream cut short and a request answered by the
// timeout; newHTTPPipeline hands logServed to the pipeline's OnServed instead,
// which is told what the client was sent.
//
// The cross-origin check sits between CORS and authentication. Before
// authentication, so a forged request is refused without the session store being
// asked about the cookie it carried; after CORS, so a preflight is still
// answered by the one middleware that knows how to answer it.
//
// ⚠ Only one of those two refuses anything. CORS tells the browser what it may
// read and refuses nothing; the cross-origin check refuses state-changing
// requests from origins this deployment does not claim. See middleware.CORS for
// why the split is that way round.
var globalMiddlewareChain = []globalMiddleware{
	{
		Name:  apidoc.MiddlewareCORS,
		Build: func(d *globalMiddlewareDeps) rest.Middleware { return middleware.CORS(d.cors) },
	},
	{
		Name:     apidoc.MiddlewareCSRF,
		Build:    func(d *globalMiddlewareDeps) rest.Middleware { return middleware.CSRF(d.crossOrigin) },
		Refusals: crossOriginRefusals,
	},
	{
		Name: apidoc.MiddlewareAuth,
		Build: func(d *globalMiddlewareDeps) rest.Middleware {
			return middleware.Auth(d.verifier, d.scopes, d.claims)
		},
		Refusals: authRefusals,
	},
}

// globalMiddlewares builds the chain every request passes through, in the order
// globalMiddlewareChain declares.
func globalMiddlewares(deps *globalMiddlewareDeps) []rest.Middleware {
	chain := make([]rest.Middleware, 0, len(globalMiddlewareChain))
	for _, m := range globalMiddlewareChain {
		chain = append(chain, m.Build(deps))
	}
	return chain
}

// GlobalMiddlewareNames names, in order, what the chain installs.
//
// The generated documentation reads it, and one entry in particular is acted on:
// a document describing a cookie-borne credential explains the cross-origin
// guard only when this list names it. A name missing here would understate what
// the application does, and a name outliving its middleware would promise a
// protection that is gone — which is why the names are derived from the chain
// rather than kept beside it.
//
// A fresh slice is returned because the caller hands it to a document model that
// outlives the call; sharing the backing array would let a renderer sort or
// truncate the declaration itself.
func GlobalMiddlewareNames() []string {
	names := make([]string, 0, len(globalMiddlewareChain))
	for _, m := range globalMiddlewareChain {
		names = append(names, m.Name)
	}
	return names
}
