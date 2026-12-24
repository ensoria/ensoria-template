package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ensoria/config/pkg/appconfig"
	"github.com/ensoria/ensoria-template/internal/middleware"
	"github.com/ensoria/ensoria-template/internal/plamo/restkit"
	"github.com/ensoria/rest/pkg/pipeline"
	"github.com/ensoria/rest/pkg/rest"
	"github.com/ensoria/websocket/pkg/wsconfig"
	"github.com/ensoria/websocket/pkg/wsorigin"
	"github.com/ensoria/websocket/pkg/wsrouter"
)

const (
	muxHTTPPath = "/things"
	muxWSPath   = "/ws/things"
)

// okController answers every request with 200 and nothing else.
type okController struct{}

func (okController) Handle(*rest.Request) *rest.Response {
	return &rest.Response{Code: http.StatusOK}
}

// muxRouter is a router with one channel at muxWSPath, adjusted by adjust.
func muxRouter(adjust func(*wsconfig.Module)) *wsrouter.Router {
	module := wsconfig.NewDefaultModule(muxWSPath)
	if adjust != nil {
		adjust(module)
	}
	return &wsrouter.Router{Modules: []*wsconfig.Module{module}}
}

// statusAt is the status mux answers a plain GET to path with.
func statusAt(mux *http.ServeMux, path string) int {
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Code
}

var _ = Describe("newMux", func() {
	It("serves the HTTP endpoints and the WebSocket channels from the one mux", func() {
		httpPipeline := &pipeline.HTTP{Modules: []*rest.Module{{Path: muxHTTPPath, Get: okController{}}}}

		mux, err := newMux(httpPipeline, muxRouter(nil))

		Expect(err).NotTo(HaveOccurred())
		Expect(statusAt(mux, muxHTTPPath)).To(Equal(http.StatusOK))
		// A plain GET is not a handshake: the channel answers it, rather than
		// the mux saying nothing is there.
		Expect(statusAt(mux, muxWSPath)).To(Equal(http.StatusBadRequest))
	})

	// Without the handler at "/", http.ServeMux answers a path nothing is at
	// with a plain-text 404 that runs no middleware: no CORS header, so a
	// browser reports a CORS error instead, and no access_log.
	It("answers a path nothing is at through the pipeline, with the restkit 404 and its CORS headers", func() {
		httpPipeline := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: okController{}}}, 0, pipelineDeps("https://a.example"))
		mux, err := newMux(httpPipeline, muxRouter(nil))
		Expect(err).NotTo(HaveOccurred())

		req := httptest.NewRequest(http.MethodGet, "/nothing/here", nil)
		req.Header.Set("Origin", "https://a.example")
		rec := httptest.NewRecorder()
		lines := captureLogLines(func() { mux.ServeHTTP(rec, req) })

		Expect(rec.Code).To(Equal(http.StatusNotFound))
		Expect(envelopeOf(rec)).To(Equal(restkit.NotFoundResponse().Body))
		Expect(rec.Header().Get("Access-Control-Allow-Origin")).To(Equal("https://a.example"))
		Expect(recordsOfType(lines, "access_log")).To(ConsistOf(SatisfyAll(
			HaveKeyWithValue("path", "/nothing/here"),
			HaveKeyWithValue("status_code", float64(http.StatusNotFound)),
		)))
	})

	// "/" catches only what no other pattern does.
	It("leaves the endpoints and the channels to themselves", func() {
		httpPipeline := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: okController{}}}, 0, pipelineDeps("https://a.example"))
		mux, err := newMux(httpPipeline, muxRouter(nil))
		Expect(err).NotTo(HaveOccurred())

		Expect(statusAt(mux, muxHTTPPath)).To(Equal(http.StatusOK))
		Expect(statusAt(mux, muxWSPath)).To(Equal(http.StatusBadRequest))
		Expect(statusAt(mux, "/")).To(Equal(http.StatusNotFound))
	})

	It("lets a module answer the root alone at \"/{$}\", leaving the other paths to the 404", func() {
		httpPipeline := newHTTPPipeline([]*rest.Module{{Path: "/{$}", Get: okController{}}}, 0, pipelineDeps("https://a.example"))
		mux, err := newMux(httpPipeline, muxRouter(nil))
		Expect(err).NotTo(HaveOccurred())

		Expect(statusAt(mux, "/")).To(Equal(http.StatusOK))
		Expect(statusAt(mux, "/elsewhere")).To(Equal(http.StatusNotFound))
	})

	// "/" is the pattern the 404 is registered at, and http.ServeMux refuses a
	// second handler for the requests it matches. The refusal comes back as an
	// error saying how to register the module, rather than as ServeMux's panic,
	// which names two patterns and no remedy.
	DescribeTable("fails, saying how to register it instead, when a module takes every path",
		func(path string) {
			httpPipeline := newHTTPPipeline([]*rest.Module{{Path: path, Get: okController{}}}, 0, pipelineDeps("https://a.example"))

			mux, err := newMux(httpPipeline, muxRouter(nil))

			Expect(mux).To(BeNil())
			Expect(err).To(MatchError(ContainSubstring(`register it at "/{$}"`)))
			Expect(err).To(MatchError(ContainSubstring("remove the 404 from newMux")))
			// ServeMux's own account stays at the end, naming the module's pattern.
			Expect(err).To(MatchError(ContainSubstring(fmt.Sprintf("conflicts with pattern %q", path))))
		},
		Entry("at the root", "/"),
		Entry("at a wildcard for the rest of the path", "/{path...}"),
	)

	// The router registers no channel at all when one fails, so ignoring the
	// failure would leave every channel answering 404, with nothing said at
	// startup.
	It("fails when a WebSocket channel is configured in a way that can never work", func() {
		router := muxRouter(func(m *wsconfig.Module) {
			// A browser sends the host in lowercase, so this matches nothing.
			m.Upgrader.Origin.Allowed = []string{"https://App.Example.com"}
		})

		mux, err := newMux(&pipeline.HTTP{}, router)

		Expect(mux).To(BeNil())
		var invalid *wsorigin.InvalidEntryError
		Expect(errors.As(err, &invalid)).To(BeTrue(), "%v", err)
		Expect(err.Error()).To(ContainSubstring(muxWSPath))
	})
})

// panickingController panics on every request.
type panickingController struct{}

func (panickingController) Handle(*rest.Request) *rest.Response {
	panic("boom")
}

// nilController answers with nil, which no handler may do.
type nilController struct{}

func (nilController) Handle(*rest.Request) *rest.Response {
	return nil
}

// blockedController answers only once release is closed, so that the pipeline
// times out first whatever the scheduler does.
type blockedController struct {
	release chan struct{}
}

func (c *blockedController) Handle(*rest.Request) *rest.Response {
	<-c.release
	return &rest.Response{Code: http.StatusOK}
}

// pipelineDeps is what the chain is assembled from in the specs below: an
// anonymous caller, CORS for the two origins named, and the cross-origin check
// trusting the same two.
func pipelineDeps(origins string) *globalMiddlewareDeps {
	GinkgoHelper()

	crossOrigin, err := middleware.NewCrossOriginProtection(middleware.ParseOrigins(origins))
	Expect(err).NotTo(HaveOccurred())
	return &globalMiddlewareDeps{
		cors:        &appconfig.CORS{AllowOriginVal: origins},
		crossOrigin: crossOrigin,
		verifier:    anonymousVerifier{},
	}
}

// serveThrough serves one request through p. Empty contentType and origin leave the
// header out.
func serveThrough(p *pipeline.HTTP, method, contentType, origin, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	p.Register(mux)

	req := httptest.NewRequest(method, muxHTTPPath, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// envelopeOf decodes the shared error envelope a response carries.
func envelopeOf(rec *httptest.ResponseRecorder) *restkit.ErrorEnvelope {
	GinkgoHelper()

	envelope := &restkit.ErrorEnvelope{}
	Expect(json.Unmarshal(rec.Body.Bytes(), envelope)).To(Succeed(), rec.Body.String())
	return envelope
}

// What the pipeline answers on its own behalf has to read like every other
// error the application answers with, which is what the generated documents
// promise: a client that branches on error.code must not meet a body without
// one.
var _ = Describe("newHTTPPipeline", func() {
	const (
		trustedOrigins = "https://a.example, https://b.example"
		blockedTimeout = 20 * time.Millisecond
	)

	internalError := restkit.InternalErrorResponse().Body

	It("answers a panic in the chain with the restkit 500", func() {
		p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: panickingController{}}}, 0, pipelineDeps(trustedOrigins))

		rec := serveThrough(p, http.MethodGet, "", "", "")

		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
		Expect(envelopeOf(rec)).To(Equal(internalError))
	})

	// A failure other than a panic is answered with the same 500.
	It("answers a handler that returned nil with the same 500", func() {
		p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: nilController{}}}, 0, pipelineDeps(trustedOrigins))

		rec := serveThrough(p, http.MethodGet, "", "", "")

		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
		Expect(envelopeOf(rec)).To(Equal(internalError))
	})

	It("answers a request that outlives the handler timeout with the restkit timeout answer", func() {
		blocked := &blockedController{release: make(chan struct{})}
		DeferCleanup(func() { close(blocked.release) })
		p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: blocked}}, blockedTimeout, pipelineDeps(trustedOrigins))

		rec := serveThrough(p, http.MethodGet, "", "", "")

		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(envelopeOf(rec)).To(Equal(restkit.TimeoutResponse().Body))
	})

	It("answers a body that is not JSON with the restkit 415, saying what the endpoint accepts", func() {
		endpoint := restkit.NewController(&restkit.Endpoint[e2eBody, e2eBody]{
			Success:  http.StatusOK,
			Security: &restkit.SecuritySpec{Public: true},
			Handle: func(_ *rest.Request, body *e2eBody) (*rest.Result[e2eBody], error) {
				return rest.NewResult(body), nil
			},
		})
		p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Post: endpoint}}, 0, pipelineDeps(trustedOrigins))

		rec := serveThrough(p, http.MethodPost, "application/xml", "", "<name>taro</name>")

		Expect(rec.Code).To(Equal(http.StatusUnsupportedMediaType))
		Expect(rec.Header().Get("Accept-Post")).To(Equal(rest.MediaTypeJSON))
		Expect(envelopeOf(rec)).To(Equal(restkit.UnsupportedMediaTypeResponse().Body))
	})

	It("answers a method the endpoint does not answer with the restkit 405, saying in Allow what it does", func() {
		p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: okController{}}}, 0, pipelineDeps(trustedOrigins))

		rec := serveThrough(p, http.MethodDelete, "", "", "")

		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
		Expect(rec.Header().Get("Allow")).To(Equal("GET, HEAD"))
		Expect(envelopeOf(rec)).To(Equal(restkit.MethodNotAllowedResponse().Body))
	})

	// The GET endpoint answers HEAD with the same headers and no body; the
	// endpoint itself has nothing to do for it.
	It("answers HEAD at a GET endpoint as GET, without the body", func() {
		endpoint := restkit.NewController(&restkit.Endpoint[restkit.NoBody, e2eBody]{
			Success:  http.StatusOK,
			Security: &restkit.SecuritySpec{Public: true},
			Handle: func(*rest.Request, *restkit.NoBody) (*rest.Result[e2eBody], error) {
				return rest.NewResult(&e2eBody{Name: "taro"}), nil
			},
		})
		p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: endpoint}}, 0, pipelineDeps(trustedOrigins))

		get := serveThrough(p, http.MethodGet, "", "", "")
		head := serveThrough(p, http.MethodHead, "", "", "")

		Expect(get.Code).To(Equal(http.StatusOK))
		Expect(head.Code).To(Equal(http.StatusOK))
		Expect(head.Header().Get("Content-Type")).To(Equal(get.Header().Get("Content-Type")))
		Expect(head.Header().Get("Content-Length")).To(Equal(strconv.Itoa(get.Body.Len())))
		Expect(head.Body.Len()).To(BeZero())
	})

	// The 415 travels back out through CORS, which adds the caller's origin
	// to the response it gets. Were one value answered to every request, the
	// first caller's origin would stay on it and be sent to every caller
	// after, and a cookie the auth middleware asked to discard would follow
	// the same way.
	It("answers each request's 415 with that request's own CORS headers", func() {
		p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Put: okController{}}}, 0, pipelineDeps(trustedOrigins))

		first := serveThrough(p, http.MethodPut, "application/xml", "https://a.example", "<a/>")
		second := serveThrough(p, http.MethodPut, "application/xml", "https://b.example", "<a/>")

		Expect(first.Code).To(Equal(http.StatusUnsupportedMediaType))
		Expect(first.Header().Get("Access-Control-Allow-Origin")).To(Equal("https://a.example"))
		Expect(second.Code).To(Equal(http.StatusUnsupportedMediaType))
		Expect(second.Header().Get("Access-Control-Allow-Origin")).To(Equal("https://b.example"))
	})
})
