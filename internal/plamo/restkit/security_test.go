package restkit_test

import (
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ensoria/ensoria-template/internal/plamo/authkit"
	"github.com/ensoria/ensoria-template/internal/plamo/restkit"
	"github.com/ensoria/ensoria-template/internal/plamo/vkit"
	"github.com/ensoria/rest/pkg/rest"
	"github.com/ensoria/validator/pkg/rule"
)

// guarded builds a controller with the given security declaration (test helper).
func guarded(security *restkit.SecuritySpec) rest.Controller {
	ep := &restkit.Endpoint[restkit.NoBody, okBody]{
		Security: security,
		Handle: func(r *rest.Request, _ *restkit.NoBody) (*rest.Result[okBody], error) {
			return rest.NewResult(&okBody{OK: true}), nil
		},
	}
	return restkit.NewController(ep)
}

// untypedController answers without being a typed endpoint, so no declaration
// applies to it (test helper).
type untypedController struct{}

func (untypedController) Handle(*rest.Request) *rest.Response {
	return &rest.Response{Code: http.StatusOK}
}

// callerRequest builds a request already carrying a verified caller, the way the
// authentication middleware leaves it (test helper).
func callerRequest(p *authkit.Principal) *rest.Request {
	r := rest.NewRequest(httptest.NewRequest(http.MethodGet, "/things", nil))
	if p != nil {
		r.SetContext(authkit.WithPrincipal(r.Context(), p))
	}
	return r
}

var _ = Describe("endpoint security", func() {
	jwtCaller := func(scopes ...string) *authkit.Principal {
		return &authkit.Principal{Subject: "usr_1", Scheme: authkit.SchemeJWT, Scopes: scopes}
	}

	// Fail-closed: an endpoint that declares nothing needs a caller. Forgetting
	// the declaration must close the endpoint, never open it.
	Describe("an endpoint with no declaration", func() {
		It("refuses an anonymous caller", func() {
			res := guarded(nil).Handle(callerRequest(nil))

			Expect(res.Code).To(Equal(http.StatusUnauthorized))
		})

		It("serves a verified caller", func() {
			res := guarded(nil).Handle(callerRequest(jwtCaller()))

			Expect(res.Code).To(Equal(http.StatusOK))
		})
	})

	Describe("an endpoint declared public", func() {
		It("serves an anonymous caller", func() {
			res := guarded(&restkit.SecuritySpec{Public: true}).Handle(callerRequest(nil))

			Expect(res.Code).To(Equal(http.StatusOK))
		})

		It("still serves a caller that happens to be authenticated", func() {
			res := guarded(&restkit.SecuritySpec{Public: true}).Handle(callerRequest(jwtCaller()))

			Expect(res.Code).To(Equal(http.StatusOK))
		})
	})

	Describe("required scopes", func() {
		writes := &restkit.SecuritySpec{Scopes: []string{"users:write"}}

		It("serves a caller holding every required scope", func() {
			res := guarded(writes).Handle(callerRequest(jwtCaller("users:read", "users:write")))

			Expect(res.Code).To(Equal(http.StatusOK))
		})

		It("refuses a caller missing one", func() {
			res := guarded(writes).Handle(callerRequest(jwtCaller("users:read")))

			Expect(res.Code).To(Equal(http.StatusForbidden))
		})

		// Authentication and authorization are different answers: 401 says "say
		// who you are", 403 says "you are known and still may not".
		It("answers 401 rather than 403 when nobody is authenticated", func() {
			res := guarded(writes).Handle(callerRequest(nil))

			Expect(res.Code).To(Equal(http.StatusUnauthorized))
		})
	})

	Describe("accepted schemes", func() {
		jwtOnly := &restkit.SecuritySpec{Schemes: []string{authkit.SchemeJWT}}

		It("serves a caller using an accepted scheme", func() {
			res := guarded(jwtOnly).Handle(callerRequest(jwtCaller()))

			Expect(res.Code).To(Equal(http.StatusOK))
		})

		It("refuses a caller using another scheme", func() {
			apiKeyCaller := &authkit.Principal{Subject: "svc_1", Scheme: authkit.SchemeAPIKey}

			res := guarded(jwtOnly).Handle(callerRequest(apiKeyCaller))

			Expect(res.Code).To(Equal(http.StatusForbidden))
		})

		It("accepts any scheme when none is named", func() {
			apiKeyCaller := &authkit.Principal{Subject: "svc_1", Scheme: authkit.SchemeAPIKey}

			res := guarded(nil).Handle(callerRequest(apiKeyCaller))

			Expect(res.Code).To(Equal(http.StatusOK))
		})
	})

	Describe("the refusal itself", func() {
		It("uses the shared error shape", func() {
			res := guarded(nil).Handle(callerRequest(nil))

			envelope, ok := res.Body.(*restkit.ErrorEnvelope)
			Expect(ok).To(BeTrue())
			Expect(envelope.Error.Code).To(Equal(restkit.UnauthenticatedCode))
		})

		It("names authorization failures separately from authentication ones", func() {
			res := guarded(&restkit.SecuritySpec{Scopes: []string{"users:write"}}).
				Handle(callerRequest(jwtCaller()))

			envelope, ok := res.Body.(*restkit.ErrorEnvelope)
			Expect(ok).To(BeTrue())
			Expect(envelope.Error.Code).To(Equal(restkit.ForbiddenCode))
		})

		// Running validation first would tell an anonymous caller which fields
		// exist and how they are constrained.
		It("refuses before looking at the request body", func() {
			ep := &restkit.Endpoint[createReq, createRes]{
				BodyRules: []*rule.RuleSet{{Field: "name", Rules: []rule.Rule{vkit.Required()}}},
				Handle: func(r *rest.Request, body *createReq) (*rest.Result[createRes], error) {
					return rest.NewResult(&createRes{}), nil
				},
			}

			res := restkit.NewController(ep).Handle(jsonRequest(`{}`))

			Expect(res.Code).To(Equal(http.StatusUnauthorized),
				"an unauthenticated caller must not learn the validation rules")
		})
	})
})

// The pipeline asks Admit before it checks the body, so that a caller the
// endpoint refuses hears the refusal rather than which bodies it accepts.
var _ = Describe("endpoint admission", func() {
	jwtCaller := func(scopes ...string) *authkit.Principal {
		return &authkit.Principal{Subject: "usr_1", Scheme: authkit.SchemeJWT, Scopes: scopes}
	}
	writes := &restkit.SecuritySpec{Scopes: []string{"users:write"}}
	admitter := func(security *restkit.SecuritySpec) rest.Admitter {
		a, ok := guarded(security).(rest.Admitter)
		Expect(ok).To(BeTrue(), "the pipeline would check the body before the caller")
		return a
	}

	It("refuses an anonymous caller of an endpoint that needs one with 401", func() {
		res := admitter(writes).Admit(callerRequest(nil))

		Expect(res).NotTo(BeNil())
		Expect(res.Code).To(Equal(http.StatusUnauthorized))
		Expect(res.Body.(*restkit.ErrorEnvelope).Error.Code).To(Equal(restkit.UnauthenticatedCode))
	})

	It("refuses a caller missing a required scope with 403", func() {
		res := admitter(writes).Admit(callerRequest(jwtCaller("users:read")))

		Expect(res).NotTo(BeNil())
		Expect(res.Code).To(Equal(http.StatusForbidden))
		Expect(res.Body.(*restkit.ErrorEnvelope).Error.Code).To(Equal(restkit.ForbiddenCode))
	})

	It("lets a caller the declaration admits through", func() {
		Expect(admitter(writes).Admit(callerRequest(jwtCaller("users:write")))).To(BeNil())
	})

	It("lets anyone through an endpoint declared public", func() {
		Expect(admitter(&restkit.SecuritySpec{Public: true}).Admit(callerRequest(nil))).To(BeNil())
	})

	// Handle asks again, so that it is no less strict when called directly.
	// The two must agree, or the answer would depend on the way in.
	DescribeTable("answers as Handle does",
		func(caller *authkit.Principal) {
			ctrl := guarded(writes)

			admitted := ctrl.(rest.Admitter).Admit(callerRequest(caller))
			handled := ctrl.Handle(callerRequest(caller))

			Expect(admitted).NotTo(BeNil())
			Expect(admitted.Code).To(Equal(handled.Code))
			Expect(admitted.Body).To(Equal(handled.Body))
		},
		Entry("an anonymous caller", nil),
		Entry("a caller without the scope", jwtCaller("users:read")),
	)

	It("hands out a refusal of its own each time, which the middlewares may change", func() {
		a := admitter(writes)

		first := a.Admit(callerRequest(nil))
		second := a.Admit(callerRequest(nil))

		Expect(first).NotTo(BeIdenticalTo(second))
		Expect(first.Body).NotTo(BeIdenticalTo(second.Body))
	})
})

var _ = Describe("RequiresAuthentication", func() {
	// An application whose endpoints need a caller but that configured no way to
	// verify one would refuse every request at runtime. Catching it at startup
	// turns that into an obvious misconfiguration.
	It("reports true when any endpoint needs a caller", func() {
		modules := []*rest.Module{{Path: "/things", Get: guarded(nil)}}

		Expect(restkit.RequiresAuthentication(modules)).To(BeTrue())
	})

	It("reports false when every endpoint is public", func() {
		modules := []*rest.Module{
			{Path: "/things", Get: guarded(&restkit.SecuritySpec{Public: true})},
			{Path: "/other", Post: guarded(&restkit.SecuritySpec{Public: true})},
		}

		Expect(restkit.RequiresAuthentication(modules)).To(BeFalse())
	})

	It("reports false for modules with no endpoints at all", func() {
		Expect(restkit.RequiresAuthentication(nil)).To(BeFalse())
	})

	It("counts an endpoint on any method, not only GET", func() {
		modules := []*rest.Module{{
			Path:   "/things",
			Get:    guarded(&restkit.SecuritySpec{Public: true}),
			Delete: guarded(nil),
		}}

		Expect(restkit.RequiresAuthentication(modules)).To(BeTrue())
	})

	// A controller that is not a typed endpoint never reaches the adapter, so
	// no declaration applies to it.
	It("does not count a controller that is not a typed endpoint, nor a nil module", func() {
		modules := []*rest.Module{nil, {Path: "/legacy", Get: untypedController{}}}

		Expect(restkit.RequiresAuthentication(modules)).To(BeFalse())
	})
})

var _ = Describe("PublicWithConditions", func() {
	moduleOf := func(path string, security *restkit.SecuritySpec) *rest.Module {
		return &rest.Module{Path: path, Get: guarded(security)}
	}

	// authorize lets a public request through before it looks at anything
	// else, so a scope or scheme written next to Public is never applied: the
	// endpoint serves everyone while its declaration says otherwise.
	It("names every public endpoint that also states a condition, in declaration order", func() {
		modules := []*rest.Module{
			moduleOf("/a", &restkit.SecuritySpec{Public: true, Scopes: []string{"orders:read"}}),
			moduleOf("/b", &restkit.SecuritySpec{Public: true}),
			moduleOf("/c", &restkit.SecuritySpec{Public: true, Schemes: []string{authkit.SchemeAPIKey}}),
			moduleOf("/d", &restkit.SecuritySpec{Scopes: []string{"orders:read"}}),
			moduleOf("/e", nil),
		}

		Expect(restkit.PublicWithConditions(modules)).To(Equal([]string{"GET /a", "GET /c"}))
	})

	It("finds nothing when no public endpoint states a condition", func() {
		Expect(restkit.PublicWithConditions([]*rest.Module{moduleOf("/b", &restkit.SecuritySpec{Public: true})})).To(BeEmpty())
	})

	// A path on its own does not identify an endpoint.
	It("names an endpoint by its method as well as its path", func() {
		modules := []*rest.Module{{
			Path:   "/a",
			Get:    guarded(&restkit.SecuritySpec{Public: true}),
			Delete: guarded(&restkit.SecuritySpec{Public: true, Scopes: []string{"orders:write"}}),
		}}

		Expect(restkit.PublicWithConditions(modules)).To(Equal([]string{"DELETE /a"}))
	})
})

var _ = Describe("DeclaredSchemes", func() {
	moduleOf := func(path string, security *restkit.SecuritySpec) *rest.Module {
		return &rest.Module{Path: path, Get: guarded(security)}
	}

	It("lists every kind of credential required, once each, in the order first declared", func() {
		modules := []*rest.Module{
			moduleOf("/a", &restkit.SecuritySpec{Schemes: []string{authkit.SchemeAPIKey, authkit.SchemeJWT}}),
			moduleOf("/b", &restkit.SecuritySpec{Schemes: []string{authkit.SchemeJWT, authkit.SchemeSession}}),
		}

		Expect(restkit.DeclaredSchemes(modules)).To(Equal([]string{
			authkit.SchemeAPIKey, authkit.SchemeJWT, authkit.SchemeSession,
		}))
	})

	// A public endpoint requires nothing, whatever else it states, and an
	// undeclared one accepts any kind the application verifies.
	It("leaves out public and undeclared endpoints, and controllers that are not typed endpoints", func() {
		modules := []*rest.Module{
			moduleOf("/public", &restkit.SecuritySpec{Public: true, Schemes: []string{authkit.SchemeAPIKey}}),
			moduleOf("/undeclared", nil),
			{Path: "/legacy", Get: untypedController{}},
		}

		Expect(restkit.DeclaredSchemes(modules)).To(BeEmpty())
	})
})
