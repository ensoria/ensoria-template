package http

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ensoria/config/pkg/appconfig"
	authApp "github.com/ensoria/ensoria-template/internal/app/auth"
	"github.com/ensoria/ensoria-template/internal/plamo/authkit"
	"github.com/ensoria/ensoria-template/internal/plamo/restkit"
	"github.com/ensoria/ensoria-template/internal/plamo/vkit"
	"github.com/ensoria/rest/pkg/rest"
	"github.com/ensoria/validator/pkg/rule"
	"github.com/golang-jwt/jwt/v5"
)

// The tests below drive the whole stack over real HTTP: an http.Server built
// from the same pipeline the application uses, a real verifier reading a real
// Authorization header, and endpoints declared the way a project declares them.
//
// The parts each have their own tests; what this file checks is that they add
// up to the answers the documentation promises.

const (
	e2eSecret = "an-end-to-end-test-secret"
	e2eIssuer = "https://issuer.example.test"
)

// e2eBody is the body the writable endpoint takes.
type e2eBody struct {
	Name string `json:"name"`
}

// e2eAuth is the configuration the server under test verifies against.
func e2eAuth() *appconfig.Auth {
	return &appconfig.Auth{
		Mode:         appconfig.AuthModeHS256,
		Secret:       e2eSecret,
		Issuer:       e2eIssuer,
		APIKeyHeader: appconfig.DefaultAPIKeyHeader,
		APIKeys:      []string{"an-end-to-end-test-key"},
	}
}

// token mints a JWT the server will accept, carrying the given scopes.
func token(scopes string) string {
	GinkgoHelper()
	claims := jwt.MapClaims{
		"sub": "usr_1",
		"iss": e2eIssuer,
		"exp": time.Now().Add(time.Hour).Unix(),
	}
	if scopes != "" {
		claims["scope"] = scopes
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(e2eSecret))
	Expect(err).NotTo(HaveOccurred())
	return signed
}

// serve starts an HTTP server carrying the endpoints under test.
func serve() *httptest.Server {
	GinkgoHelper()

	verifier, err := authkit.NewVerifier(e2eAuth(), nil, nil)
	Expect(err).NotTo(HaveOccurred())

	// The application's own scope policy, not one built for the test: the point
	// of the specs below is that the wiring reaches it.
	scopes, err := authApp.NewScopeExpander()
	Expect(err).NotTo(HaveOccurred())

	ok := func(r *rest.Request, _ *restkit.NoBody) (*rest.Result[e2eBody], error) {
		return rest.NewResult(&e2eBody{Name: "hoge"}), nil
	}
	endpoint := func(security *restkit.SecuritySpec) rest.Controller {
		return restkit.NewController(&restkit.Endpoint[restkit.NoBody, e2eBody]{
			Success: http.StatusOK, Security: security, Handle: ok,
		})
	}

	modules := []*rest.Module{
		{Path: "/public", Get: endpoint(&restkit.SecuritySpec{Public: true})},
		{Path: "/private", Get: endpoint(nil)},
		{Path: "/scoped", Get: endpoint(&restkit.SecuritySpec{Scopes: []string{"things:write"}})},
		{Path: "/api-key-only", Get: endpoint(&restkit.SecuritySpec{
			Schemes: []string{authkit.SchemeAPIKey},
		})},
		// Declared with a scope the application's own policy talks about, so
		// that the specs below exercise the table the template ships rather
		// than one written for them.
		{Path: "/order-write", Get: endpoint(&restkit.SecuritySpec{
			Scopes: []string{"orders:write"},
		})},
		{Path: "/validated", Post: restkit.NewController(&restkit.Endpoint[e2eBody, e2eBody]{
			Success:   http.StatusOK,
			Security:  &restkit.SecuritySpec{Scopes: []string{"things:write"}},
			BodyRules: []*rule.RuleSet{{Field: "name", Rules: []rule.Rule{vkit.Required()}}},
			Handle: func(r *rest.Request, body *e2eBody) (*rest.Result[e2eBody], error) {
				return rest.NewResult(body), nil
			},
		})},
	}

	// Assembled the way the application assembles it, so that the answers the
	// pipeline gives on its own behalf are the ones under test as well.
	httpPipeline := newHTTPPipeline(modules, 0, &globalMiddlewareDeps{
		cors:        &appconfig.CORS{AllowOriginVal: "*"},
		crossOrigin: http.NewCrossOriginProtection(),
		verifier:    verifier,
		scopes:      scopes,
	})
	mux := http.NewServeMux()
	httpPipeline.Register(mux)
	return httptest.NewServer(mux)
}

// call sends a request and returns its status and body.
func call(server *httptest.Server, method, path string, headers map[string]string, body string) (int, string) {
	GinkgoHelper()

	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, server.URL+path, reader)
	Expect(err).NotTo(HaveOccurred())
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	res, err := server.Client().Do(req)
	Expect(err).NotTo(HaveOccurred())
	defer func() { _ = res.Body.Close() }()

	payload, err := io.ReadAll(res.Body)
	Expect(err).NotTo(HaveOccurred())
	return res.StatusCode, string(payload)
}

// bearer and apiKey build the headers a caller sends.
func bearer(scopes string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token(scopes)}
}

func apiKey(key string) map[string]string {
	return map[string]string{appconfig.DefaultAPIKeyHeader: key}
}

// errorCode reads the code out of the shared error envelope.
func errorCode(body string) string {
	GinkgoHelper()
	var envelope restkit.ErrorEnvelope
	Expect(json.Unmarshal([]byte(body), &envelope)).To(Succeed())
	return envelope.Error.Code
}

var _ = Describe("authentication and authorization over HTTP", func() {
	var server *httptest.Server

	BeforeEach(func() { server = serve() })
	AfterEach(func() { server.Close() })

	Describe("a public endpoint", func() {
		It("is served without any credential", func() {
			status, _ := call(server, http.MethodGet, "/public", nil, "")

			Expect(status).To(Equal(http.StatusOK))
		})

		// A credential that cannot be trusted is a caller bug. Ignoring it on a
		// public endpoint would hide that bug.
		It("still refuses a credential that cannot be verified", func() {
			status, body := call(server, http.MethodGet, "/public",
				map[string]string{"Authorization": "Bearer not-a-token"}, "")

			Expect(status).To(Equal(http.StatusUnauthorized))
			Expect(errorCode(body)).To(Equal(restkit.UnauthenticatedCode))
		})
	})

	Describe("an endpoint that needs a caller", func() {
		It("answers 401 to an anonymous request", func() {
			status, body := call(server, http.MethodGet, "/private", nil, "")

			Expect(status).To(Equal(http.StatusUnauthorized))
			Expect(errorCode(body)).To(Equal(restkit.UnauthenticatedCode))
		})

		It("answers 200 to a request carrying a valid token", func() {
			status, _ := call(server, http.MethodGet, "/private", bearer(""), "")

			Expect(status).To(Equal(http.StatusOK))
		})

		It("sends WWW-Authenticate so the caller knows what to present", func() {
			res, err := server.Client().Get(server.URL + "/private")
			Expect(err).NotTo(HaveOccurred())
			defer func() { _ = res.Body.Close() }()

			Expect(res.Header.Get("WWW-Authenticate")).To(ContainSubstring("Bearer"))
		})
	})

	Describe("an endpoint that requires a scope", func() {
		It("answers 401 when nobody is authenticated", func() {
			status, _ := call(server, http.MethodGet, "/scoped", nil, "")

			Expect(status).To(Equal(http.StatusUnauthorized))
		})

		// 403, not 401: the caller is known, and presenting the credential
		// again would not change the answer.
		It("answers 403 to a caller without the scope", func() {
			status, body := call(server, http.MethodGet, "/scoped", bearer("things:read"), "")

			Expect(status).To(Equal(http.StatusForbidden))
			Expect(errorCode(body)).To(Equal(restkit.ForbiddenCode))
		})

		It("answers 200 to a caller holding the scope", func() {
			status, _ := call(server, http.MethodGet, "/scoped", bearer("things:read things:write"), "")

			Expect(status).To(Equal(http.StatusOK))
		})
	})

	// The policy is what lets an endpoint declare the permission it needs
	// without also listing every scope that stands for it. Nothing in the
	// declaration of /order-write mentions admin.
	//
	// ⚠ These are the specs that catch the policy not being attached at all.
	// A caller reaching an endpoint without it is judged on the scopes their
	// credential literally carries — which refuses rather than admits, so the
	// failure is safe and completely silent otherwise.
	Describe("an endpoint reached through a scope implication", func() {
		It("serves a caller holding only the scope that implies the requirement", func() {
			status, _ := call(server, http.MethodGet, "/order-write", bearer("admin"), "")

			Expect(status).To(Equal(http.StatusOK))
		})

		It("serves a caller holding the required scope itself", func() {
			status, _ := call(server, http.MethodGet, "/order-write", bearer("orders:write"), "")

			Expect(status).To(Equal(http.StatusOK))
		})

		// The implication runs one way. Being able to read orders says nothing
		// about being able to write them.
		It("refuses a caller holding a scope the requirement does not follow from", func() {
			status, body := call(server, http.MethodGet, "/order-write", bearer("orders:read"), "")

			Expect(status).To(Equal(http.StatusForbidden))
			Expect(errorCode(body)).To(Equal(restkit.ForbiddenCode))
		})
	})

	Describe("an endpoint that accepts only one kind of credential", func() {
		It("answers 200 to the accepted kind", func() {
			status, _ := call(server, http.MethodGet, "/api-key-only",
				apiKey("an-end-to-end-test-key"), "")

			Expect(status).To(Equal(http.StatusOK))
		})

		// The token is valid; it is the wrong kind of credential for this
		// endpoint, which is an authorization failure rather than an
		// authentication one.
		It("answers 403 to a valid token of another kind", func() {
			status, body := call(server, http.MethodGet, "/api-key-only", bearer(""), "")

			Expect(status).To(Equal(http.StatusForbidden))
			Expect(errorCode(body)).To(Equal(restkit.ForbiddenCode))
		})

		It("answers 401 to an unknown key", func() {
			status, _ := call(server, http.MethodGet, "/api-key-only", apiKey("not-a-key"), "")

			Expect(status).To(Equal(http.StatusUnauthorized))
		})
	})

	// Validation runs after authorization, so an anonymous caller learns
	// nothing about the fields or their constraints.
	Describe("the order of authorization and validation", func() {
		It("answers 401 rather than 422 to an anonymous caller sending an invalid body", func() {
			status, body := call(server, http.MethodPost, "/validated", nil, `{}`)

			Expect(status).To(Equal(http.StatusUnauthorized))
			Expect(body).NotTo(ContainSubstring("name"))
		})

		It("answers 422 once the caller is allowed through", func() {
			status, body := call(server, http.MethodPost, "/validated",
				bearer("things:write"), `{}`)

			Expect(status).To(Equal(http.StatusUnprocessableEntity))
			Expect(body).To(ContainSubstring("name"))
		})

		It("answers 200 to an authorized caller sending a valid body", func() {
			status, _ := call(server, http.MethodPost, "/validated",
				bearer("things:write"), `{"name":"taro"}`)

			Expect(status).To(Equal(http.StatusOK))
		})
	})

	// The pipeline checks the media type right before the endpoint, after
	// every global middleware, and after asking the endpoint whether it
	// serves the caller (rest.Admitter). A caller the endpoint refuses is
	// told so, as with validation, rather than learn what the endpoint
	// accepts.
	Describe("a request body that is not JSON", func() {
		It("answers 401 rather than 415 to an anonymous caller", func() {
			status, body := call(server, http.MethodPost, "/validated",
				map[string]string{"Content-Type": "application/xml"}, `<name>taro</name>`)

			Expect(status).To(Equal(http.StatusUnauthorized))
			Expect(errorCode(body)).To(Equal(restkit.UnauthenticatedCode))
		})

		It("answers 403 rather than 415 to a caller without the scope", func() {
			headers := bearer("things:read")
			headers["Content-Type"] = "application/xml"

			status, body := call(server, http.MethodPost, "/validated", headers, `<name>taro</name>`)

			Expect(status).To(Equal(http.StatusForbidden))
			Expect(errorCode(body)).To(Equal(restkit.ForbiddenCode))
		})

		// It used to reach the endpoint and be refused there with a 400
		// not_parsable, which says the JSON is broken when it is not JSON at all.
		It("answers 415 in the shared error envelope once the caller is allowed through", func() {
			headers := bearer("things:write")
			headers["Content-Type"] = "application/xml"

			status, body := call(server, http.MethodPost, "/validated", headers, `<name>taro</name>`)

			Expect(status).To(Equal(http.StatusUnsupportedMediaType))
			Expect(errorCode(body)).To(Equal(restkit.UnsupportedMediaTypeCode))
		})
	})

	// The middleware that used to parse every body ahead of the endpoint is
	// gone, and broken JSON is told by the endpoint that reads it, in the same
	// envelope as its other errors.
	It("answers 400 not_parsable in the shared error envelope to broken JSON", func() {
		status, body := call(server, http.MethodPost, "/validated", bearer("things:write"), `{"name":`)

		Expect(status).To(Equal(http.StatusBadRequest))
		Expect(errorCode(body)).To(Equal("not_parsable"))
	})

	// An expired token is not a token the server may trust, whatever it says.
	It("refuses an expired token", func() {
		claims := jwt.MapClaims{
			"sub": "usr_1",
			"iss": e2eIssuer,
			"exp": time.Now().Add(-time.Hour).Unix(),
		}
		expired, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(e2eSecret))
		Expect(err).NotTo(HaveOccurred())

		status, _ := call(server, http.MethodGet, "/private",
			map[string]string{"Authorization": "Bearer " + expired}, "")

		Expect(status).To(Equal(http.StatusUnauthorized))
	})
})
