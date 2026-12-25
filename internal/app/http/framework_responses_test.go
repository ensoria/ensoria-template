package http

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/format"
	"github.com/onsi/gomega/types"

	"github.com/ensoria/ensoria-template/internal/plamo/apidoc"
	"github.com/ensoria/ensoria-template/internal/plamo/authkit"
	"github.com/ensoria/ensoria-template/internal/plamo/restkit"
	"github.com/ensoria/rest/pkg/pipeline"
	"github.com/ensoria/rest/pkg/rest"
)

// unreachableVerifier is a verifier whose credential store does not answer.
type unreachableVerifier struct{ anonymousVerifier }

func (unreachableVerifier) Verify(*rest.Request) (*authkit.VerifyResult, error) {
	return nil, authkit.ErrCredentialUnavailable
}

// unscopedVerifier verifies every caller as one holding no scope.
type unscopedVerifier struct{ anonymousVerifier }

func (unscopedVerifier) Verify(*rest.Request) (*authkit.VerifyResult, error) {
	return &authkit.VerifyResult{Principal: &authkit.Principal{Subject: "caller", Scheme: authkit.SchemeJWT}}, nil
}

// securedEndpoint is a restkit endpoint behind security, answering 200.
func securedEndpoint(security *restkit.SecuritySpec) rest.Controller {
	return restkit.NewController(&restkit.Endpoint[e2eBody, e2eBody]{
		Success:  http.StatusOK,
		Security: security,
		Handle: func(_ *rest.Request, body *e2eBody) (*rest.Result[e2eBody], error) {
			return rest.NewResult(body), nil
		},
	})
}

// describedAs matches the entry stating status and code.
func describedAs(status int, code string) types.GomegaMatcher {
	return SatisfyAll(HaveField("Status", status), HaveField("Code", code))
}

// listed finds the entry stating status and code, failing the spec when there
// is not exactly one.
func listed(list []*apidoc.FrameworkResponse, status int, code string) *apidoc.FrameworkResponse {
	GinkgoHelper()

	return matching(list, describedAs(status, code))
}

// matching finds the entry m matches, failing the spec when there is not
// exactly one.
func matching(list []*apidoc.FrameworkResponse, m types.GomegaMatcher) *apidoc.FrameworkResponse {
	GinkgoHelper()

	var found []*apidoc.FrameworkResponse
	for _, r := range list {
		ok, err := m.Match(r)
		Expect(err).NotTo(HaveOccurred())
		if ok {
			found = append(found, r)
		}
	}
	Expect(found).To(HaveLen(1), "entries matching %s", format.Object(m, 1))
	return found[0]
}

// The generated documents publish this list to every client's shared error
// handling. An entry the application never sends sends a client looking for
// something that does not happen; an answer missing from it reaches a client
// that was told nothing could.
var _ = Describe("FrameworkResponses", func() {
	const (
		handlerTimeout = 30 * time.Second
		trustedOrigins = "https://a.example"
		blockedTimeout = 20 * time.Millisecond
	)

	It("states a status, a code and a condition for every answer", func() {
		for _, r := range FrameworkResponses(handlerTimeout) {
			Expect(r.Status).To(BeNumerically(">=", http.StatusBadRequest), "%+v", r)
			Expect(r.Code).ToNot(BeEmpty(), "%+v", r)
			Expect(r.Condition).ToNot(BeEmpty(), "%+v", r)
			Expect(r.CallerAction).ToNot(BeEmpty(), "%+v", r)
		}
	})

	It("orders them by status, then by code", func() {
		list := FrameworkResponses(handlerTimeout)

		for i := 1; i < len(list); i++ {
			previous, current := list[i-1], list[i]
			Expect(previous.Status < current.Status ||
				(previous.Status == current.Status && previous.Code <= current.Code)).
				To(BeTrue(), "%d %s before %d %s", previous.Status, previous.Code, current.Status, current.Code)
		}
	})

	It("lists the timeout's 503 with the timeout's length, and only when it is on", func() {
		timeout := listed(FrameworkResponses(handlerTimeout), http.StatusServiceUnavailable, restkit.TimeoutCode)

		Expect(timeout.Condition).To(ContainSubstring(handlerTimeout.String()))
		Expect(FrameworkResponses(0)).ToNot(ContainElement(describedAs(http.StatusServiceUnavailable, restkit.TimeoutCode)))
	})

	// Derived from the chain, so that a middleware taken out of it takes its
	// refusals out of the documents too.
	It("lists the refusals of every middleware in the chain", func() {
		list := FrameworkResponses(handlerTimeout)

		for _, m := range globalMiddlewareChain {
			if m.Refusals == nil {
				continue
			}
			for _, refusal := range m.Refusals() {
				Expect(list).To(ContainElement(describedAs(refusal.Status, refusal.Code)), "refusal of %s", m.Name)
			}
		}
	})

	It("limits the cross-origin refusal to the state-changing methods", func() {
		refusal := listed(FrameworkResponses(handlerTimeout), http.StatusForbidden, restkit.CrossOriginCode)

		Expect(refusal.Methods).To(ConsistOf(http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete))
	})

	// A bad credential is refused by authentication on every endpoint, public
	// ones included, so the 401 that is limited is the security check's only.
	It("limits the security check's answers to endpoints that are not public, and nothing else", func() {
		var secured []string
		for _, r := range FrameworkResponses(handlerTimeout) {
			if r.Secured {
				secured = append(secured, fmt.Sprintf("%d %s", r.Status, r.Code))
			}
		}

		Expect(secured).To(ConsistOf("401 "+restkit.UnauthenticatedCode, "403 "+restkit.ForbiddenCode))
	})

	It("marks the 404 and the 405 as answers no endpoint gives, and nothing else", func() {
		for _, r := range FrameworkResponses(handlerTimeout) {
			unmatched := r.Status == http.StatusNotFound || r.Status == http.StatusMethodNotAllowed
			Expect(r.Unmatched).To(Equal(unmatched), "%d %s", r.Status, r.Code)
		}
	})

	It("limits the 415 to requests that carry a body", func() {
		Expect(listed(FrameworkResponses(handlerTimeout), http.StatusUnsupportedMediaType, restkit.UnsupportedMediaTypeCode).WithBody).
			To(BeTrue())
	})

	It("points a caller that meets the 405 to the Allow header", func() {
		notAllowed := listed(FrameworkResponses(handlerTimeout), http.StatusMethodNotAllowed, restkit.MethodNotAllowedCode)

		Expect(notAllowed.Headers).To(ContainElement(HaveField("Name", "Allow")))
		Expect(notAllowed.CallerAction).To(ContainSubstring("Allow"))
	})

	It("returns a list of its own to each caller", func() {
		first := FrameworkResponses(handlerTimeout)
		first[0].Code = "changed"
		refusal := listed(first, http.StatusForbidden, restkit.CrossOriginCode)
		refusal.Methods[0] = "changed"

		second := FrameworkResponses(handlerTimeout)

		Expect(second[0].Code).ToNot(Equal("changed"))
		Expect(listed(second, http.StatusForbidden, restkit.CrossOriginCode).Methods).ToNot(ContainElement("changed"))
	})

	// The status and the code come from the restkit functions the list names.
	// What is checked here is that those are the functions the application
	// answers with, both ways: each answer is provoked through the real wiring
	// and has to come back as its entry says, and every entry has to be
	// provoked by one of them.
	// entry narrows down which of the entries with the status and the code the
	// answer is, where there is more than one; nil means there is one.
	provocations := []struct {
		name   string
		status int
		code   string
		entry  types.GomegaMatcher
		serve  func() *httptest.ResponseRecorder
	}{
		{"a path no endpoint is at", http.StatusNotFound, restkit.NotFoundCode, nil, func() *httptest.ResponseRecorder {
			p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: okController{}}}, 0, pipelineDeps(trustedOrigins))
			mux, err := newMux(p, muxRouter(nil))
			Expect(err).NotTo(HaveOccurred())
			rec := httptest.NewRecorder()
			captureLogLines(func() { mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nothing/here", nil)) })
			return rec
		}},
		{"a method the endpoint does not answer", http.StatusMethodNotAllowed, restkit.MethodNotAllowedCode, nil, func() *httptest.ResponseRecorder {
			p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: okController{}}}, 0, pipelineDeps(trustedOrigins))
			return serveQuietly(p, http.MethodDelete, "", "", "")
		}},
		{"a body that is not JSON", http.StatusUnsupportedMediaType, restkit.UnsupportedMediaTypeCode, nil, func() *httptest.ResponseRecorder {
			endpoint := restkit.NewController(&restkit.Endpoint[e2eBody, e2eBody]{
				Success:  http.StatusOK,
				Security: &restkit.SecuritySpec{Public: true},
				Handle: func(_ *rest.Request, body *e2eBody) (*rest.Result[e2eBody], error) {
					return rest.NewResult(body), nil
				},
			})
			p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Post: endpoint}}, 0, pipelineDeps(trustedOrigins))
			return serveQuietly(p, http.MethodPost, "application/xml", "", "<name>taro</name>")
		}},
		{"a failure on this side", http.StatusInternalServerError, restkit.InternalErrorCode, nil, func() *httptest.ResponseRecorder {
			p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: panickingController{}}}, 0, pipelineDeps(trustedOrigins))
			return serveQuietly(p, http.MethodGet, "", "", "")
		}},
		{"a request that outlives the timeout", http.StatusServiceUnavailable, restkit.TimeoutCode, nil, func() *httptest.ResponseRecorder {
			blocked := &blockedController{release: make(chan struct{})}
			DeferCleanup(func() { close(blocked.release) })
			p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: blocked}}, blockedTimeout, pipelineDeps(trustedOrigins))
			return serveQuietly(p, http.MethodGet, "", "", "")
		}},
		{"a state-changing request from an untrusted origin", http.StatusForbidden, restkit.CrossOriginCode, nil, func() *httptest.ResponseRecorder {
			p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Post: okController{}}}, 0, pipelineDeps(trustedOrigins))
			return serveQuietly(p, http.MethodPost, "", "https://evil.example", "")
		}},
		{"a credential that could not be verified", http.StatusUnauthorized, restkit.UnauthenticatedCode, HaveField("Secured", false), func() *httptest.ResponseRecorder {
			deps := pipelineDeps(trustedOrigins)
			deps.verifier = rejectingVerifier{}
			return serveWithBearer(newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: okController{}}}, 0, deps))
		}},
		{"a credential that could not be checked", http.StatusServiceUnavailable, restkit.UnavailableCode, nil, func() *httptest.ResponseRecorder {
			deps := pipelineDeps(trustedOrigins)
			deps.verifier = unreachableVerifier{}
			return serveWithBearer(newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: okController{}}}, 0, deps))
		}},
		{"a request without a credential to an endpoint that needs a caller", http.StatusUnauthorized, restkit.UnauthenticatedCode, HaveField("Secured", true), func() *httptest.ResponseRecorder {
			p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: securedEndpoint(nil)}}, 0, pipelineDeps(trustedOrigins))
			return serveQuietly(p, http.MethodGet, "", "", "")
		}},
		{"a caller without the scope the endpoint needs", http.StatusForbidden, restkit.ForbiddenCode, nil, func() *httptest.ResponseRecorder {
			deps := pipelineDeps(trustedOrigins)
			deps.verifier = unscopedVerifier{}
			endpoint := securedEndpoint(&restkit.SecuritySpec{Scopes: []string{"orders:write"}})
			return serveWithBearer(newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: endpoint}}, 0, deps))
		}},
	}

	// entryOf matches the entry a provocation is meant to provoke.
	entryOf := func(status int, code string, entry types.GomegaMatcher) types.GomegaMatcher {
		if entry == nil {
			return describedAs(status, code)
		}
		return SatisfyAll(describedAs(status, code), entry)
	}

	for _, pr := range provocations {
		It("states what the application answers "+pr.name+" with", func() {
			rec := pr.serve()

			Expect(rec.Code).To(Equal(pr.status), rec.Body.String())
			Expect(envelopeOf(rec).Error.Code).To(Equal(pr.code))
			entry := matching(FrameworkResponses(blockedTimeout), entryOf(pr.status, pr.code, pr.entry))
			// Of the headers an entry names, those that depend on the
			// method are on some answers only; one of them is always there.
			if len(entry.Headers) > 0 {
				Expect(entry.Headers).To(ContainElement(Satisfy(func(h apidoc.ResponseHeader) bool {
					return rec.Header().Get(h.Name) != ""
				})), "headers of %d %s: %v", pr.status, pr.code, rec.Header())
			}
		})
	}

	It("lists nothing the application is not shown to answer with", func() {
		var provoked []types.GomegaMatcher
		for _, pr := range provocations {
			provoked = append(provoked, entryOf(pr.status, pr.code, pr.entry))
		}

		Expect(FrameworkResponses(blockedTimeout)).To(ConsistOf(provoked))
	})
})

// serveQuietly is serveThrough with the log lines the request writes kept out
// of the spec output.
func serveQuietly(p *pipeline.HTTP, method, contentType, origin, body string) *httptest.ResponseRecorder {
	var rec *httptest.ResponseRecorder
	captureLogLines(func() { rec = serveThrough(p, method, contentType, origin, body) })
	return rec
}

// serveWithBearer serves a GET carrying a bearer token through p.
func serveWithBearer(p *pipeline.HTTP) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	p.Register(mux)
	req := httptest.NewRequest(http.MethodGet, muxHTTPPath, strings.NewReader(""))
	req.Header.Set("Authorization", "Bearer token")
	rec := httptest.NewRecorder()
	captureLogLines(func() { mux.ServeHTTP(rec, req) })
	return rec
}
