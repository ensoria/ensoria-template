package http

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/ensoria/config/pkg/registry"
	"github.com/ensoria/ensoria-template/internal/middleware"
	"github.com/ensoria/ensoria-template/internal/plamo/authkit"
	"github.com/ensoria/ensoria-template/internal/plamo/dikit"
	"github.com/ensoria/ensoria-template/internal/plamo/initiator"
	"github.com/ensoria/ensoria-template/internal/plamo/restkit"
	"github.com/ensoria/loggear/pkg/loggear"
	"github.com/ensoria/rest/pkg/pipeline"
	"github.com/ensoria/rest/pkg/rest"
	"github.com/ensoria/websocket/pkg/wsconn"
	"github.com/ensoria/websocket/pkg/wsrouter"
	"go.uber.org/fx"
)

// HTTPサーバーの初期化
//
// A failure is returned rather than written with log.Fatal: fx reports it
// through the one path every other startup failure takes, and the lifecycle
// still gets to stop what had already started — os.Exit would leave the
// connections opened before this point unclosed.
func NewHTTPApp(envVal *string) func(lc dikit.LC, shutdowner dikit.Shutdowner, httpPipeline *pipeline.HTTP, wsRouter *wsrouter.Router) (*http.Server, error) {
	return func(lc dikit.LC, shutdowner dikit.Shutdowner, httpPipeline *pipeline.HTTP, wsRouter *wsrouter.Router) (*http.Server, error) {
		// TODO: envValを使うこと
		params, err := registry.ModuleParams("default")
		if err != nil {
			return nil, fmt.Errorf("default config parameters not found: %w", err)
		}

		mux, err := newMux(httpPipeline, wsRouter)
		if err != nil {
			return nil, err
		}

		httpSrv := &http.Server{
			Addr: fmt.Sprintf(":%d", params.Server.Port),
			// A handler of your own wrapped around mux (tracing, error
			// reporting) must panic again with http.ErrAbortHandler rather than
			// recover it: the pipeline raises it to abandon a response, and
			// answering it would turn a stream cut short into a response that
			// looks complete.
			Handler: mux,
			// Layer 1: コネクションレベルのタイムアウト（configから取得）
			ReadHeaderTimeout: params.Server.ReadHeaderTimeout,
			ReadTimeout:       params.Server.ReadTimeout,
			// WriteTimeoutはレスポンス書き込み全体の絶対deadlineであり、SSE・WebSocket・
			// 大きなファイルのような長時間接続を切断する。そのため既定では0(無効)。
			// リクエスト単位のタイムアウトはpipeline側(Layer 2)で制御する。
			WriteTimeout: params.Server.WriteTimeout,
			IdleTimeout:  params.Server.IdleTimeout,
		}

		RegisterHTTPServerLifecycle(lc, shutdowner, httpSrv, wsRouter)
		return httpSrv, nil
	}
}

// catchAllPattern is the http.ServeMux pattern that matches every path.
const catchAllPattern = "/"

// catchAllTakenFormat is the startup error for a module registered at a pattern
// that takes every path, such as "/" or "/{name...}". What it wraps is the
// conflict http.ServeMux reported, which names both patterns and where each was
// registered.
const catchAllTakenFormat = "an HTTP module is registered at a pattern that takes every path, " +
	"where newMux registers the 404 for paths no endpoint matches: " +
	`register it at "/{$}" to answer the root path alone, ` +
	"or remove the 404 from newMux if the module is meant to answer every path nothing else does: %w"

// newMux puts the HTTP pipeline and the WebSocket channels on one mux. A mux of
// its own rather than http.DefaultServeMux keeps the handlers isolated, so that
// tests can run in parallel and one process can run several servers.
//
// A path neither an endpoint nor a channel is at is answered by the pipeline's
// NotFoundHandler, registered at "/": through the global middlewares, as the
// restkit 404, and in the access log. http.ServeMux answers a request with the
// most specific pattern that matches it, so "/" takes only what nothing else
// does. Without it the mux would answer with a plain-text 404 that runs no
// middleware (no CORS header, so a browser reports a CORS error instead) and
// leaves no record. A module registered at "/" itself, or at "/{name...}",
// which matches the same requests, takes every path and conflicts with it:
// newMux then fails, saying that a module meant to answer the root alone is
// registered at "/{$}".
//
// A channel configured in a way that can never work as written, such as an
// allowed origin no browser would send, fails the WebSocket registration, and
// then no channel is registered at all. The failure is returned rather than
// ignored: ignoring it would leave every channel answering 404, with nothing
// said at startup.
func newMux(httpPipeline *pipeline.HTTP, wsRouter *wsrouter.Router) (*http.ServeMux, error) {
	mux := http.NewServeMux()
	httpPipeline.Register(mux)
	if err := handleCatchAll(mux, httpPipeline.NotFoundHandler()); err != nil {
		return nil, err
	}
	if err := wsRouter.Register(mux); err != nil {
		return nil, fmt.Errorf("registering the WebSocket channels: %w", err)
	}
	return mux, nil
}

// handleCatchAll registers h at catchAllPattern.
//
// http.ServeMux reports a pattern that conflicts with one already registered by
// panicking. Only the modules' patterns are registered before this one, so a
// conflict means a module took every path. It is returned as an error that
// says so, as every other startup failure in this package is, rather than as a
// panic that names no remedy. The pattern is valid and h is never nil, so a
// conflict is the only panic Handle can raise here.
func handleCatchAll(mux *http.ServeMux, h http.Handler) (err error) {
	defer func() {
		rec := recover()
		if rec == nil {
			return
		}
		cause, ok := rec.(error)
		if !ok {
			cause = fmt.Errorf("%v", rec)
		}
		err = fmt.Errorf(catchAllTakenFormat, cause)
	}()
	mux.Handle(catchAllPattern, h)
	return nil
}

func CreateHTTPPipeline(envVal *string) func(
	modules []*rest.Module,
	verifier authkit.Verifier,
	origins *middleware.Origins,
	scopes authkit.ScopeExpander,
	claims *initiator.ClaimSet,
) (*pipeline.HTTP, error) {
	return func(
		modules []*rest.Module,
		verifier authkit.Verifier,
		origins *middleware.Origins,
		scopes authkit.ScopeExpander,
		claims *initiator.ClaimSet,
	) (*pipeline.HTTP, error) {
		return createHTTPPipeline(*envVal, modules, verifier, origins, scopes, claims)
	}
}

func createHTTPPipeline(
	envVal string,
	modules []*rest.Module,
	verifier authkit.Verifier,
	origins *middleware.Origins,
	scopes authkit.ScopeExpander,
	claims *initiator.ClaimSet,
) (*pipeline.HTTP, error) {
	configParams, err := registry.ModuleParams("default")
	if err != nil {
		return nil, fmt.Errorf("default config parameters not found: %w", err)
	}

	// 宣言と設定の食い違いを起動時に潰す。放っておくと全リクエストが拒否されるだけで、
	// 原因が見えない。
	//
	// The session checks run first. They are the specific case of the same
	// mistake, and their messages name the wiring rather than the symptom.
	if err := checkSessionConfiguration(envVal, configParams, modules); err != nil {
		return nil, err
	}
	if err := checkAuthConfiguration(modules, verifier); err != nil {
		return nil, err
	}

	// CORS, this check and the WebSocket upgrade guard are all handed the same
	// resolved origins (see ws.NewTrustedOrigins) rather than each reading
	// CORS_ALLOW_ORIGIN for themselves.
	crossOrigin, err := middleware.NewCrossOriginProtection(origins)
	if err != nil {
		return nil, err
	}

	return newHTTPPipeline(modules, configParams.Server.HandlerTimeout, &globalMiddlewareDeps{
		cors:        configParams.CORS,
		crossOrigin: crossOrigin,
		verifier:    verifier,
		scopes:      scopes,
		claims:      claims,
	}), nil
}

// newHTTPPipeline assembles the pipeline from settings that have already been
// read and checked. It is apart from createHTTPPipeline so that tests build the
// pipeline the application runs, its own answers included, without a
// configuration registry.
//
// Every answer the pipeline gives on its own behalf is a restkit.ErrorEnvelope,
// as every other error the application answers with is: the 404 of a path no
// endpoint is at, the 405 of a method an endpoint does not answer (the pipeline
// adds the Allow header), the 415, the timeout's 503 and the 500. Each is
// handed over as the restkit constructor that builds it, never as a value: the
// pipeline calls it for every request it answers, so that what the middlewares
// add to the answer on its way back (CORS headers, a cookie to discard) stays
// on that request's answer.
//
// The pipeline answers with the 500 for every failure it catches: a panic, in
// the chain or outside it, a handler that answered nil, a response that could
// not be encoded and a stream that failed before its first byte. No middleware
// recovers panics; see globalMiddlewareChain for why.
//
// Every failure the pipeline answers for itself is recorded by
// logPipelineFailure, and every request it answers by logServed, the access
// log, once the answer has been written.
//
// handlerTimeout bounds computing the response (Layer 2; the connection-level
// timeouts are the http.Server's), and 0 turns it off. A streamed body is
// written after the response has been computed, so the timeout never cuts one
// short, but the request's context keeps its deadline while the body is
// written: a stream that stops when r.Context() is done ends at the timeout.
func newHTTPPipeline(modules []*rest.Module, handlerTimeout time.Duration, deps *globalMiddlewareDeps) *pipeline.HTTP {
	return &pipeline.HTTP{
		Modules:                      modules,
		GlobalMiddlewares:            globalMiddlewares(deps),
		Timeout:                      handlerTimeout,
		TimeoutResponse:              restkit.TimeoutResponse,
		InternalErrorResponse:        restkit.InternalErrorResponse,
		UnsupportedMediaTypeResponse: restkit.UnsupportedMediaTypeResponse,
		NotFoundResponse:             restkit.NotFoundResponse,
		MethodNotAllowedResponse:     restkit.MethodNotAllowedResponse,
		OnFailure:                    logPipelineFailure,
		OnServed:                     logServed,
	}
}

// HTTP/WebSocket controllers lifecycle registration
func RegisterHTTPServerLifecycle(lc dikit.LC, shutdowner dikit.Shutdowner, srv *http.Server, wsRouter *wsrouter.Router) {
	lc.Append(dikit.Hook{
		OnStart: func(ctx context.Context) error {
			go func() {
				loggear.Info("HTTP server starting", "addr", srv.Addr)
				if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
					loggear.Error("HTTP server stopped unexpectedly", "error", err)
					// The exit code has to say the process failed. Shutting down
					// without one ends the process with 0, and a supervisor that
					// restarts on failure (systemd Restart=on-failure, a
					// Kubernetes restartPolicy) reads that as a clean stop and
					// leaves the application down.
					_ = shutdowner.Shutdown(dikit.ExitCode(1))
				}
			}()
			return nil
		},
		OnStop: func(ctx context.Context) error {
			// WebSocketを先に閉じる。Upgradeでハイジャックされた接続は
			// http.Serverの管理外なので、srv.Shutdownは待っても閉じてもくれない。
			// wsRouter.Shutdownが各サーバのbaseCtxをキャンセルして全接続の
			// connCtxに伝播させ（進行中の処理を中断可能にし）、close frameを
			// 送って読み取りループを解く。各接続のOnCloseは接続ctxとは切り離された
			// ctx（OnCloseTimeout）で後始末を完走できる。
			closed := wsRouter.Shutdown(wsconn.CloseGoingAway, "server shutting down")
			loggear.Info("Closed WebSocket connections", "count", closed)

			loggear.Info("Shutting down HTTP server")
			return srv.Shutdown(ctx)
		},
	})
}

// InjectHTTPModules tags the first parameter as the HTTP module group. The
// remaining parameters (the credential verifier) are resolved by type.
func InjectHTTPModules(f any) any {
	return fx.Annotate(f, fx.ParamTags(dikit.GroupTagHttpModules, ``))
}
